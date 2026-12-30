// SPDX-License-Identifier: AGPL-3.0-only

package office

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"os"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/files/paths"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// Job statuses (app.conversion_jobs.status).
const (
	JobQueued    = "queued"
	JobRunning   = "running"
	JobSucceeded = "succeeded"
	JobFailed    = "failed"
)

const (
	maxAttempts  = 3
	leaseSeconds = 15 * 60
	convertLimit = 10 * time.Minute
	scanWaitMax  = time.Hour
)

// Jobs is the conversion queue (sqlc.Queries).
type Jobs interface {
	ClaimConversionJob(ctx context.Context, leaseSecs int32) (sqlc.AppConversionJob, error)
	RequeueConversionJob(ctx context.Context, p sqlc.RequeueConversionJobParams) error
	FailConversionJob(ctx context.Context, p sqlc.FailConversionJobParams) error
}

// Source opens the current content of a file (files.Service.OpenFile).
type Source func(ctx context.Context, id pgtype.UUID) (*os.File, files.Node, error)

// Runner performs conversion jobs in the worker.
type Runner struct {
	Jobs  Jobs
	Files Storage
	Open  Source
	DS    DocServer
	Perms PermsFunc
	// Scan reports whether the source may be read ("" reason), or why not.
	Scan  func(ctx context.Context, n files.Node) (reason string, err error)
	Floor FloorCheck
	// Quota reports whether the project has room for size more bytes.
	Quota    func(ctx context.Context, projectID pgtype.UUID, size int64) (bool, error)
	Writable func() bool
	Tx       func(pgx.Tx) TxOps
	Record   func(ctx context.Context, ev *audit.Event) error
	LinkKey  []byte // app-only secret signing content links
	AppURL   string // http://app:8080, as the Document Server reaches it
	// StagingDir is inside DATA_ROOT/staging.
	StagingDir string
	Log        *slog.Logger
	Now        func() time.Time
}

// ContentPath is the API path of content links, before the token.
const ContentPath = "/api/v1/office/content/"

// ContentURL is the link the Document Server downloads a node's content from,
// signed with an app-only secret.
func ContentURL(linkKey []byte, appURL string, n files.Node, now time.Time) string {
	return appURL + ContentPath + SignLink(linkKey, Link{Kind: LinkContent, NodeID: ids.String(n.ID),
		VersionNo: n.VersionNo, SHA256: hex.EncodeToString(n.Sha256)}, now, ContentTTL)
}

// jobError ends a job with a code the UI can show.
type jobError struct {
	code  string
	cause error
}

func (e *jobError) Error() string {
	if e.cause != nil {
		return e.code + ": " + e.cause.Error()
	}
	return e.code
}

var errWait = errors.New("office: source is waiting for its virus scan")

// errStaleJob: the job is no longer this runner's (its lease ran out and another
// runner took it, or it already ended).
var errStaleJob = errors.New("office: conversion job was taken over")

func permanent(code string) error { return &jobError{code: code} }

// classify splits failures into final (with a code) and retryable ones.
func classify(err error) (code string, final bool) {
	var je *jobError
	var ce *ConversionError
	switch {
	case errors.As(err, &je):
		return je.code, true
	case errors.As(err, &ce):
		return "conversion_failed", ce.Permanent()
	case errors.Is(err, errImage):
		return "invalid_image", true
	case errors.Is(err, errTooLarge):
		return "too_large", true
	case errors.Is(err, errDiskFull):
		return "disk_full", false
	}
	switch files.Code(err) {
	case files.CodeNotFound:
		return "source_missing", true
	case files.CodeNameInvalid, files.CodeNameConflict:
		return "name_invalid", true
	}
	return "conversion_failed", false
}

