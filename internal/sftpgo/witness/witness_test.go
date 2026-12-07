// SPDX-License-Identifier: AGPL-3.0-only

package witness_test

import (
	"context"
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/audit/writer"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/sftpgo/capture"
	"github.com/paulmataruso/easyftp/internal/sftpgo/capture/capturetest"
	"github.com/paulmataruso/easyftp/internal/sftpgo/client"
	"github.com/paulmataruso/easyftp/internal/sftpgo/userdef"
	"github.com/paulmataruso/easyftp/internal/sftpgo/witness"
)

type env struct {
	t    *testing.T
	pool *pgxpool.Pool
	w    capturetest.World
	dir  string
	path string
	rec  *capture.Recorder
	now  time.Time
}

func newEnv(t *testing.T) *env {
	pool := capturetest.Pool(t)
	e := &env{t: t, pool: pool, w: capturetest.Seed(t, pool), dir: t.TempDir(), now: time.Now().UTC()}
	e.path = filepath.Join(e.dir, "sftpgo.log")
	e.rec = &capture.Recorder{DB: pool, Resolver: capture.PGResolver{DB: pool}}
	return e
}

func (e *env) witness() *witness.LogWitness {
	return &witness.LogWitness{DB: e.pool, Rec: e.rec, Path: e.path, Grace: 30 * time.Second, Threshold: 2, Now: func() time.Time { return e.now }}
}

// line renders a real-shaped SFTPGo log line, ago in the past.
func (e *env) line(sender, session, name string, ago time.Duration) string {
	m := map[string]any{"level": "info", "time": e.now.Add(-ago).Format("2006-01-02T15:04:05.000"), "sender": sender,
		"remote_addr": "10.9.8.7:5555", "username": e.w.Username, "file_path": userdef.MappedPath(e.w.StorageKey) + "/" + name,
		"virtual_path": "/Acme/Alpha/" + name, "connection_id": session, "protocol": "SFTP", "elapsed_ms": 3, "size_bytes": 5}
	b, _ := json.Marshal(m)
	return string(b) + "\n"
}

func (e *env) appendTo(path, s string) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		e.t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(s); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) run(w *witness.LogWitness) {
	e.t.Helper()
	if err := w.Run(context.Background()); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) count(typ, session string) int {
	return capturetest.CountEvents(e.t, e.pool, typ, session)
}

func TestBackfillsMissingOperationsAndMarksThem(t *testing.T) {
	e := newEnv(t)
	sess := "SFTP_" + ids.New()
	e.appendTo(e.path, e.line("Upload", sess, "up.txt", time.Minute)+e.line("Mkdir", sess, "dir", time.Minute)+
		`{"level":"debug","time":"2026-12-06T20:05:10.973","sender":"connection_failed"}`+"\n")
	e.run(e.witness())
	if e.count("file.upload.completed", sess) != 1 || e.count("folder.created", sess) != 1 {
		t.Fatal("the missing events were not backfilled")
	}
	var src, note string
	var recovered bool
	err := e.pool.QueryRow(context.Background(), `SELECT source, metadata->>'note', (metadata->>'recovered')::bool FROM audit.events
		WHERE event_type = 'folder.created' AND session_ref = $1`, sess).Scan(&src, &note, &recovered)
	if err != nil || src != "reconciler" || note != "log_witness" || !recovered {
		t.Fatalf("backfill marking: %q %q %v (%v)", src, note, recovered, err)
	}
	// Reading everything again must not double-log.
	e.run(e.witness())
	e.run(e.witness())
	if e.count("file.upload.completed", sess) != 1 {
		t.Fatal("re-run duplicated an event")
	}
}

func TestDoesNotBackfillWhatTheHookRecorded(t *testing.T) {
	e := newEnv(t)
	sess := "SFTP_" + ids.New()
	ts := e.now.Add(-time.Minute)
	op := capture.Op{Action: "rmdir", Username: e.w.Username, FSPath: userdef.MappedPath(e.w.StorageKey) + "/dir", Protocol: "SFTP",
		IP: "10.9.8.7", SessionID: sess, Status: 1, TS: ts, HookNS: ts.UnixNano()}
	if _, err := e.rec.Record(context.Background(), op, false, nil); err != nil {
		t.Fatal(err)
	}
	e.appendTo(e.path, e.line("Rmdir", sess, "dir", time.Minute-5*time.Millisecond))
	e.run(e.witness())
	if n := e.count("folder.deleted", sess); n != 1 {
		t.Fatalf("%d events, want exactly 1 (hook only)", n)
	}
}

