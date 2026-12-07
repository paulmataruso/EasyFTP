// SPDX-License-Identifier: AGPL-3.0-only

package e2e

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/audit/archive"
	"github.com/paulmataruso/easyftp/internal/audit/auditdb"
	"github.com/paulmataruso/easyftp/internal/audit/killswitch"
	"github.com/paulmataruso/easyftp/internal/audit/sealer"
	"github.com/paulmataruso/easyftp/internal/audit/verifier"
	"github.com/paulmataruso/easyftp/internal/audit/writer"
	"github.com/paulmataruso/easyftp/internal/migrations"
	"github.com/paulmataruso/easyftp/internal/sftpgo/client"
)

func TestConcurrentWritersGapFreeChain(t *testing.T) {
	e := newEnv(t)
	s := e.sealer()
	ctx, cancel := context.WithCancel(e.ctx)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); s.Run(ctx) }() // sealing runs concurrently with the writers
	const writers, each = 50, 200
	start := time.Now()
	var failed atomic.Int64
	var ww sync.WaitGroup
	for w := 0; w < writers; w++ {
		ww.Add(1)
		go func() {
			defer ww.Done()
			for i := 0; i < each; i++ {
				x := ev()
				x.Metadata["count"] = i
				if err := writer.Record(e.ctx, e.app, x); err != nil {
					failed.Add(1)
				}
			}
		}()
	}
	ww.Wait()
	writeDur := time.Since(start)
	if failed.Load() != 0 {
		t.Fatalf("%d writes failed", failed.Load())
	}
	within(t, 60*time.Second, func() bool {
		l, err := s.Lag(e.ctx)
		return err == nil && l.Backlog == 0
	}, "sealer did not drain the backlog")
	cancel()
	wg.Wait()
	total := int64(writers * each)
	t.Logf("wrote %d events with %d writers in %s (%.0f events/s)", total, writers, writeDur.Round(time.Millisecond), float64(total)/writeDur.Seconds())
	if n := e.scalar(e.work, `SELECT count(*) FROM audit.events WHERE chain_seq IS NOT NULL`); n != total {
		t.Fatalf("sealed %d of %d", n, total)
	}
	if n := e.scalar(e.work, `SELECT max(chain_seq) - min(chain_seq) + 1 - count(*) FROM audit.events`); n != 0 {
		t.Fatalf("gaps: %d", n)
	}
	if _, err := s.Checkpoint(e.ctx, true); err != nil {
		t.Fatal(err)
	}
	res, err := e.verifier("").Run(e.ctx, verifier.Options{})
	if err != nil || !res.Report.OK || res.Report.EventsChecked != total || res.Report.CheckpointsVerified < 1 {
		t.Fatalf("%+v %v", res.Report, err)
	}
}

// Raw sealing throughput: events pre-loaded, then sealed in batches of 1000.
func TestSealThroughput(t *testing.T) {
	e := newEnv(t)
	e.superExec(`INSERT INTO audit.events (id, occurred_at, content_hash, event_type, category, outcome, actor_type, source, metadata)
		SELECT gen_random_uuid(), now(), sha256(i::text::bytea), 'system.startup', 'system', 'success', 'system', 'worker', '{"transport":"http"}'
		FROM generate_series(1, 20000) i`)
	s := e.sealer()
	start := time.Now()
	n, err := s.SealPending(e.ctx)
	if err != nil || n != 20000 {
		t.Fatalf("%d %v", n, err)
	}
	d := time.Since(start)
	t.Logf("sealed %d events in %s (%.0f events/s)", n, d.Round(time.Millisecond), float64(n)/d.Seconds())
}