// RunOnce claims and performs one job; ran is false when the queue is empty.
// A job that fails is recorded on the job and is not an error here.
func (r *Runner) RunOnce(ctx context.Context) (ran bool, err error) {
	if r.Writable != nil && !r.Writable() {
		return false, nil
	}
	job, err := r.Jobs.ClaimConversionJob(ctx, leaseSeconds)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if job.Attempts > maxAttempts { // the worker died under it every time
		return true, r.fail(ctx, job, "conversion_failed", nil)
	}
	err = r.perform(ctx, job)
	now := time.Now
	if r.Now != nil {
		now = r.Now
	}
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, errStaleJob):
		if r.Log != nil {
			r.Log.Warn("conversion result dropped", "job", ids.String(job.ID), "err", err)
		}
		return true, nil
	case errors.Is(err, errWait) && now().Sub(job.CreatedAt.Time) < scanWaitMax:
		return true, r.Jobs.RequeueConversionJob(ctx, sqlc.RequeueConversionJobParams{ID: job.ID, Attempts: job.Attempts - 1, DelaySecs: 15})
	case errors.Is(err, errWait):
		return true, r.fail(ctx, job, "scan_pending", err)
	}
	code, final := classify(err)
	if !final && job.Attempts < maxAttempts {
		if r.Log != nil {
			r.Log.Warn("conversion failed, will retry", "job", ids.String(job.ID), "attempt", job.Attempts, "err", err)
		}
		return true, r.Jobs.RequeueConversionJob(ctx, sqlc.RequeueConversionJobParams{ID: job.ID, Attempts: job.Attempts, DelaySecs: 20 * job.Attempts})
	}
	return true, r.fail(ctx, job, code, err)
}

func (r *Runner) fail(ctx context.Context, job sqlc.AppConversionJob, code string, cause error) error {
	if r.Log != nil {
		r.Log.Warn("conversion failed", "job", ids.String(job.ID), "code", code, "err", cause)
	}
	if err := r.Jobs.FailConversionJob(ctx, sqlc.FailConversionJobParams{ID: job.ID, ErrorCode: pgtype.Text{String: code, Valid: true}}); err != nil {
		return err
	}
	p, err := r.Files.GetProject(ctx, job.ProjectID)
	if err != nil {
		return err
	}
	n := files.Node{ID: job.SourceNodeID, Name: job.SourceName, Path: "/(deleted)/" + ids.String(job.SourceNodeID)}
	if got, err := r.Files.Get(ctx, job.SourceNodeID); err == nil {
		n = got
	}
	g, _ := r.Perms(ctx, ids.String(job.RequestedBy), p.IDString(), n.Path)
	ev := fileEvent("file.conversion.failed", audit.OutcomeFailure, p, n, ids.String(job.RequestedBy), g.Username)
	ev.FailureReason = code
	ev.Metadata = map[string]any{"job_id": ids.String(job.ID), "target": job.Target}
	return r.Record(ctx, ev)
}

