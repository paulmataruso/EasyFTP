// SPDX-License-Identifier: AGPL-3.0-only

// Package witness is audit capture's safety net: it tails SFTPGo's JSON log and
// guarantees every file operation and login SFTPGo performed has an audit event,
// whether or not the action hook landed (audit-system.md section 4.4). A
// missing event is backfilled with source "reconciler" and note "log_witness",
// and enough backfills raise a security event. The transfer reconciler (see
// transfers.go) does the same for long-running transfers.
package witness

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/audit/writer"
	"github.com/paulmataruso/easyftp/internal/sftpgo/capture"
)

// stateName is the app.witness_state row of the SFTPGo log.
const stateName = "sftpgo_log"

// Pool is the database handle the witness needs (*pgxpool.Pool).
type Pool interface {
	Begin(ctx context.Context) (pgx.Tx, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// LogWitness reads the SFTPGo log and reconciles it with the audit log.
type LogWitness struct {
	DB  Pool
	Rec *capture.Recorder
	// Path is the SFTPGo log file (SFTPGO_LOG_FILE_PATH), /srv/logs/sftpgo.log.
	Path string
	// Grace is how long a log line waits before the witness acts on it, so the
	// action hook and its retries (about 14 s) can land first. Default 30 s.
	Grace time.Duration
	// Threshold is the number of backfilled events that raises a security
	// event. Default 1: any backfill means a hook was missed.
	Threshold int
	// MaxBytes bounds the bytes read per Run; the rest is read next run.
	MaxBytes int64
	Now      func() time.Time
	Log      *slog.Logger
}

type state struct {
	inode, offset int64
	fingerprint   string
	pending       int64
}

func (w *LogWitness) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

func (w *LogWitness) log() *slog.Logger {
	if w.Log != nil {
		return w.Log
	}
	return slog.Default()
}

func (w *LogWitness) grace() time.Duration {
	if w.Grace > 0 {
		return w.Grace
	}
	return 30 * time.Second
}

func (w *LogWitness) threshold() int64 {
	if w.Threshold > 0 {
		return int64(w.Threshold)
	}
	return 1
}

func (w *LogWitness) maxBytes() int64 {
	if w.MaxBytes > 0 {
		return w.MaxBytes
	}
	return 32 << 20
}

func (w *LogWitness) load(ctx context.Context) (state, bool, error) {
	var s state
	err := w.DB.QueryRow(ctx, `SELECT inode, byte_offset, head_fingerprint, backfilled_pending FROM app.witness_state WHERE name = $1`,
		stateName).Scan(&s.inode, &s.offset, &s.fingerprint, &s.pending)
	if errors.Is(err, pgx.ErrNoRows) {
		return s, false, nil
	}
	return s, err == nil, err
}

func saveSQL() string {
	return `INSERT INTO app.witness_state (name, inode, byte_offset, head_fingerprint, backfilled_pending, updated_at)
		VALUES ($1,$2,$3,$4,$5,now())
		ON CONFLICT (name) DO UPDATE SET inode = $2, byte_offset = $3, head_fingerprint = $4, backfilled_pending = $5, updated_at = now()`
}

func (w *LogWitness) save(ctx context.Context, s state) error {
	_, err := w.DB.Exec(ctx, saveSQL(), stateName, s.inode, s.offset, s.fingerprint, s.pending)
	return err
}

func inodeOf(fi os.FileInfo) int64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return int64(st.Ino)
	}
	return 0
}

const fpBytes = 256