func TestWriterFailsClosed(t *testing.T) {
	e := newEnv(t)
	insertSetting := func(tx pgx.Tx) {
		if _, err := tx.Exec(e.ctx, `INSERT INTO app.settings (section, value, version, updated_at) VALUES ('probe', '{}', 1, now())`); err != nil {
			t.Fatal(err)
		}
	}
	// invalid event: typed error, caller's transaction is aborted, mutation not committed
	tx, _ := e.app.Begin(e.ctx)
	insertSetting(tx)
	bad := ev()
	bad.EventType = "not.in.catalogue"
	err := writer.Write(e.ctx, tx, bad)
	if !errors.Is(err, writer.ErrInvalidEvent) {
		t.Fatalf("want ErrInvalidEvent, got %v", err)
	}
	if err := tx.Commit(e.ctx); err == nil {
		t.Fatal("commit succeeded after a failed audit write")
	}
	if n := e.scalar(e.work, `SELECT count(*) FROM app.settings WHERE section='probe'`); n != 0 {
		t.Fatal("mutation committed without its audit event")
	}
	// store failure (the app role lacks the grant for a forbidden column is covered elsewhere; here the DB rejects the row)
	tx, _ = e.app.Begin(e.ctx)
	insertSetting(tx)
	ev2 := ev()
	ev2.ObjectName = "x\x00y" // NUL passes nothing: invalid event
	if err := writer.Write(e.ctx, tx, ev2); !errors.Is(err, writer.ErrInvalidEvent) {
		t.Fatalf("got %v", err)
	}
	if err := writer.Write(e.ctx, nil, ev()); !errors.Is(err, writer.ErrNoTx) {
		t.Fatalf("got %v", err)
	}
	// unavailable store: closed pool
	closed, _ := newClosedTx(e)
	if err := writer.Write(e.ctx, closed, ev()); !errors.Is(err, writer.ErrStore) {
		t.Fatalf("want ErrStore, got %v", err)
	}
	// success path commits both together
	tx, _ = e.app.Begin(e.ctx)
	insertSetting(tx)
	good := writer.NewEvent(writer.WithRequest(e.ctx, writer.Request{ActorType: audit.ActorSystem, Source: "api", RequestID: "r1"}), "system.startup")
	good.Metadata = map[string]any{"transport": "http"}
	if err := writer.Write(e.ctx, tx, good); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(e.ctx); err != nil {
		t.Fatal(err)
	}
	if good.RecordedAt.IsZero() {
		t.Fatal("RecordedAt not set")
	}
	var src, rid string
	if err := e.work.QueryRow(e.ctx, `SELECT source, request_id FROM audit.events WHERE id = $1`, good.ID).Scan(&src, &rid); err != nil || src != "api" || rid != "r1" {
		t.Fatalf("%q %q %v", src, rid, err)
	}
}

func newClosedTx(e *env) (pgx.Tx, error) {
	tx, err := e.app.Begin(e.ctx)
	if err != nil {
		return nil, err
	}
	_ = tx.Rollback(e.ctx) // a closed transaction: every statement fails
	return tx, nil
}

// insertOld inserts a prepared event with an explicit recorded_at (superuser: ordinary roles cannot).
func (e *env) insertOld(at time.Time, name string) {
	e.t.Helper()
	x := ev()
	x.ObjectName = name
	x.OccurredAt = at
	if err := x.Prepare(); err != nil {
		e.t.Fatal(err)
	}
	e.superExec(`INSERT INTO audit.events (id, recorded_at, occurred_at, content_hash, event_type, category, outcome, severity, actor_type, source, object_name, metadata, schema_version)
		VALUES ($1, $2, $3, $4, 'system.startup', 'system', 'success', 'info', 'system', 'worker', $5, '{"transport":"http"}', 1)`,
		x.ID, at, at, x.ContentHash, name)
}

