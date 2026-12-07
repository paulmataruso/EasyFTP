// SPDX-License-Identifier: AGPL-3.0-only

package capture_test

import (
	"context"
	"github.com/jackc/pgx/v5/pgxpool"
	"testing"
	"time"

	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/sftpgo/capture"
	"github.com/paulmataruso/easyftp/internal/sftpgo/capture/capturetest"
	"github.com/paulmataruso/easyftp/internal/sftpgo/userdef"
)

func setup(t *testing.T) (*capture.Recorder, capturetest.World, func(action, session string, ns int64, extra ...string) capture.Op, func(op capture.Op, pos string) capture.Op) {
	pool := capturetest.Pool(t)
	w := capturetest.Seed(t, pool)
	rec := &capture.Recorder{DB: pool, Resolver: capture.PGResolver{DB: pool}}
	mk := func(action, session string, ns int64, extra ...string) capture.Op {
		name := "a.txt"
		if len(extra) > 0 {
			name = extra[0]
		}
		return capture.Op{Action: action, Username: w.Username, FSPath: userdef.MappedPath(w.StorageKey) + "/" + name,
			VPath: "/Acme/Alpha/" + name, Protocol: "SFTP", IP: "10.9.8.7", SessionID: session, Status: 1, Size: 12,
			TS: time.Unix(0, ns).UTC(), HookNS: ns}
	}
	// asLog turns a hook op into the log line of the same operation: 7 ms later, no hook ns.
	asLog := func(op capture.Op, pos string) capture.Op {
		op.HookNS, op.LogPos, op.TS = 0, pos, op.TS.Add(7*time.Millisecond)
		return op
	}
	return rec, w, mk, asLog
}

func TestHookRetryWritesOneEvent(t *testing.T) {
	rec, _, mk, _ := setup(t)
	ctx := context.Background()
	sess := "SFTP_" + ids.New()
	op := mk("rename", sess, time.Now().UnixNano())
	op.FSTarget = op.FSPath + ".moved"
	for i := 0; i < 3; i++ { // SFTPGo retries a hook that answered 5xx
		if _, err := rec.Record(ctx, op, false, nil); err != nil {
			t.Fatal(err)
		}
	}
	if n := capturetest.CountBySession(t, pool(rec), sess); n != 1 {
		t.Fatalf("%d events for 3 deliveries of one hook, want 1", n)
	}
}

func TestHookThenWitnessIsOneEvent(t *testing.T) {
	rec, _, mk, asLog := setup(t)
	ctx := context.Background()
	sess := "SFTP_" + ids.New()
	op := mk("delete", sess, time.Now().UnixNano())
	if res, err := rec.Record(ctx, op, false, nil); err != nil || !res.Written {
		t.Fatalf("%+v %v", res, err)
	}
	res, err := rec.Record(ctx, asLog(op, "1:100"), true, nil)
	if err != nil || res.Written || !res.Dup {
		t.Fatalf("witness must pair with the hook, not backfill: %+v %v", res, err)
	}
	// The same log line read twice (restart) is also a no-op.
	if res, err := rec.Record(ctx, asLog(op, "1:100"), true, nil); err != nil || res.Written {
		t.Fatalf("%+v %v", res, err)
	}
	if n := capturetest.CountBySession(t, pool(rec), sess); n != 1 {
		t.Fatalf("%d events, want 1", n)
	}
}

func TestWitnessThenHookIsOneEvent(t *testing.T) {
	rec, _, mk, asLog := setup(t)
	ctx := context.Background()
	sess := "SFTP_" + ids.New()
	op := mk("mkdir", sess, time.Now().UnixNano(), "newdir")
	res, err := rec.Record(ctx, asLog(op, "2:10"), true, nil)
	if err != nil || !res.Written {
		t.Fatalf("witness backfill: %+v %v", res, err)
	}
	// The hook finally lands (retry after the witness backfilled): no second event.
	if res, err := rec.Record(ctx, op, false, nil); err != nil || res.Written || !res.Dup {
		t.Fatalf("late hook double-logged: %+v %v", res, err)
	}
	if n := capturetest.CountBySession(t, pool(rec), sess); n != 1 {
		t.Fatalf("%d events, want 1", n)
	}
}

func TestTwoGenuineIdenticalOperationsAreTwoEvents(t *testing.T) {
	rec, _, mk, asLog := setup(t)
	ctx := context.Background()
	sess := "SFTP_" + ids.New()
	base := time.Now().UnixNano()
	a, b := mk("rmdir", sess, base, "d"), mk("rmdir", sess, base+int64(2*time.Second), "d")
	for _, op := range []capture.Op{a, b} {
		if res, err := rec.Record(ctx, op, false, nil); err != nil || !res.Written {
			t.Fatalf("%+v %v", res, err)
		}
	}
	// Two log lines pair with the two hooks one to one; a third line is a backfill.
	for i, op := range []capture.Op{a, b} {
		if res, _ := rec.Record(ctx, asLog(op, "3:"+string(rune('0'+i))), true, nil); res.Written {
			t.Fatalf("line %d should pair", i)
		}
	}
	c := mk("rmdir", sess, base+int64(time.Second), "d")
	if res, err := rec.Record(ctx, asLog(c, "3:9"), true, nil); err != nil || !res.Written {
		t.Fatalf("an unmatched third log line must be backfilled: %+v %v", res, err)
	}
	if n := capturetest.CountBySession(t, pool(rec), sess); n != 3 {
		t.Fatalf("%d events, want 3", n)
	}
}

func TestTransferLifecycleSharesOneTransferID(t *testing.T) {
	rec, _, mk, _ := setup(t)
	ctx := context.Background()
	sess := "SFTP_" + ids.New()
	now := time.Now().UnixNano()
	pre, post := mk("pre-upload", sess, now), mk("upload", sess, now+int64(50*time.Millisecond))
	if _, err := rec.Record(ctx, pre, false, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := rec.Record(ctx, post, false, nil); err != nil {
		t.Fatal(err)
	}
	var n int
	err := pool(rec).QueryRow(ctx, `SELECT count(DISTINCT transfer_id) FROM audit.events WHERE session_ref = $1 AND transfer_id IS NOT NULL`, sess).Scan(&n)
	if err != nil || n != 1 {
		t.Fatalf("distinct transfer ids = %d (%v), want 1", n, err)
	}
	var state string
	if err := pool(rec).QueryRow(ctx, `SELECT state FROM app.transfers WHERE external_ref = $1`, sess).Scan(&state); err != nil || state != "completed" {
		t.Fatalf("transfer state %q (%v)", state, err)
	}
	if capturetest.CountEvents(t, pool(rec), "file.upload.started", sess) != 1 || capturetest.CountEvents(t, pool(rec), "file.upload.completed", sess) != 1 {
		t.Fatal("want one started and one completed event")
	}
}

type poolT = *pgxpool.Pool

func pool(rec *capture.Recorder) *pgxpool.Pool { return rec.DB.(*pgxpool.Pool) }