// fingerprint hashes the first bytes of the file: it detects a log that was
// replaced or truncated and rewritten under the same inode. It is empty until
// the file holds fpBytes bytes (the head is not stable before that).
func fingerprint(f *os.File) (string, error) {
	buf := make([]byte, fpBytes)
	n, err := f.ReadAt(buf, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	if n < fpBytes {
		return "", nil
	}
	h := sha256.Sum256(buf)
	return hex.EncodeToString(h[:]), nil
}

// Run does one pass: it processes every complete log line older than Grace
// that has not been processed, resumes across restarts and rotation, and
// raises the backfill alert when due.
func (w *LogWitness) Run(ctx context.Context) error {
	f, err := os.Open(w.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil // SFTPGo has not logged yet
	}
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	ino := inodeOf(fi)
	st, have, err := w.load(ctx)
	if err != nil {
		return err
	}
	budget := w.maxBytes()
	if !have {
		st = state{inode: ino}
	}
	if st.inode != ino {
		// The log was rotated. Finish the old file (found by inode) first.
		if rot := w.findRotated(st.inode); rot != "" {
			rf, err := os.Open(rot)
			if err == nil {
				rfi, _ := rf.Stat()
				if rfi != nil && inodeOf(rfi) == st.inode {
					if err := w.drain(ctx, rf, &st, false, &budget); err != nil {
						rf.Close()
						return err
					}
				}
				rf.Close()
			}
		} else {
			w.gap(ctx, "rotated log file not found; lines may be unwitnessed")
		}
		st = state{inode: ino, pending: st.pending}
		if err := w.save(ctx, st); err != nil {
			return err
		}
	} else if st.offset > fi.Size() {
		w.gap(ctx, "log file truncated; lines may be unwitnessed")
		st.offset, st.fingerprint = 0, ""
	} else if st.offset > 0 && st.fingerprint != "" {
		fp, err := fingerprint(f)
		if err != nil {
			return err
		}
		if fp != "" && fp != st.fingerprint {
			w.gap(ctx, "log file replaced under the same inode; lines may be unwitnessed")
			st.offset, st.fingerprint = 0, ""
		}
	}
	if err := w.drain(ctx, f, &st, true, &budget); err != nil {
		return err
	}
	return w.alert(ctx, &st)
}

// findRotated looks for the rotated log file with the given inode next to
// Path (lumberjack renames to name-<timestamp>.log).
func (w *LogWitness) findRotated(inode int64) string {
	dir, base := filepath.Split(w.Path)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	matches, _ := filepath.Glob(filepath.Join(dir, stem+"*"))
	for _, m := range matches {
		if m == w.Path || strings.HasSuffix(m, ".gz") {
			continue
		}
		if fi, err := os.Stat(m); err == nil && inodeOf(fi) == inode {
			return m
		}
	}
	return ""
}

// drain reads f from st.offset. With grace set it stops at the first
// operation line younger than Grace. The offset is committed in the same
// transaction as each backfilled event, so an event and its offset are atomic.
func (w *LogWitness) drain(ctx context.Context, f *os.File, st *state, grace bool, budget *int64) error {
	if _, err := f.Seek(st.offset, io.SeekStart); err != nil {
		return err
	}
	if fp, err := fingerprint(f); err == nil && fp != "" {
		st.fingerprint = fp
	}
	if _, err := f.Seek(st.offset, io.SeekStart); err != nil {
		return err
	}
	cutoff := w.now().Add(-w.grace())
	rd := bufio.NewReaderSize(f, 1<<20)
	dirty, lines := false, 0
	flush := func() error {
		if !dirty {
			return nil
		}
		dirty = false
		return w.save(ctx, *st)
	}
	for *budget > 0 {
		if err := ctx.Err(); err != nil {
			_ = flush()
			return err
		}
		line, err := rd.ReadBytes('\n')
		if err != nil { // EOF: a partial last line is left for the next run
			break
		}
		start := st.offset
		next := start + int64(len(line))
		*budget -= int64(len(line))
		pos := fmt.Sprintf("%d:%d", st.inode, start)
		op, kind, perr := capture.ParseLogLine(bytes.TrimSpace(line), pos)
		switch {
		case perr != nil || kind == capture.LogIgnore:
			st.offset = next
			dirty = true
			if lines++; lines%500 == 0 {
				if err := flush(); err != nil {
					return err
				}
			}
			continue
		}
		if grace && op.TS.After(cutoff) {
			break
		}
		if err := w.handle(ctx, st, op, kind, next); err != nil {
			_ = flush()
			return err
		}
		dirty = false // handle persisted the offset
	}
	return flush()
}

// handle reconciles one operation or login line and advances the offset in the
// same transaction.
func (w *LogWitness) handle(ctx context.Context, st *state, op capture.Op, kind capture.LogKind, next int64) error {
	after := func(ctx context.Context, tx pgx.Tx, res capture.Result) error {
		pending := st.pending
		if res.Written && kind == capture.LogOperation {
			pending++
		}
		_, err := tx.Exec(ctx, saveSQL(), stateName, st.inode, next, st.fingerprint, pending)
		if err == nil {
			st.pending = pending
		}
		return err
	}
	switch kind {
	case capture.LogOperation:
		_, err := w.Rec.Record(ctx, op, true, after)
		if err != nil {
			return fmt.Errorf("witness: backfill at %s: %w", op.LogPos, err)
		}
	case capture.LogLogin:
		if err := w.login(ctx, op, after); err != nil {
			return fmt.Errorf("witness: login at %s: %w", op.LogPos, err)
		}
	}
	st.offset = next
	return nil
}

// loginWindow is how close an auth hook event must be to a login log line.
const loginWindow = 3 * time.Second

// login ensures a successful login in the log has an auth.login.succeeded
// event. Logins SFTPGo validated from its auth cache never called the auth
// hook, so they are backfilled here (they do not count toward the alert).
func (w *LogWitness) login(ctx context.Context, op capture.Op, after func(context.Context, pgx.Tx, capture.Result) error) error {
	t, err := w.Rec.Resolve(ctx, op)
	if err != nil {
		return err
	}
	var exists bool
	if op.IP != "" {
		err = w.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM audit.events WHERE event_type = 'auth.login.succeeded'
			AND lower(actor_username) = lower($1) AND source_ip = $2::inet AND occurred_at BETWEEN $3 AND $4)`,
			op.Username, op.IP, op.TS.Add(-loginWindow), op.TS.Add(loginWindow)).Scan(&exists)
	} else {
		err = w.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM audit.events WHERE event_type = 'auth.login.succeeded'
			AND lower(actor_username) = lower($1) AND occurred_at BETWEEN $2 AND $3)`,
			op.Username, op.TS.Add(-loginWindow), op.TS.Add(loginWindow)).Scan(&exists)
	}
	if err != nil {
		return err
	}
	tx, err := w.DB.Begin(ctx)
	if err != nil {
		return err
	}
	if !exists && t.User != nil && t.Source != "" {
		ev := writer.NewEvent(writer.WithRequest(ctx, writer.Request{
			ActorType: audit.ActorUser, ActorUserID: t.User.ID, ActorUsername: t.User.Username, ActorKind: t.User.Kind,
			ActorRole: t.User.Role, ClientID: t.User.ClientID, Source: "reconciler", UserAgent: "sftpgo", SessionRef: op.SessionID,
			IP: ipOf(op.IP)}), "auth.login.succeeded")
		ev.OccurredAt = op.TS.UTC()
		ev.Metadata = map[string]any{"protocol": string(t.Source), "recovered": true, "note": "log_witness"}
		if err := writer.Write(ctx, tx, ev); err != nil {
			return err
		}
		if err := after(ctx, tx, capture.Result{}); err != nil {
			_ = tx.Rollback(context.WithoutCancel(ctx))
			return err
		}
		return tx.Commit(ctx)
	}
	if !exists && t.User == nil {
		w.log().Warn("witness: login of an unknown user in the SFTPGo log", "user", op.Username)
	}
	if err := after(ctx, tx, capture.Result{}); err != nil {
		_ = tx.Rollback(context.WithoutCancel(ctx))
		return err
	}
	return tx.Commit(ctx)
}

