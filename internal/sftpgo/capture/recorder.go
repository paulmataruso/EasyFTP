// SPDX-License-Identifier: AGPL-3.0-only

package capture

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/audit/writer"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
)

// PairWindow is how far apart the hook and the log line of one operation may
// be. They come from the same SFTPGo process within a few milliseconds.
const PairWindow = 10 * time.Second

// DB is the database handle the recorder needs (*pgxpool.Pool).
type DB interface {
	Begin(ctx context.Context) (pgx.Tx, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// AuditWriter writes one audit event inside tx (writer.Write).
type AuditWriter interface {
	Write(ctx context.Context, tx pgx.Tx, ev *audit.Event) error
}

type defaultWriter struct{}

func (defaultWriter) Write(ctx context.Context, tx pgx.Tx, ev *audit.Event) error {
	return writer.Write(ctx, tx, ev)
}

// Resolver looks up the actor and the project of an operation.
type Resolver interface {
	// User returns ErrUnknownUser when no such account exists.
	User(ctx context.Context, username string) (*UserInfo, error)
	// Project returns ErrUnknownProject when no project has this storage key.
	ProjectByStorageKey(ctx context.Context, key string) (*ProjectInfo, error)
}

// Errors from a Resolver.
var (
	ErrUnknownUser    = errors.New("capture: unknown user")
	ErrUnknownProject = errors.New("capture: unknown project")
)

// DirProber optionally says whether a real path is a directory (rename/copy
// payloads do not say). It runs after the operation, so the target path is
// tested. Without a prober every rename and copy is a file event.
type DirProber func(fsPath string) (isDir, known bool)

// Recorder records SFTPGo operations. It is safe for concurrent use.
type Recorder struct {
	DB       DB
	Audit    AuditWriter // nil: writer.Write
	Resolver Resolver
	// FTPPlain reports whether plain FTP is globally enabled (ProtocolSettings.FTP).
	FTPPlain func(ctx context.Context) (bool, error)
	IsDir    DirProber
	Log      *slog.Logger
}

func (r *Recorder) writer() AuditWriter {
	if r.Audit != nil {
		return r.Audit
	}
	return defaultWriter{}
}

func (r *Recorder) log() *slog.Logger {
	if r.Log != nil {
		return r.Log
	}
	return slog.Default()
}

// Result says what Record did.
type Result struct {
	Written  bool   // an audit event was written
	Dup      bool   // already recorded (hook retry, or paired with the other side)
	EventID  string // id of the event written
	Fallback bool   // the event is a FallbackType event
}

// Resolve resolves the actor, project and channel of op without writing.
func (r *Recorder) Resolve(ctx context.Context, op Op) (Target, error) {
	var t Target
	plain := false
	if r.FTPPlain != nil {
		p, err := r.FTPPlain(ctx)
		if err != nil {
			return t, fmt.Errorf("protocol settings: %w", err)
		}
		plain = p
	}
	if src, ok := SourceFor(op.Protocol, plain, op.Encrypted); ok {
		t.Source = src
	}
	if op.Username != "" {
		u, err := r.Resolver.User(ctx, op.Username)
		switch {
		case err == nil:
			t.User = u
		case errors.Is(err, ErrUnknownUser):
		default:
			return t, err
		}
	}
	if op.FSPath != "" {
		if key, rel, ok := ProjectOf(op.FSPath); ok {
			p, err := r.Resolver.ProjectByStorageKey(ctx, key)
			switch {
			case err == nil:
				t.Proj, t.Rel = p, rel
			case errors.Is(err, ErrUnknownProject):
			default:
				return t, err
			}
		}
	}
	if op.FSTarget != "" {
		if key, rel, ok := ProjectOf(op.FSTarget); ok {
			t.RelTarget = rel
			if t.Proj != nil {
				if p, err := r.Resolver.ProjectByStorageKey(ctx, key); err == nil && p.ID != t.Proj.ID {
					t.TargetKey = key
				}
			}
		}
	}
	if (op.Action == ActRename || op.Action == ActCopy) && r.IsDir != nil {
		probe := op.FSTarget
		if probe != "" {
			t.IsDir, _ = r.IsDir(probe)
		}
	}
	return t, nil
}

// Record writes the audit event of op in its own transaction, once. witness is
// true for a log line (then the hook/witness pairing rules in pair apply with
// the roles swapped). after, when non-nil, runs in the same transaction after
// the event (the witness advances its log offset there). A non-nil error means
// nothing was committed and the caller must fail (hook: non-2xx; witness: retry
// later). An event the writer rejects is retried once as a FallbackType event
// so the operation is never lost.
func (r *Recorder) Record(ctx context.Context, op Op, witness bool, after func(ctx context.Context, tx pgx.Tx, res Result) error) (Result, error) {
	t, err := r.Resolve(ctx, op)
	if err != nil {
		return Result{}, err
	}
	return r.RecordResolved(ctx, op, t, witness, after)
}

// RecordResolved is Record for a caller that already ran Resolve for op (the
// hooks resolve once per call and reuse the target instead of repeating the
// user, project and settings lookups).
func (r *Recorder) RecordResolved(ctx context.Context, op Op, t Target, witness bool, after func(ctx context.Context, tx pgx.Tx, res Result) error) (Result, error) {
	t.Backfill = witness || op.Recovered
	res, err := r.recordTx(ctx, op, t, witness, after)
	if err != nil && errors.Is(err, writer.ErrInvalidEvent) && !t.ForceFallback {
		r.log().Error("capture: event rejected, recording fallback", "action", op.Action, "err", err)
		t.ForceFallback = true
		return r.recordTx(ctx, op, t, witness, after)
	}
	return res, err
}

func (r *Recorder) recordTx(ctx context.Context, op Op, t Target, witness bool, after func(ctx context.Context, tx pgx.Tx, res Result) error) (Result, error) {
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return Result{}, err
	}
	res, err := r.RecordIn(ctx, tx, op, t, witness)
	if err != nil {
		return Result{}, err // RecordIn rolled back
	}
	if after != nil {
		if err := after(ctx, tx, res); err != nil {
			_ = tx.Rollback(context.WithoutCancel(ctx))
			return Result{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return Result{}, err
	}
	return res, nil
}

// RecordIn is the body of Record inside the caller's transaction. On error the
// transaction has been rolled back.
func (r *Recorder) RecordIn(ctx context.Context, tx pgx.Tx, op Op, t Target, witness bool) (Result, error) {
	fail := func(err error) (Result, error) {
		_ = tx.Rollback(context.WithoutCancel(ctx))
		return Result{}, err
	}
	key := op.BaseKey()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, key); err != nil {
		return fail(err)
	}
	dup, err := pair(ctx, tx, op, key, witness)
	if err != nil {
		return fail(err)
	}
	if dup {
		return Result{Dup: true}, nil
	}

	transfer := op.Action == ActPreUpload || op.Action == ActPreDownload || op.Action == ActUpload || op.Action == ActDownload
	if transfer && t.Proj != nil {
		id, err := r.transferID(ctx, tx, op, t, key)
		if err != nil {
			return fail(err)
		}
		t.TransferID = id
	}
	ev, err := BuildEvent(op, t)
	if errors.Is(err, ErrNoEvent) {
		// Acknowledged by design; remember the key so a retry is a no-op.
		if err := r.insertOp(ctx, tx, op, key, witness, ""); err != nil {
			return fail(err)
		}
		return Result{}, nil
	}
	if err != nil {
		return fail(err)
	}
	if ev.TransferID == "" && transfer {
		ev.TransferID = TransferUUID(key, op.TS.UnixNano())
	}
	if err := r.write(ctx, tx, ev); err != nil {
		return Result{}, err // the audit writer already rolled back
	}
	if err := r.insertOp(ctx, tx, op, key, witness, ev.ID); err != nil {
		return fail(err)
	}
	if err := r.closeTransfer(ctx, tx, op, t, ev); err != nil {
		return fail(err)
	}
	return Result{Written: true, EventID: ev.ID, Fallback: ev.EventType == FallbackType}, nil
}

func (r *Recorder) write(ctx context.Context, tx pgx.Tx, ev *audit.Event) error {
	return r.writer().Write(ctx, tx, ev)
}

// pair applies the dedupe rules under the key lock and reports whether the
// operation is already accounted for. For a witness line that matches an
// unclaimed hook row (or a hook that matches an unclaimed witness row) the
// rows are linked and no second event is written.
func pair(ctx context.Context, tx pgx.Tx, op Op, key string, witness bool) (bool, error) {
	if witness {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM app.protocol_ops WHERE witness_pos = $1`, op.LogPos).Scan(&n); err != nil {
			return false, err
		}
		if n > 0 {
			return true, nil
		}
		var id int64
		err := tx.QueryRow(ctx, `SELECT id FROM app.protocol_ops
			WHERE base_key = $1 AND hook_at IS NOT NULL AND witness_at IS NULL AND op_ts BETWEEN $2 AND $3
			ORDER BY abs(extract(epoch FROM (op_ts - $4::timestamptz))) LIMIT 1 FOR UPDATE`,
			key, op.TS.Add(-PairWindow), op.TS.Add(PairWindow), op.TS).Scan(&id)
		if err == nil {
			_, err = tx.Exec(ctx, `UPDATE app.protocol_ops SET witness_at = now(), witness_pos = $2 WHERE id = $1`, id, op.LogPos)
			return true, err
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	// hook side
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM app.protocol_ops WHERE base_key = $1 AND hook_ns = $2`, key, op.HookNS).Scan(&n); err != nil {
		return false, err
	}
	if n > 0 {
		return true, nil // a retried hook delivery
	}
	if !Witnessed(op.Action) {
		return false, nil
	}
	var id int64
	err := tx.QueryRow(ctx, `SELECT id FROM app.protocol_ops
		WHERE base_key = $1 AND hook_at IS NULL AND witness_at IS NOT NULL AND op_ts BETWEEN $2 AND $3
		ORDER BY abs(extract(epoch FROM (op_ts - $4::timestamptz))) LIMIT 1 FOR UPDATE`,
		key, op.TS.Add(-PairWindow), op.TS.Add(PairWindow), op.TS).Scan(&id)
	if err == nil {
		// The witness already backfilled this operation: claim its row.
		_, err = tx.Exec(ctx, `UPDATE app.protocol_ops SET hook_at = now(), hook_ns = $2 WHERE id = $1`, id, nilIfZero(op.HookNS))
		return true, err
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return false, err
}

func (r *Recorder) insertOp(ctx context.Context, tx pgx.Tx, op Op, key string, witness bool, eventID string) error {
	var evID any
	if eventID != "" {
		evID = eventID
	}
	if witness {
		_, err := tx.Exec(ctx, `INSERT INTO app.protocol_ops (base_key, op_kind, op_ts, witness_at, witness_pos, witness_event_id)
			VALUES ($1,$2,$3,now(),$4,$5::uuid)`, key, op.Action, op.TS, op.LogPos, evID)
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO app.protocol_ops (base_key, op_kind, op_ts, hook_at, hook_ns, hook_event_id)
		VALUES ($1,$2,$3,now(),$4,$5::uuid)`, key, op.Action, op.TS, nilIfZero(op.HookNS), evID)
	return err
}

// transferID returns the transfer id for a protocol upload or download and
// keeps app.transfers in step: a pre-* hook opens a row, the terminal action
// finds the open row of the same session and path.
func (r *Recorder) transferID(ctx context.Context, tx pgx.Tx, op Op, t Target, key string) (string, error) {
	dir := "upload"
	if op.Action == ActPreDownload || op.Action == ActDownload {
		dir = "download"
	}
	switch op.Action {
	case ActPreUpload, ActPreDownload:
		id := ids.New()
		_, err := tx.Exec(ctx, `INSERT INTO app.transfers (id, direction, source, user_id, project_id, path, state, started_at, external_ref, client_ip)
			VALUES ($1::uuid,$2,$3,$4::uuid,$5::uuid,$6,'started',$7,$8,$9::inet)`,
			id, dir, string(t.Source), userID(t), t.Proj.ID, t.Rel, op.TS, op.SessionID, nilIfEmpty(op.IP))
		return id, err
	}
	var id string
	err := tx.QueryRow(ctx, `SELECT id::text FROM app.transfers
		WHERE external_ref = $1 AND path = $2 AND direction = $3 AND state IN ('started','in_progress','finalizing')
		ORDER BY started_at DESC LIMIT 1 FOR UPDATE`, op.SessionID, t.Rel, dir).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return TransferUUID(key, op.TS.UnixNano()), nil
	}
	return id, err
}

func (r *Recorder) closeTransfer(ctx context.Context, tx pgx.Tx, op Op, t Target, ev *audit.Event) error {
	if op.Action != ActUpload && op.Action != ActDownload || t.Proj == nil {
		return nil
	}
	state := "completed"
	switch ev.EventType {
	case "file.upload.failed":
		state = "failed"
	case "file.download.interrupted":
		state = "interrupted"
	}
	_, err := tx.Exec(ctx, `UPDATE app.transfers SET state = $2, bytes_transferred = $3, ended_at = $4, last_progress_at = $4, error = $5
		WHERE id = $1::uuid AND state IN ('started','in_progress','finalizing')`,
		ev.TransferID, state, op.Size, op.TS, nilIfEmpty(ev.FailureReason))
	return err
}

func userID(t Target) any {
	if t.User == nil {
		return nil
	}
	return t.User.ID
}

func nilIfZero(n int64) any {
	if n == 0 {
		return nil
	}
	return n
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// RelBase is a convenience for tests and callers needing the base name.
func RelBase(rel string) string { return path.Base(rel) }

// RecordDenied writes a security.access.denied event for a refused pre-hook in
// its own transaction. The caller denies the operation whatever the outcome.
func (r *Recorder) RecordDenied(ctx context.Context, op Op, t Target, reason string) error {
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return err
	}
	if err := r.write(ctx, tx, Denied(op, t, reason)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Session is a connect or disconnect hook call.
type Session struct {
	Ended      bool
	Username   string // disconnect only
	Protocol   string
	IP         string
	DurationMS int64
	At         time.Time
}

// RecordSession writes the session.start or session.end event. Connect hooks
// carry no username (the login has not happened yet), so the actor is
// anonymous; disconnect hooks name the user. These cover logins SFTPGo
// validated from its auth cache without calling the auth hook.
func (r *Recorder) RecordSession(ctx context.Context, s Session) error {
	typ := SessionStarted
	if s.Ended {
		typ = SessionEnded
	}
	op := Op{Username: s.Username, Protocol: s.Protocol, IP: s.IP, TS: s.At}
	t, err := r.Resolve(ctx, op)
	if err != nil {
		return err
	}
	if t.Source == "" {
		t.Source = "sftp"
	}
	ev := writer.NewEvent(writer.WithRequest(ctx, request(op, t)), typ)
	ev.OccurredAt = s.At.UTC()
	ev.Metadata = map[string]any{"protocol": string(t.Source)}
	if s.Ended {
		ev.Metadata["duration_ms"] = s.DurationMS
	}
	return r.recordPlain(ctx, ev)
}

func (r *Recorder) recordPlain(ctx context.Context, ev *audit.Event) error {
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return err
	}
	if err := r.write(ctx, tx, ev); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
