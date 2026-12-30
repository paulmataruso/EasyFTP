// SPDX-License-Identifier: AGPL-3.0-only

package office

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/audit/writer"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// Storage is the part of files.Service used here: all content goes through the
// ordinary ingest and version pipeline.
type Storage interface {
	Get(ctx context.Context, id pgtype.UUID) (files.Node, error)
	GetProject(ctx context.Context, id pgtype.UUID) (files.Project, error)
	IngestFromStaging(ctx context.Context, p files.IngestParams) (files.IngestResult, error)
	ReplaceFromStaging(ctx context.Context, nodeID pgtype.UUID, p files.IngestParams) (files.IngestResult, error)
}

// DocServer is implemented by *Client.
type DocServer interface {
	Convert(ctx context.Context, r ConvertRequest) (string, error)
	Download(ctx context.Context, rawURL string) (io.ReadCloser, int64, error)
	// Internal turns a Document Server file URL into the one it reaches itself at.
	Internal(rawURL string) (string, error)
}

// Grant is what a user may do at a path right now.
type Grant struct {
	Perms    authz.PermSet
	Username string
}

// PermsFunc evaluates a user's permissions. A user or project that no longer
// gives access yields an empty Grant, not an error.
type PermsFunc func(ctx context.Context, userID, projectID, path string) (Grant, error)

// Transfer is the app.transfers row of content written for a user.
type Transfer struct {
	ID, UserID, ProjectID, NodeID pgtype.UUID
	Path                          string
	Bytes                         int64
}

// TxOps are the writes that commit together with the content change.
type TxOps interface {
	SetOfficeSessionContent(ctx context.Context, p sqlc.SetOfficeSessionContentParams) error
	SucceedConversionJob(ctx context.Context, p sqlc.SucceedConversionJobParams) (int64, error)
	UploadsLockProject(ctx context.Context, projectID string) error
	UploadsProjectQuota(ctx context.Context, id pgtype.UUID) (sqlc.UploadsProjectQuotaRow, error)
	InsertTransfer(ctx context.Context, t Transfer) error
	Audit(ctx context.Context, ev *audit.Event) error
}

type pgTx struct {
	*sqlc.Queries
	tx pgx.Tx
}

// PGTx is the production TxOps.
func PGTx(tx pgx.Tx) TxOps { return pgTx{Queries: sqlc.New(tx), tx: tx} }

func (p pgTx) InsertTransfer(ctx context.Context, t Transfer) error {
	_, err := p.tx.Exec(ctx, `INSERT INTO app.transfers (id, direction, source, user_id, project_id, node_id, path, state,
		bytes_expected, bytes_transferred, started_at, last_progress_at, ended_at)
		VALUES ($1,'upload','web',$2,$3,$4,$5,'completed',$6,$6, now(), now(), now())`,
		t.ID, t.UserID, t.ProjectID, t.NodeID, t.Path, t.Bytes)
	return err
}

func (p pgTx) Audit(ctx context.Context, ev *audit.Event) error { return writer.Write(ctx, p.tx, ev) }

// errTooLarge and errDiskFull stop a download into staging.
var (
	errTooLarge = errors.New("office: result is too large")
	errDiskFull = errors.New("office: not enough free disk space")
)

// maxResultBytes bounds any file fetched from the Document Server or generated here.
const maxResultBytes = 2 << 30

// FloorCheck reports whether size more bytes may be written (diskfloor.Floor.Check).
type FloorCheck func(ctx context.Context, size int64) (bool, error)

// stage writes a new file in dir (inside DATA_ROOT/staging) through fill and
// returns its path; the caller removes it (a successful ingest moves it away).
func stage(dir string, fill func(w io.Writer) error) (string, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", err
	}
	name := filepath.Join(dir, ids.String(ids.NewUUID()))
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o640)
	if err != nil {
		return "", err
	}
	err = fill(f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return name, nil
}

// stageDownload fetches a Document Server file into staging, above the disk floor.
func stageDownload(ctx context.Context, ds DocServer, floor FloorCheck, dir, url string) (string, error) {
	body, n, err := ds.Download(ctx, url)
	if err != nil {
		return "", err
	}
	defer body.Close()
	if n > maxResultBytes {
		return "", errTooLarge
	}
	if floor != nil {
		if ok, err := floor(ctx, max(n, 0)); err != nil {
			return "", err
		} else if !ok {
			return "", errDiskFull
		}
	}
	name, err := stage(dir, func(w io.Writer) error {
		got, err := io.Copy(w, io.LimitReader(body, maxResultBytes+1))
		if err == nil && got > maxResultBytes {
			err = errTooLarge
		}
		return err
	})
	if err != nil || n >= 0 || floor == nil {
		return name, err
	}
	// The length was not announced: check the floor now the bytes are on disk.
	ok, err := floor(ctx, 0)
	if err == nil && !ok {
		err = errDiskFull
	}
	if err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return name, nil
}

// fileEvent is an audit event about a file, on behalf of a user.
func fileEvent(typ string, out audit.Outcome, p files.Project, n files.Node, userID, username string) *audit.Event {
	ev := &audit.Event{
		EventType: typ, Category: "file", Outcome: out, Severity: audit.SevInfo,
		ActorType: audit.ActorUser, ActorUserID: userID, ActorUsername: username,
		ClientID: p.ClientID, ProjectID: p.IDString(), Source: "web",
		ObjectType: "file", ObjectID: ids.String(n.ID), ObjectName: n.Name, ObjectPath: n.Path,
	}
	if userID == "" {
		ev.ActorType, ev.ActorUsername = audit.ActorSystem, ""
	}
	if out != audit.OutcomeSuccess {
		ev.Severity = audit.SevWarning
	}
	return ev
}
