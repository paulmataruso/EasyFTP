// SPDX-License-Identifier: AGPL-3.0-only

package cadpreview

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"log/slog"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/cadconvert"
	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

const (
	maxAttempts  = 3
	leaseSeconds = 10 * 60
	jobLimit     = 5 * time.Minute // upload, conversion and download
	scanWaitMax  = time.Hour
)

// Jobs is the queue (sqlc.Queries).
type Jobs interface {
	ClaimCADJob(ctx context.Context, leaseSecs int32) (sqlc.AppCadJob, error)
	RequeueCADJob(ctx context.Context, p sqlc.RequeueCADJobParams) error
	SucceedCADJob(ctx context.Context, id pgtype.UUID) error
	FailCADJob(ctx context.Context, p sqlc.FailCADJobParams) error
}

// Sidecar converts one drawing (Client).
type Sidecar interface {
	Convert(ctx context.Context, format string, src io.Reader, size int64) (io.ReadCloser, error)
}

// Runner performs the conversion jobs in the worker.
type Runner struct {
	Jobs    Jobs
	Sidecar Sidecar
	// Open opens the current content of a file (files.Service.OpenFile).
	Open func(ctx context.Context, id pgtype.UUID) (*os.File, files.Node, error)
	// Scan reports whether the source may be read ("" reason), or why not.
	Scan func(ctx context.Context, n files.Node) (reason string, err error)
	// Floor reports whether the data volume has room for size more bytes.
	Floor func(ctx context.Context, size int64) (bool, error)
	Root  *os.Root // opened on DATA_ROOT
	// MaxInput and MaxOutput default to the sidecar's limits.
	MaxInput, MaxOutput int64
	Log                 *slog.Logger
	Now                 func() time.Time
}

// jobError ends a job with a code the UI can show.
type jobError struct{ code string }

func (e *jobError) Error() string { return "cadpreview: " + e.code }

var errWait = errors.New("cadpreview: source is waiting for its virus scan")

// RunOnce claims and performs one job; ran is false when the queue is empty.
// A job that fails is recorded on the job and is not an error here.
func (r *Runner) RunOnce(ctx context.Context) (ran bool, err error) {
	job, err := r.Jobs.ClaimCADJob(ctx, leaseSeconds)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if job.Attempts > maxAttempts { // the worker died under it every time
		return true, r.fail(ctx, job, CodeInternal, nil)
	}
	err = r.perform(ctx, job)
	now := time.Now
	if r.Now != nil {
		now = r.Now
	}
	var je *jobError
	var ce *cadconvert.Error
	switch {
	case err == nil:
		return true, r.Jobs.SucceedCADJob(ctx, job.ID)
	case errors.As(err, &je):
		return true, r.fail(ctx, job, je.code, err)
	case errors.As(err, &ce):
		return true, r.fail(ctx, job, ce.Code, err)
	case errors.Is(err, errWait):
		if now().Sub(job.CreatedAt.Time) < scanWaitMax {
			return true, r.Jobs.RequeueCADJob(ctx, sqlc.RequeueCADJobParams{ID: job.ID, Attempts: job.Attempts - 1, DelaySecs: 15})
		}
		return true, r.fail(ctx, job, "scan_pending", err)
	}
	if job.Attempts < maxAttempts {
		r.warn("cad conversion failed, will retry", "job", ids.String(job.ID), "attempt", job.Attempts, "err", err)
		return true, r.Jobs.RequeueCADJob(ctx, sqlc.RequeueCADJobParams{ID: job.ID, Attempts: job.Attempts, DelaySecs: 10 * job.Attempts})
	}
	code := CodeInternal
	var se *sidecarError
	if errors.As(err, &se) {
		code = CodeUnavailable
	}
	return true, r.fail(ctx, job, code, err)
}

// sidecarError marks a failure to get an answer from the sidecar.
type sidecarError struct{ err error }

func (e *sidecarError) Error() string { return e.err.Error() }
func (e *sidecarError) Unwrap() error { return e.err }

