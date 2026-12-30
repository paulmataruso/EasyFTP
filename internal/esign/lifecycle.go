// SPDX-License-Identifier: AGPL-3.0-only

package esign

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/files/paths"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

var (
	// ErrSourceGone means the document that was sent no longer exists.
	ErrSourceGone = errors.New("esign: the document is no longer available")
	// ErrNotOpen means the request was already signed, declined, canceled or
	// has expired.
	ErrNotOpen = errors.New("esign: the request is not open")
	// ErrNoSpace means the executed copy does not fit (quota or disk floor).
	ErrNoSpace = errors.New("esign: not enough storage for the signed document")
)

// Storage is the part of files.Service used here.
type Storage interface {
	Get(ctx context.Context, id pgtype.UUID) (files.Node, error)
	OpenFile(ctx context.Context, id pgtype.UUID) (*os.File, files.Node, error)
	ListVersions(ctx context.Context, nodeID pgtype.UUID) ([]sqlc.AppFileVersion, error)
	OpenVersion(ctx context.Context, id pgtype.UUID) (*os.File, sqlc.AppFileVersion, error)
	IngestFromStaging(ctx context.Context, p files.IngestParams) (files.IngestResult, error)
}

// ReadLimited reads a document of at most MaxSourceBytes.
func ReadLimited(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxSourceBytes+1))
	if err == nil && len(data) > MaxSourceBytes {
		err = ErrTooLarge
	}
	return data, err
}

// OpenSource returns a file holding exactly the bytes that were sent for
// signing, verified by hash and positioned at its start, and their number: the
// current file while it is unchanged, else the version that holds them. The
// caller closes it.
func OpenSource(ctx context.Context, st Storage, r sqlc.AppSignatureRequest) (*os.File, int64, files.Node, error) {
	n, err := st.Get(ctx, r.NodeID)
	if err != nil {
		if files.Code(err) == files.CodeNotFound {
			err = ErrSourceGone
		}
		return nil, 0, n, err
	}
	if n.Kind != "file" || n.ProjectID != r.ProjectID {
		return nil, 0, n, ErrSourceGone
	}
	// match hashes without holding the document in memory; it closes f unless
	// f is the one.
	match := func(f *os.File) (size int64, ok bool, err error) {
		defer func() {
			if !ok {
				_ = f.Close()
			}
		}()
		h := sha256.New()
		size, err = io.Copy(h, io.LimitReader(f, MaxSourceBytes+1))
		if err != nil || size > MaxSourceBytes || !bytes.Equal(h.Sum(nil), r.SourceSha256) {
			return 0, false, err
		}
		if _, err = f.Seek(0, io.SeekStart); err != nil {
			return 0, false, err
		}
		return size, true, nil
	}
	f, _, err := st.OpenFile(ctx, n.ID)
	if err != nil {
		return nil, 0, n, err
	}
	if size, ok, err := match(f); ok {
		return f, size, n, nil
	} else if err != nil {
		return nil, 0, n, err
	}
	versions, err := st.ListVersions(ctx, n.ID)
	if err != nil {
		return nil, 0, n, err
	}
	for _, v := range versions {
		if !bytes.Equal(v.Sha256, r.SourceSha256) || v.PurgedAt.Valid {
			continue
		}
		f, _, err := st.OpenVersion(ctx, v.ID)
		if err != nil {
			return nil, 0, n, err
		}
		if size, ok, err := match(f); ok {
			return f, size, n, nil
		} else if err != nil {
			return nil, 0, n, err
		}
	}
	return nil, 0, n, ErrSourceGone
}

// SignedName is the file name of the executed copy.
func SignedName(source string) string {
	base := source
	if ext := filepath.Ext(source); strings.EqualFold(ext, ".pdf") {
		base = source[:len(source)-len(ext)]
	}
	const suffix = " (signed).pdf"
	// Leave room for the suffix and a keep-both counter within 255 bytes.
	for len(base) > 255-len(suffix)-8 {
		_, n := utf8.DecodeLastRuneInString(base)
		base = base[:len(base)-n]
	}
	return strings.TrimRight(base, " .") + suffix
}