func TestArchiveExportVerifyDropAndPurge(t *testing.T) {
	e := newEnv(t)
	dir := t.TempDir()
	af := filepath.Join(dir, "anchors.jsonl")
	for _, m := range []string{"2018_01", "2018_02", "2024_05"} {
		e.ownerExec(fmt.Sprintf(`CREATE TABLE audit.events_%s PARTITION OF audit.events FOR VALUES FROM ('%s-01') TO ('%s')`,
			m, m[:4]+"-"+m[5:], map[string]string{"2018_01": "2018-02-01", "2018_02": "2018-03-01", "2024_05": "2024-06-01"}[m]))
	}
	e.insertOld(time.Date(2018, 1, 10, 0, 0, 0, 123456000, time.UTC), "a")
	e.insertOld(time.Date(2018, 1, 11, 0, 0, 0, 0, time.UTC), "b")
	e.insertOld(time.Date(2018, 2, 3, 0, 0, 0, 0, time.UTC), "c")
	e.insertOld(time.Date(2024, 5, 3, 0, 0, 0, 0, time.UTC), "d")
	e.write(5)
	s := e.sealer(&anchor2{af})
	// Ordering: month first, so old partitions are contiguous chain segments.
	if n, err := s.SealPending(e.ctx); err != nil || n != 9 {
		t.Fatalf("%d %v", n, err)
	}
	if _, err := s.Checkpoint(e.ctx, true); err != nil {
		t.Fatal(err)
	}
	// seq 3 and 4 lie across the 2018_01/2018_02 boundary: checkpoint inside the archive range
	e.superExec(`SELECT 1`)
	a := &archive.Archiver{DB: e.work, Pub: e.pub, Dir: filepath.Join(dir, "archive"), OnlineMonths: 24, RetentionYears: 7}
	if n, err := a.EnsurePartitions(e.ctx, 12); err != nil || n != 9 {
		t.Fatalf("ensure partitions: %d %v", n, err)
	}
	if n, _ := a.EnsurePartitions(e.ctx, 12); n != 0 {
		t.Fatalf("not idempotent: %d", n)
	}
	// Dropping something that was never archived is refused by the database.
	if _, err := e.work.Exec(e.ctx, `SELECT audit.drop_archived_partition('events_2018_01')`); err == nil {
		t.Fatal("dropped an unarchived partition")
	}
	done, err := a.ArchiveDue(e.ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(done) != 3 || done[0].Partition != "events_2018_01" || done[0].Events != 2 || done[2].Events != 1 {
		t.Fatalf("archived %+v", done)
	}
	for _, d := range done {
		f, err := os.Open(d.Path)
		if err != nil {
			t.Fatal(err)
		}
		rep, hdr, err := audit.VerifyBundle(f, e.pub, audit.BundleVerifyOptions{})
		f.Close()
		if err != nil || !rep.OK || hdr == nil || rep.EventsChecked != d.Events {
			t.Fatalf("bundle %s: %+v %v", d.Partition, rep, err)
		}
	}
	if n := e.scalar(e.work, `SELECT count(*) FROM pg_inherits i JOIN pg_class c ON c.oid=i.inhrelid WHERE c.relname IN ('events_2018_01','events_2018_02','events_2024_05')`); n != 0 {
		t.Fatalf("%d partitions still attached", n)
	}
	if n := e.scalar(e.work, `SELECT count(*) FROM audit.archives WHERE dropped_at IS NOT NULL AND verified_at IS NOT NULL`); n != 3 {
		t.Fatalf("archive rows: %d", n)
	}
	// The live chain verifies from the end of the archived prefix.
	res, err := e.verifier(af).Run(e.ctx, verifier.Options{Archives: true, DeepArchives: true})
	if err != nil || !res.Report.OK || res.From != 4 || res.Report.EventsChecked != 5 {
		t.Fatalf("%+v from=%d %v", res.Report, res.From, err)
	}
	// Re-archiving finds nothing; nothing newer than the online window is touched.
	if more, err := a.ArchiveDue(e.ctx, time.Now()); err != nil || len(more) != 0 {
		t.Fatalf("%v %v", more, err)
	}
	// A corrupted archive file is detected.
	if err := os.WriteFile(done[1].Path, []byte("tampered\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err = e.verifier(af).Run(e.ctx, verifier.Options{Archives: true})
	if err != nil || res.Report.OK {
		t.Fatalf("tampered archive not detected: %+v %v", res.Report, err)
	}
	// Retention: only the 2018 archives are past 7 years; 2024 stays.
	purged, err := a.PurgeExpired(e.ctx)
	if err != nil || len(purged) != 2 {
		t.Fatalf("purged %v %v", purged, err)
	}
	if _, err := os.Stat(done[0].Path); !os.IsNotExist(err) {
		t.Fatal("expired archive file not removed")
	}
	if _, err := os.Stat(done[2].Path); err != nil {
		t.Fatal("archive within retention removed")
	}
	// The database enforces the retention it is told, and never less than 365 days.
	if _, err := e.work.Exec(e.ctx, `SELECT audit.mark_archive_purged('events_2024_05', interval '7 years')`); err == nil {
		t.Fatal("purged an archive within retention")
	}
	res, err = e.verifier(af).Run(e.ctx, verifier.Options{Archives: true})
	if err != nil || !res.Report.OK {
		t.Fatalf("after purge: %+v %v", res.Report, err)
	}
}

type anchor2 struct{ path string }

func (a *anchor2) Kind() string { return "file" }
func (a *anchor2) Publish(_ context.Context, c audit.Checkpoint) (string, error) {
	f, err := os.OpenFile(a.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, _ := c.MarshalJSON()
	_, err = fmt.Fprintf(f, `{"type":"x","checkpoint":%s}`+"\n", b)
	return "ok", err
}

func TestArchiveRefusesInterleavedPartition(t *testing.T) {
	e := newEnv(t)
	e.ownerExec(`CREATE TABLE audit.events_2018_01 PARTITION OF audit.events FOR VALUES FROM ('2018-01-01') TO ('2018-02-01')`)
	e.insertOld(time.Date(2018, 1, 10, 0, 0, 0, 0, time.UTC), "a")
	e.write(2)
	if _, err := e.sealer().SealPending(e.ctx); err != nil {
		t.Fatal(err)
	}
	// Force an interleave: pretend seq 2 (current month) sits inside the old partition's range.
	e.superExec(`UPDATE audit.events SET chain_seq = 3 WHERE chain_seq = 2`)
	e.superExec(`INSERT INTO audit.events (id, recorded_at, occurred_at, content_hash, event_type, category, outcome, actor_type, source, chain_seq, prev_hash, chain_hash, sealed_at)
		VALUES (gen_random_uuid(), '2018-01-20', now(), sha256('z'), 'system.startup','system','success','system','worker', 4, sha256('a'), sha256('b'), now())`)
	a := &archive.Archiver{DB: e.work, Pub: e.pub, Dir: t.TempDir(), OnlineMonths: 24}
	if _, err := a.ArchivePartition(e.ctx, "events_2018_01"); err == nil {
		t.Fatal("archived a non-contiguous partition")
	}
	if n := e.scalar(e.work, `SELECT count(*) FROM pg_inherits i JOIN pg_class c ON c.oid=i.inhrelid WHERE c.relname='events_2018_01'`); n != 1 {
		t.Fatal("partition was dropped")
	}
}

func TestKillSwitchTripConditions(t *testing.T) {
	e := newEnv(t)
	var probeErr atomic.Pointer[error]
	probe := func(context.Context) error {
		if v := probeErr.Load(); v != nil {
			return *v
		}
		return nil
	}
	now := time.Now()
	var clock atomic.Value
	clock.Store(now)
	m := killswitch.New(e.app, probe, killswitch.Config{LagTrip: 2 * time.Second, LagDegraded: time.Second, Interval: time.Second,
		Now: func() time.Time { return clock.Load().(time.Time) }}, nil)
	if st := m.State(); st.Level != killswitch.Tripped || st.Allow() {
		t.Fatal("must fail closed before the first evaluation")
	}
	var changes []killswitch.Level
	m.OnChange(func(_, cur killswitch.State) { changes = append(changes, cur.Level) })
	eval := func() killswitch.State {
		clock.Store(clock.Load().(time.Time).Add(time.Millisecond))
		return m.Evaluate(e.ctx)
	}
	if st := eval(); st.Level != killswitch.Healthy || !st.Allow() || st.Reason != "" {
		t.Fatalf("empty log should be healthy: %+v", st)
	}
	if err := killswitch.Ready(m); err != nil {
		t.Fatal(err)
	}

	// 1. sealer lag
	e.write(1)
	time.Sleep(1200 * time.Millisecond)
	if st := eval(); st.Level != killswitch.Degraded || !st.Allow() {
		t.Fatalf("want degraded: %+v", st)
	}
	time.Sleep(1200 * time.Millisecond)
	st := eval()
	if st.Level != killswitch.Tripped || st.Lag < 2*time.Second || st.Backlog != 1 {
		t.Fatalf("want tripped on lag: %+v", st)
	}
	if killswitch.Ready(m) == nil {
		t.Fatal("Ready must fail when tripped")
	}
	if _, err := e.sealer().SealPending(e.ctx); err != nil {
		t.Fatal(err)
	}
	if st := eval(); st.Level != killswitch.Healthy {
		t.Fatalf("should recover once sealed: %+v", st)
	}

	// 2. database unwritable
	pe := errors.New("read-only")
	probeErr.Store(&pe)
	if st := eval(); st.Level != killswitch.Tripped {
		t.Fatalf("want tripped on unwritable DB: %+v", st)
	}
	probeErr.Store(nil)
	if st := eval(); st.Level != killswitch.Healthy {
		t.Fatalf("recovery: %+v", st)
	}

	// 3. verification failure (persisted, so it survives restarts) until a later run passes
	e.superExec(`INSERT INTO audit.verification_runs (id, started_at, finished_at, result, first_bad_seq) VALUES (gen_random_uuid(), now(), now(), 'mismatch', 4)`)
	if st := eval(); st.Level != killswitch.Tripped {
		t.Fatalf("want tripped on verification failure: %+v", st)
	}
	time.Sleep(20 * time.Millisecond)
	e.superExec(`INSERT INTO audit.verification_runs (id, started_at, finished_at, result) VALUES (gen_random_uuid(), now(), now(), 'ok')`)
	if st := eval(); st.Level != killswitch.Healthy {
		t.Fatalf("%+v", st)
	}

	// 4. stale monitor counts as tripped
	clock.Store(clock.Load().(time.Time).Add(time.Minute))
	if st := m.State(); st.Level != killswitch.Tripped {
		t.Fatalf("stale state must be tripped: %+v", st)
	}

	// 5. unreachable database
	dead := killswitch.New(e.owner, nil, killswitch.Config{Interval: time.Second}, nil)
	e.owner.Close()
	if st := dead.Evaluate(e.ctx); st.Level != killswitch.Tripped {
		t.Fatalf("unreachable DB: %+v", st)
	}
	if len(changes) < 5 {
		t.Fatalf("callbacks: %v", changes)
	}
}

type fakeSFTPGo struct {
	conns  []client.Connection
	closed []string
}

func (f *fakeSFTPGo) ListConnections(context.Context) ([]client.Connection, error) {
	return f.conns, nil
}
func (f *fakeSFTPGo) CloseConnection(_ context.Context, id string) error {
	f.closed = append(f.closed, id)
	if id == "gone" {
		return client.ErrNotFound
	}
	return nil
}

func TestCloseAllSessions(t *testing.T) {
	f := &fakeSFTPGo{conns: []client.Connection{{ConnectionID: "a", Username: "u1"}, {ConnectionID: "gone"}, {ConnectionID: "b", Username: "u2"}}}
	n, err := killswitch.CloseAllSessions(context.Background(), f)
	if err != nil || n != 2 || len(f.closed) != 3 {
		t.Fatalf("%d %v %v", n, err, f.closed)
	}
}

func TestMigrationsUpDownAllUp(t *testing.T) {
	_, urlFor, super := newScratchDB(t)
	ctx := context.Background()
	r, err := migrations.New(openSQL(t, urlFor("easyftp_owner")))
	if err != nil {
		t.Fatal(err)
	}
	latest, _ := migrations.Latest()
	for i := 0; i < 2; i++ {
		if n, err := r.Up(ctx); err != nil || n == 0 {
			t.Fatalf("up #%d: %d %v", i, n, err)
		}
		if v, _ := r.Version(ctx); v != latest {
			t.Fatalf("version %d != %d", v, latest)
		}
		var id string
		if err := super.QueryRow(ctx, `SELECT installation_id FROM audit.chain_head`).Scan(&id); err != nil || id == "" {
			t.Fatalf("chain head: %q %v", id, err)
		}
		if n, err := r.Down(ctx, true); err != nil || n == 0 {
			t.Fatalf("down --all #%d: %d %v", i, n, err)
		}
		if v, _ := r.Version(ctx); v != 0 {
			t.Fatalf("version after down: %d", v)
		}
	}
	// The installation id is part of the genesis hash: a populated chain refuses to roll back.
	if _, err := r.Up(ctx); err != nil {
		t.Fatal(err)
	}
	app, err := pgxpoolFor(ctx, urlFor("easyftp_app"))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	work, _ := pgxpoolFor(ctx, urlFor("easyftp_worker"))
	defer work.Close()
	if err := writer.Record(ctx, app, ev()); err != nil {
		t.Fatal(err)
	}
	s, _ := sealer.New(work, newKey(t), nil, sealer.Config{}, nil)
	deadline := time.Now().Add(10 * time.Second)
	for {
		if n, err := s.SealPending(ctx); err != nil {
			t.Fatal(err)
		} else if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("not sealed")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := r.Down(ctx, true); err == nil {
		t.Fatal("down --all succeeded with a sealed chain (installation id would be lost)")
	}
	// Every migration above 00016 (the sealer, which owns the installation id)
	// rolls back; 00016 itself refuses.
	const sealerMigration = 16
	if v, _ := r.Version(ctx); v != sealerMigration {
		t.Fatalf("expected migrations above %d rolled back and %d refused: version %d", sealerMigration, sealerMigration, v)
	}
	_ = auditdb.GetHead
}

// The fast guard trigger lists the immutable columns explicitly; a column
// added to audit.events later must be added there too.
func TestGuardCoversEveryContentColumn(t *testing.T) {
	e := newEnv(t)
	var src string
	if err := e.super.QueryRow(e.ctx, `SELECT pg_get_functiondef('audit.guard_events_update'::regproc)`).Scan(&src); err != nil {
		t.Fatal(err)
	}
	rows, err := e.super.Query(e.ctx, `SELECT column_name FROM information_schema.columns WHERE table_schema='audit' AND table_name='events'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	chain := map[string]bool{"chain_seq": true, "prev_hash": true, "chain_hash": true, "sealed_at": true}
	for rows.Next() {
		var c string
		_ = rows.Scan(&c)
		if !chain[c] && !strings.Contains(src, "NEW."+c+",") && !strings.Contains(src, "NEW."+c+")") {
			t.Errorf("guard_events_update does not compare column %q", c)
		}
	}
}

func (e *env) ownerExec(sql string) {
	e.t.Helper()
	if _, err := e.owner.Exec(e.ctx, sql); err != nil {
		e.t.Fatal(err)
	}
}