func TestGraceLeavesYoungLinesAndPartialLines(t *testing.T) {
	e := newEnv(t)
	sess := "SFTP_" + ids.New()
	young := e.line("Mkdir", sess, "young", 5*time.Second)
	e.appendTo(e.path, e.line("Mkdir", sess, "old", time.Minute)+young[:len(young)/2]) // partial last line
	w := e.witness()
	e.run(w)
	if e.count("folder.created", sess) != 1 {
		t.Fatal("the old line should have been processed")
	}
	e.appendTo(e.path, young[len(young)/2:])
	e.run(w) // complete but still younger than the grace period
	if e.count("folder.created", sess) != 1 {
		t.Fatal("a line younger than the grace period was acted on")
	}
	e.now = e.now.Add(time.Minute)
	e.run(w)
	if e.count("folder.created", sess) != 2 {
		t.Fatal("the young line was never processed")
	}
}

func TestOffsetSurvivesRestart(t *testing.T) {
	e := newEnv(t)
	sess := "SFTP_" + ids.New()
	e.appendTo(e.path, e.line("Mkdir", sess, "a", time.Minute))
	e.run(e.witness())
	var off int64
	if err := e.pool.QueryRow(context.Background(), `SELECT byte_offset FROM app.witness_state WHERE name = 'sftpgo_log'`).Scan(&off); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(e.path)
	if off != fi.Size() {
		t.Fatalf("offset %d, file size %d", off, fi.Size())
	}
	e.appendTo(e.path, e.line("Mkdir", sess, "b", time.Minute))
	e.run(e.witness()) // a brand new instance: only reads the new line
	if e.count("folder.created", sess) != 2 {
		t.Fatal("restart lost or repeated lines")
	}
}

func TestRotationFinishesOldFileThenReadsNew(t *testing.T) {
	e := newEnv(t)
	sess := "SFTP_" + ids.New()
	e.appendTo(e.path, e.line("Mkdir", sess, "before", 2*time.Minute))
	w := e.witness()
	e.run(w)
	// Lines written after the last run, then SFTPGo rotates the log.
	e.appendTo(e.path, e.line("Mkdir", sess, "tail-of-old-file", 90*time.Second))
	if err := os.Rename(e.path, filepath.Join(e.dir, "sftpgo-2026-12-06T20-00-00.000.log")); err != nil {
		t.Fatal(err)
	}
	e.appendTo(e.path, e.line("Mkdir", sess, "new-file", time.Minute))
	e.run(w)
	if n := e.count("folder.created", sess); n != 3 {
		t.Fatalf("%d events after rotation, want 3 (nothing lost, nothing repeated)", n)
	}
	e.run(w)
	if n := e.count("folder.created", sess); n != 3 {
		t.Fatalf("%d events after another run", n)
	}
}

func TestRotationWithoutOldFileIsReportedAsAGap(t *testing.T) {
	e := newEnv(t)
	sess := "SFTP_" + ids.New()
	e.appendTo(e.path, e.line("Mkdir", sess, "a", time.Minute))
	w := e.witness()
	e.run(w)
	before := e.driftEvents()
	if err := os.Remove(e.path); err != nil {
		t.Fatal(err)
	}
	e.appendTo(e.path, e.line("Mkdir", sess, "b", time.Minute))
	e.run(w)
	if e.count("folder.created", sess) != 2 {
		t.Fatal("the new file must still be read")
	}
	if e.driftEvents() <= before {
		t.Fatal("a log gap must raise a security event")
	}
}