func (r *Runner) perform(ctx context.Context, job sqlc.AppConversionJob) error {
	src, err := r.Files.Get(ctx, job.SourceNodeID)
	if err != nil {
		return err
	}
	if src.Kind != "file" || src.ProjectID != job.ProjectID {
		return permanent("source_missing")
	}
	if !slices.Contains(Targets(src.Name), job.Target) {
		return permanent("convert_unsupported")
	}
	proj, err := r.Files.GetProject(ctx, src.ProjectID)
	if err != nil {
		return err
	}
	dir, name := paths.Split(src.Path)
	uid := ids.String(job.RequestedBy)
	// Permissions may have changed since the job was queued.
	read, err := r.Perms(ctx, uid, proj.IDString(), src.Path)
	if err != nil {
		return err
	}
	write, err := r.Perms(ctx, uid, proj.IDString(), dir)
	if err != nil {
		return err
	}
	if !read.Perms.Has(authz.PermDownload) || !write.Perms.Has(authz.PermUpload) {
		return permanent("not_permitted")
	}
	if r.Scan != nil {
		reason, err := r.Scan(ctx, src)
		switch {
		case err != nil:
			return err
		case reason == "scan_pending":
			return errWait
		case reason != "":
			return permanent(reason)
		}
	}
	size := src.SizeBytes.Int64
	if r.Quota != nil {
		if ok, err := r.Quota(ctx, src.ProjectID, size); err != nil {
			return err
		} else if !ok {
			return permanent("quota_exceeded")
		}
	}
	if r.Floor != nil {
		if ok, err := r.Floor(ctx, size); err != nil {
			return err
		} else if !ok {
			return errDiskFull
		}
	}

	var tmp string
	if IsImage(src.Name) {
		f, _, err := r.Open(ctx, src.ID)
		if err != nil {
			return err
		}
		tmp, err = stage(r.StagingDir, func(w io.Writer) error { return ImageToPDF(w, f) })
		f.Close()
		if err != nil {
			return err
		}
	} else {
		now := time.Now()
		cctx, cancel := context.WithTimeout(ctx, convertLimit)
		defer cancel()
		url, err := r.DS.Convert(cctx, ConvertRequest{Key: DocKey(ids.String(src.ID), src.VersionNo, src.Sha256, ids.String(job.ID)),
			Title: src.Name, URL: ContentURL(r.LinkKey, r.AppURL, src, now), From: Ext(src.Name), To: job.Target})
		if err != nil {
			return err
		}
		if tmp, err = stageDownload(cctx, r.DS, r.Floor, r.StagingDir, url); err != nil {
			return err
		}
	}
	defer os.Remove(tmp)

	transfer := ids.NewUUID()
	_, err = r.Files.IngestFromStaging(ctx, files.IngestParams{
		ProjectID: src.ProjectID, Path: paths.Join(dir, outputName(name, job.Target)), StagingFile: tmp,
		TransferID: ids.String(transfer), Conflict: files.ConflictKeepBoth,
		Actor: files.Actor{UserID: uid, Username: write.Username, Source: "web"},
		OnIngested: func(ctx context.Context, tx pgx.Tx, res files.IngestResult) error {
			t := r.Tx(tx)
			if err := r.checkOutput(ctx, t, src.ProjectID); err != nil {
				return err
			}
			// The job succeeds together with its output, so a restart never makes a second copy.
			n, err := t.SucceedConversionJob(ctx, sqlc.SucceedConversionJobParams{ID: job.ID, ResultNodeID: res.Node.ID, Attempts: job.Attempts})
			if err != nil {
				return err
			}
			if n != 1 {
				return errStaleJob
			}
			if err := t.InsertTransfer(ctx, Transfer{ID: transfer, UserID: job.RequestedBy, ProjectID: src.ProjectID,
				NodeID: res.Node.ID, Path: res.Node.Path, Bytes: res.Node.SizeBytes.Int64}); err != nil {
				return err
			}
			ev := fileEvent("file.conversion.completed", audit.OutcomeSuccess, proj, src, uid, write.Username)
			ev.Metadata = map[string]any{"job_id": ids.String(job.ID), "target": job.Target, "bytes": res.Node.SizeBytes.Int64}
			return t.Audit(ctx, ev)
		},
	})
	return err
}

// checkOutput runs inside the ingest transaction, under the project's lock, with
// the output already counted in the project's usage: a result that takes the
// project over its quota or the disk below the floor is rolled back.
func (r *Runner) checkOutput(ctx context.Context, t TxOps, projectID pgtype.UUID) error {
	// Web uploads reserve quota under this second lock.
	if err := t.UploadsLockProject(ctx, ids.String(projectID)); err != nil {
		return err
	}
	q, err := t.UploadsProjectQuota(ctx, projectID)
	if err != nil {
		return err
	}
	if q.QuotaBytes.Valid && q.UsedBytes+q.ReservedBytes > q.QuotaBytes.Int64 {
		return permanent("quota_exceeded")
	}
	if r.Floor != nil {
		ok, err := r.Floor(ctx, 0) // the output is already on the data volume
		if err != nil {
			return err
		}
		if !ok {
			return errDiskFull
		}
	}
	return nil
}