func (r *Runner) warn(msg string, args ...any) {
	if r.Log != nil {
		r.Log.Warn(msg, args...)
	}
}

func (r *Runner) fail(ctx context.Context, job sqlc.AppCadJob, code string, cause error) error {
	r.warn("cad conversion failed", "job", ids.String(job.ID), "node", ids.String(job.NodeID), "code", code, "err", cause)
	return r.Jobs.FailCADJob(ctx, sqlc.FailCADJobParams{ID: job.ID, ErrorCode: pgtype.Text{String: code, Valid: true}})
}

func (r *Runner) limits() (in, out int64) {
	in, out = r.MaxInput, r.MaxOutput
	if in <= 0 {
		in = cadconvert.DefaultMaxInput
	}
	if out <= 0 {
		out = cadconvert.DefaultMaxOutput
	}
	return in, out
}

func (r *Runner) perform(ctx context.Context, job sqlc.AppCadJob) error {
	maxIn, maxOut := r.limits()
	f, n, err := r.Open(ctx, job.NodeID)
	if err != nil {
		if files.Code(err) == files.CodeNotFound {
			return &jobError{CodeSourceMissing}
		}
		return err
	}
	defer f.Close()
	format := Format(n.Name)
	switch {
	case n.ProjectID != job.ProjectID || format == "":
		return &jobError{CodeSourceMissing}
	case ContentKey(n) != job.ContentKey:
		return &jobError{CodeSourceChanged}
	}
	if r.Scan != nil {
		reason, err := r.Scan(ctx, n)
		switch {
		case err != nil:
			return err
		case reason == "scan_pending":
			return errWait
		case reason != "":
			return &jobError{reason}
		}
	}
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if fi.Size() > maxIn {
		return &jobError{cadconvert.CodeTooLarge}
	}
	// A DXF is text and usually several times the size of the drawing.
	if r.Floor != nil {
		if ok, err := r.Floor(ctx, min(4*fi.Size(), maxOut)); err != nil {
			return err
		} else if !ok {
			return &jobError{CodeDiskFull}
		}
	}

	cctx, cancel := context.WithTimeout(ctx, jobLimit)
	defer cancel()
	var src io.Reader = io.LimitReader(f, fi.Size())
	var sum hash.Hash
	if len(n.Sha256) > 0 {
		sum = sha256.New()
		src = io.TeeReader(src, sum)
	}
	res, err := r.Sidecar.Convert(cctx, format, src, fi.Size())
	if err != nil {
		var ce *cadconvert.Error
		if errors.As(err, &ce) {
			return err
		}
		return &sidecarError{err}
	}
	defer res.Close()
	// The file may have been rewritten since the node was read.
	if sum != nil && hex.EncodeToString(sum.Sum(nil)) != job.ContentKey {
		return &jobError{CodeSourceChanged}
	}
	return r.store(ctx, ids.String(job.NodeID), job.ContentKey, res, maxOut)
}

// store writes the DXF into the cache atomically.
func (r *Runner) store(ctx context.Context, nodeID, key string, res io.Reader, maxOut int64) error {
	if err := r.Root.MkdirAll(CacheDir(nodeID), 0o750); err != nil {
		return err
	}
	name := CachePath(nodeID, key)
	tmp := name + ".tmp"
	f, err := r.Root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o640)
	if err != nil {
		return err
	}
	defer func() { _ = r.Root.Remove(tmp) }() // gone already after the rename
	n, err := io.Copy(f, io.LimitReader(res, maxOut+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	switch {
	case err != nil:
		return &sidecarError{fmt.Errorf("cadpreview: read the result: %w", err)}
	case n > maxOut:
		return &jobError{cadconvert.CodeOutputTooLarge}
	case n == 0:
		return &jobError{cadconvert.CodeFailed}
	}
	if r.Floor != nil {
		if ok, err := r.Floor(ctx, 0); err != nil {
			return err
		} else if !ok {
			return &jobError{CodeDiskFull}
		}
	}
	return r.Root.Rename(tmp, name)
}