func TestTruncationRestartsAndReports(t *testing.T) {
	e := newEnv(t)
	sess := "SFTP_" + ids.New()
	e.appendTo(e.path, e.line("Mkdir", sess, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", time.Minute)+e.line("Mkdir", sess, "b", time.Minute))
	w := e.witness()
	e.run(w)
	before := e.driftEvents()
	if err := os.WriteFile(e.path, []byte(e.line("Rmdir", sess, "c", 50*time.Second)), 0o644); err != nil {
		t.Fatal(err)
	}
	e.run(w)
	if e.count("folder.deleted", sess) != 1 || e.driftEvents() <= before {
		t.Logf("deleted=%d drift=%d before=%d", e.count("folder.deleted", sess), e.driftEvents(), before)
		t.Fatal("truncated log was not restarted and reported")
	}
}

func (e *env) driftEvents() int {
	var n int
	if err := e.pool.QueryRow(context.Background(), `SELECT count(*) FROM audit.events WHERE event_type = 'security.sftpgo.drift_detected'`).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func TestBackfillThresholdRaisesSecurityEvent(t *testing.T) {
	e := newEnv(t)
	sess := "SFTP_" + ids.New()
	before := e.driftEvents()
	e.appendTo(e.path, e.line("Mkdir", sess, "a", time.Minute))
	w := e.witness() // threshold 2
	e.run(w)
	if e.driftEvents() != before {
		t.Fatal("alert raised below the threshold")
	}
	e.appendTo(e.path, e.line("Mkdir", sess, "b", time.Minute))
	e.run(w)
	if e.driftEvents() != before+1 {
		t.Fatal("alert not raised at the threshold")
	}
	e.appendTo(e.path, e.line("Mkdir", sess, "c", time.Minute))
	e.run(w)
	if e.driftEvents() != before+1 {
		t.Fatal("the counter was not reset by the alert")
	}
}

func TestLoginBackfillOnlyWhenNoAuthEvent(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	login := func(conn string, ago time.Duration) string {
		b, _ := json.Marshal(map[string]any{"level": "info", "time": e.now.Add(-ago).Format("2006-01-02T15:04:05.000"), "sender": "login",
			"ip": "10.55.1.1", "username": e.w.Username, "method": "password", "protocol": "SSH", "connection_id": conn, "encrypted": true})
		return string(b) + "\n"
	}
	// An auth-hook event exists for the first login only.
	ev := writer.NewEvent(writer.WithRequest(ctx, writer.Request{ActorType: audit.ActorUser, ActorUserID: e.w.UserID, ActorUsername: e.w.Username,
		ActorKind: "client", ClientID: e.w.ClientID, Source: "sftp", IP: mustAddr("10.55.1.1")}), "auth.login.succeeded")
	ev.OccurredAt = e.now.Add(-time.Minute).Truncate(time.Microsecond)
	if err := writer.Record(ctx, e.pool, ev); err != nil {
		t.Fatal(err)
	}
	c1, c2 := "c1"+ids.New(), "c2"+ids.New()
	e.appendTo(e.path, login(c1, time.Minute)+login(c2, 20*time.Second+0))
	e.now = e.now.Add(time.Minute)
	e.run(e.witness())
	if e.count("auth.login.succeeded", c1) != 0 {
		t.Fatal("a login with an auth event was backfilled")
	}
	if e.count("auth.login.succeeded", c2) != 1 {
		t.Fatal("a cache-validated login (no auth event) was not backfilled")
	}
}

type fakeSessions struct {
	conns []client.Connection
	user  *userdef.User
}

func (f fakeSessions) ListConnections(context.Context) ([]client.Connection, error) {
	return f.conns, nil
}
func (f fakeSessions) GetUser(context.Context, string) (*userdef.User, error) { return f.user, nil }

func TestTransferReconciler(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	gone, live := "SFTP_gone"+ids.New(), "SFTP_live"+ids.New()
	old := e.now.Add(-time.Hour)
	for _, r := range []struct{ sess, dir, path string }{{gone, "upload", "/gone-up.bin"}, {gone, "download", "/gone-down.bin"}} {
		if _, err := e.pool.Exec(ctx, `INSERT INTO app.transfers (id, direction, source, user_id, project_id, path, state, started_at, external_ref)
			VALUES ($1,$2,'sftp',$3,$4,$5,'started',$6,$7)`, ids.New(), r.dir, e.w.UserID, e.w.ProjectID, r.path, old, r.sess); err != nil {
			t.Fatal(err)
		}
	}
	// A running transfer with a started row is left alone; one without a row gets a started event.
	if _, err := e.pool.Exec(ctx, `INSERT INTO app.transfers (id, direction, source, user_id, project_id, path, state, started_at, external_ref)
		VALUES ($1,'upload','sftp',$2,$3,'/has-row.bin','started',$4,$5)`, ids.New(), e.w.UserID, e.w.ProjectID, old, live); err != nil {
		t.Fatal(err)
	}
	vf := userdef.VirtualFolder{Name: "prj", MappedPath: userdef.MappedPath(e.w.StorageKey), VirtualPath: "/Acme/Alpha"}
	sess := fakeSessions{user: &userdef.User{VirtualFolders: []userdef.VirtualFolder{vf}}, conns: []client.Connection{{
		Username: e.w.Username, ConnectionID: live, RemoteAddress: "10.9.8.7:4444", Protocol: "SFTP",
		ActiveTransfers: []client.ActiveTransfer{
			{OperationType: "upload", StartTime: old.UnixMilli(), VirtualPath: "/Acme/Alpha/has-row.bin"},
			{OperationType: "download", StartTime: old.UnixMilli(), VirtualPath: "/Acme/Alpha/no-row.bin"},
		}}}}
	r := &witness.TransferReconciler{DB: e.pool, Rec: e.rec, SFTPGo: sess, Now: func() time.Time { return e.now }}
	if err := r.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if e.count("file.upload.abandoned", gone) != 1 || e.count("file.download.interrupted", gone) != 1 {
		t.Fatal("orphaned transfers were not driven to a terminal state")
	}
	if e.count("file.download.started", live) != 1 {
		t.Fatal("the start of an unrecorded in-flight transfer was not backfilled")
	}
	if e.count("file.upload.started", live) != 0 {
		t.Fatal("a transfer that already had a row must not get a second start")
	}
	var open int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM app.transfers WHERE external_ref = $1 AND state IN ('started','in_progress')`, gone).Scan(&open); err != nil || open != 0 {
		t.Fatalf("%d rows still open (%v)", open, err)
	}
	if err := r.Run(ctx); err != nil { // idempotent
		t.Fatal(err)
	}
	if e.count("file.upload.abandoned", gone) != 1 || e.count("file.download.started", live) != 1 {
		t.Fatal("a second pass duplicated events")
	}
}

func mustAddr(s string) netip.Addr { a, _ := netip.ParseAddr(s); return a }