// Signing saves executed documents.
type Signing struct {
	Files Storage
	// Floor reports whether size more bytes may be written; nil skips the check.
	Floor func(ctx context.Context, size int64) (bool, error)
	// StagingDir is inside DATA_ROOT/staging.
	StagingDir string
}

// Signer is who signed and from where.
type Signer struct {
	Mark
	Kind      string // typed or drawn
	UserAgent string
}

// Complete stamps the document and stores it as a new file beside the source.
// The request is marked signed, and onCommit run, inside the transaction that
// creates the file: a request is signed at most once, and never without its
// executed copy.
func (s Signing) Complete(ctx context.Context, r sqlc.AppSignatureRequest, who Signer, actor files.Actor,
	onCommit func(ctx context.Context, tx pgx.Tx, res files.IngestResult) error) (files.IngestResult, error) {
	var none files.IngestResult
	var field Field
	if err := json.Unmarshal(r.Field, &field); err != nil {
		return none, err
	}
	tmp, n, err := s.render(ctx, r, field, who.Mark)
	if err != nil {
		return none, err
	}
	defer os.Remove(tmp) // a successful ingest has moved it away
	dir, _ := paths.Split(n.Path)
	transfer := ids.NewUUID()
	return s.Files.IngestFromStaging(ctx, files.IngestParams{
		ProjectID: r.ProjectID, Path: paths.Join(dir, SignedName(n.Name)), StagingFile: tmp,
		TransferID: ids.String(transfer), Conflict: files.ConflictKeepBoth, Actor: actor,
		OnIngested: func(ctx context.Context, tx pgx.Tx, res files.IngestResult) error {
			q := sqlc.New(tx)
			// Web uploads reserve quota under this lock.
			if err := q.UploadsLockProject(ctx, ids.String(r.ProjectID)); err != nil {
				return err
			}
			qt, err := q.UploadsProjectQuota(ctx, r.ProjectID)
			if err != nil {
				return err
			}
			if qt.QuotaBytes.Valid && qt.UsedBytes+qt.ReservedBytes > qt.QuotaBytes.Int64 {
				return ErrNoSpace
			}
			rows, err := q.MarkSignatureSigned(ctx, sqlc.MarkSignatureSignedParams{
				ID: r.ID, Now: pgtype.Timestamptz{Time: who.At, Valid: true},
				SignerName: text(who.Name), SignerIp: text(who.IP), SignerUserAgent: text(who.UserAgent),
				SignatureKind: text(who.Kind), ResultNodeID: res.Node.ID,
			})
			if err != nil {
				return err
			}
			if rows != 1 {
				return ErrNotOpen
			}
			return onCommit(ctx, tx, res)
		},
	})
}

// render writes the stamped copy to a staging file. The processing slot covers
// everything that holds the document in memory.
func (s Signing) render(ctx context.Context, r sqlc.AppSignatureRequest, field Field, m Mark) (string, files.Node, error) {
	release, err := acquire(ctx)
	if err != nil {
		return "", files.Node{}, err
	}
	defer release()
	f, _, n, err := OpenSource(ctx, s.Files, r)
	if err != nil {
		return "", n, err
	}
	src, err := ReadLimited(f)
	_ = f.Close()
	if err != nil {
		return "", n, err
	}
	out, err := stamp(ctx, src, field, m)
	if err != nil {
		return "", n, err
	}
	if s.Floor != nil {
		ok, err := s.Floor(ctx, int64(len(out)))
		if err != nil {
			return "", n, err
		}
		if !ok {
			return "", n, ErrNoSpace
		}
	}
	tmp, err := stage(s.StagingDir, out)
	return tmp, n, err
}

func text(s string) pgtype.Text { return pgtype.Text{String: s, Valid: s != ""} }

func stage(dir string, data []byte) (string, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", err
	}
	name := filepath.Join(dir, ids.String(ids.NewUUID()))
	if err := os.WriteFile(name, data, 0o640); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return name, nil
}