// gap reports that the witness may have lost lines (rotation without the old
// file, truncation, replacement).
func (w *LogWitness) gap(ctx context.Context, msg string) {
	w.log().Error("witness: " + msg)
	ev := writer.SystemEvent("security.sftpgo.drift_detected", "reconciler")
	ev.Metadata = map[string]any{"detail": "witness_log_gap: " + msg}
	if err := writer.Record(ctx, w.DB, ev); err != nil {
		w.log().Error("witness: gap event not recorded", "err", err)
	}
}

// alert raises security.sftpgo.drift_detected when the pending backfill count
// reaches the threshold, and resets the counter in the same transaction.
func (w *LogWitness) alert(ctx context.Context, st *state) error {
	if st.pending < w.threshold() {
		return nil
	}
	tx, err := w.DB.Begin(ctx)
	if err != nil {
		return err
	}
	ev := writer.SystemEvent("security.sftpgo.drift_detected", "reconciler")
	ev.Metadata = map[string]any{"backfilled_events": st.pending, "detail": "audit events backfilled from the SFTPGo log"}
	if err := writer.Write(ctx, tx, ev); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE app.witness_state SET backfilled_pending = 0, updated_at = now() WHERE name = $1`, stateName); err != nil {
		_ = tx.Rollback(context.WithoutCancel(ctx))
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	st.pending = 0
	return nil
}

func ipOf(s string) netip.Addr {
	a, _ := netip.ParseAddr(s)
	return a
}
