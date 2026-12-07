// SPDX-License-Identifier: AGPL-3.0-only

package e2e

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/audit/anchor"
	"github.com/paulmataruso/easyftp/internal/audit/auditdb"
	"github.com/paulmataruso/easyftp/internal/audit/sealer"
	"github.com/paulmataruso/easyftp/internal/audit/verifier"
	"github.com/paulmataruso/easyftp/internal/audit/writer"
)

func (e *env) sealer(sinks ...anchor.Sink) *sealer.Sealer {
	s, err := sealer.New(e.work, e.key, sinks, sealer.Config{Batch: 500}, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	return s
}

func (e *env) verifier(anchorFile string) *verifier.Verifier {
	return &verifier.Verifier{DB: e.work, Pub: e.pub, AnchorFile: anchorFile}
}

func TestWriteSealCheckpointVerify(t *testing.T) {
	e := newEnv(t)
	af := filepath.Join(t.TempDir(), "anchors.jsonl")
	head, err := auditdb.GetHead(e.ctx, e.work)
	if err != nil {
		t.Fatal(err)
	}
	s := e.sealer(&anchor.File{Path: af, InstallationID: head.InstallationID})

	e.write(25)
	// A rolled-back event must never enter the chain.
	tx, _ := e.app.Begin(e.ctx)
	if err := writer.Write(e.ctx, tx, ev()); err != nil {
		t.Fatal(err)
	}
	_ = tx.Rollback(e.ctx)

	lag, err := s.Lag(e.ctx)
	if err != nil || lag.Backlog != 25 {
		t.Fatalf("lag %+v err %v", lag, err)
	}
	n, err := s.SealPending(e.ctx)
	if err != nil || n != 25 {
		t.Fatalf("sealed %d err %v", n, err)
	}
	if lag, _ = s.Lag(e.ctx); lag.Backlog != 0 || lag.Oldest != 0 {
		t.Fatalf("lag after sealing: %+v", lag)
	}
	cp, err := s.Checkpoint(e.ctx, true)
	if err != nil || cp == nil || cp.ChainSeq != 25 {
		t.Fatalf("checkpoint %+v %v", cp, err)
	}
	if again, _ := s.Checkpoint(e.ctx, true); again != nil {
		t.Fatal("second checkpoint without new events")
	}
	if n, err := s.AnchorPending(e.ctx, 10); err != nil || n != 1 {
		t.Fatalf("anchor %d %v", n, err)
	}
	if got, _ := anchor.ReadFile(af); len(got) != 1 || got[0].ChainSeq != 25 || got[0].VerifySignature(e.pub) != nil {
		t.Fatalf("anchor file %+v", got)
	}

	res, err := e.verifier(af).Run(e.ctx, verifier.Options{Archives: true, Record: true, Trigger: "test"})
	if err != nil {
		t.Fatal(err)
	}
	r := res.Report
	if !r.OK || r.EventsChecked != 25 || r.CheckpointsVerified != 1 || r.CheckpointsTotal != 1 {
		t.Fatalf("report %+v", r)
	}
	// Sealing parity: the chain built by SQL equals Go's construction from the genesis.
	cb := audit.NewChainBuilder(head.Genesis())
	for ev, err := range auditdb.StreamEvents(e.ctx, e.work, 0, 0) {
		if err != nil {
			t.Fatal(err)
		}
		want := *ev
		want.ChainSeq, want.PrevHash, want.ChainHash = 0, nil, nil
		if err := cb.Seal(&want, time.Now()); err != nil {
			t.Fatal(err)
		}
		if want.ChainSeq != ev.ChainSeq || fmt.Sprintf("%x", want.ChainHash) != fmt.Sprintf("%x", ev.ChainHash) {
			t.Fatalf("seq %d: SQL chain hash differs from Go construction", ev.ChainSeq)
		}
	}
	if st := e.scalar(e.work, `SELECT count(*) FROM audit.verification_runs WHERE result='ok'`); st != 1 {
		t.Fatalf("verification_runs ok rows = %d", st)
	}
	if last, _ := verifier.GetLastRun(e.ctx, e.work); last == nil || last.Result != "ok" {
		t.Fatalf("last run %+v", last)
	}
	// Incremental / ranged verification.
	res, err = e.verifier(af).Run(e.ctx, verifier.Options{From: 11, To: 20})
	if err != nil || !res.Report.OK || res.Report.EventsChecked != 10 {
		t.Fatalf("range verify: %+v %v", res.Report, err)
	}
}

func TestTamperingDetected(t *testing.T) {
	cases := []struct {
		name string
		do   func(e *env)
		kind audit.FailureKind
		seq  int64
	}{
		{"edit content column", func(e *env) {
			e.superExec(`UPDATE audit.events SET object_name = 'forged' WHERE chain_seq = 7`)
		}, audit.KindContentHashMismatch, 7},
		{"delete an event", func(e *env) {
			e.superExec(`DELETE FROM audit.events WHERE chain_seq = 9`)
		}, audit.KindGap, 9},
		{"edit chain hash", func(e *env) {
			e.superExec(`UPDATE audit.events SET chain_hash = sha256('x') WHERE chain_seq = 12`)
		}, audit.KindChainHashMismatch, 12},
		{"truncate the tail", func(e *env) {
			e.superExec(`DELETE FROM audit.events WHERE chain_seq > 14`)
		}, audit.KindTruncated, 20},
		{"rewrite content and recompute the whole chain without the key", func(e *env) {
			e.rewriteChain(5)
		}, audit.KindCheckpointMismatch, 20},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			af := filepath.Join(t.TempDir(), "anchors.jsonl")
			s := e.sealer(&anchor.File{Path: af})
			e.write(20)
			if _, err := s.SealPending(e.ctx); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Checkpoint(e.ctx, true); err != nil {
				t.Fatal(err)
			}
			if _, err := s.AnchorPending(e.ctx, 10); err != nil {
				t.Fatal(err)
			}
			// an admin to notify
			e.superExec(`INSERT INTO app.users (id, kind, username, display_name, status, security_stamp)
				VALUES (gen_random_uuid(), 'admin', 'root', 'Root', 'active', gen_random_uuid())`)
			tc.do(e)
			res, err := e.verifier(af).Run(e.ctx, verifier.Options{Archives: true, Record: true, Trigger: "test"})
			if err != nil {
				t.Fatal(err)
			}
			r := res.Report
			if r.OK {
				t.Fatalf("tampering not detected: %+v", r)
			}
			found := false
			for _, f := range r.Failures {
				if f.Kind == tc.kind && f.Seq == tc.seq {
					found = true
				}
			}
			if !found {
				t.Fatalf("want %s at seq %d, got %+v", tc.kind, tc.seq, r.Failures)
			}
			if n := e.scalar(e.work, `SELECT count(*) FROM audit.verification_runs WHERE result = 'mismatch'`); n != 1 {
				t.Fatalf("mismatch runs = %d", n)
			}
			if n := e.scalar(e.work, `SELECT count(*) FROM audit.events WHERE event_type = 'security.integrity.mismatch'`); n != 1 {
				t.Fatalf("security events = %d", n)
			}
			if n := e.scalar(e.work, `SELECT count(*) FROM app.notifications WHERE type = 'audit.verification_failed'`); n != 1 {
				t.Fatalf("notifications = %d", n)
			}
		})
	}
}

// superExec runs SQL as the superuser with triggers disabled: the strongest
// attacker that has database access but not the signing key.
func (e *env) superExec(sql string, args ...any) {
	e.t.Helper()
	conn, err := e.super.Acquire(e.ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	defer conn.Release()
	if _, err := conn.Exec(e.ctx, `SET session_replication_role = replica`); err != nil {
		e.t.Fatal(err)
	}
	if _, err := conn.Exec(e.ctx, sql, args...); err != nil {
		e.t.Fatal(err)
	}
}

// rewriteChain changes the content of event `from`, recomputes its content
// hash and every chain hash after it, exactly as a database-only attacker would.
func (e *env) rewriteChain(from int64) {
	e.t.Helper()
	head, _ := auditdb.GetHead(e.ctx, e.work)
	prev, err := auditdb.ChainHashAt(e.ctx, e.work, from-1)
	if err != nil {
		e.t.Fatal(err)
	}
	cb, _ := audit.ResumeChainBuilder(from-1, prev)
	_ = head
	var evs []*audit.Event
	for x, err := range auditdb.StreamEvents(e.ctx, e.work, from-1, 0) {
		if err != nil {
			e.t.Fatal(err)
		}
		evs = append(evs, x)
	}
	for i, x := range evs {
		if i == 0 {
			x.Metadata["count"] = 999999
		}
		h, err := x.ComputeContentHash()
		if err != nil {
			e.t.Fatal(err)
		}
		oldSeq := x.ChainSeq
		x.ContentHash, x.ChainSeq, x.PrevHash, x.ChainHash = h[:], 0, nil, nil
		if err := cb.Seal(x, time.Now()); err != nil {
			e.t.Fatal(err)
		}
		md := fmt.Sprintf(`{"transport":"http","count":%d}`, mdCount(x))
		e.superExec(`UPDATE audit.events SET metadata = $1::jsonb, content_hash = $2, prev_hash = $3, chain_hash = $4 WHERE chain_seq = $5`,
			md, x.ContentHash, x.PrevHash, x.ChainHash, oldSeq)
	}
	_ = writer.ErrStore
}

func mdCount(x *audit.Event) int64 {
	switch v := x.Metadata["count"].(type) {
	case int:
		return int64(v)
	case int64:
		return v
	default:
		n, _ := v.(interface{ Int64() (int64, error) }).Int64()
		return n
	}
}

func TestAppRoleCannotTouchTheChain(t *testing.T) {
	e := newEnv(t)
	s := e.sealer()
	e.write(3)
	if _, err := s.SealPending(e.ctx); err != nil {
		t.Fatal(err)
	}
	insertCols := func(cols, vals string) error {
		_, err := e.app.Exec(e.ctx, `INSERT INTO audit.events (id, occurred_at, content_hash, event_type, category, outcome, actor_type, source, `+cols+`)
			VALUES (gen_random_uuid(), now(), sha256('x'), 'system.startup', 'system', 'success', 'system', 'worker', `+vals+`)`)
		return err
	}
	for name, err := range map[string]error{
		"insert chain_seq":       insertCols("chain_seq", "99"),
		"insert chain_hash":      insertCols("chain_hash", "sha256('y')"),
		"insert prev_hash":       insertCols("prev_hash", "sha256('y')"),
		"insert sealed_at":       insertCols("sealed_at", "now()"),
		"insert recorded_at":     insertCols("recorded_at", "now()"),
		"insert writer_xid":      insertCols("writer_xid", "'1'::xid8"),
		"app update":             exec(e, e.app, `UPDATE audit.events SET object_name = 'x'`),
		"app update chain":       exec(e, e.app, `UPDATE audit.events SET chain_seq = 100 WHERE chain_seq = 1`),
		"app delete":             exec(e, e.app, `DELETE FROM audit.events`),
		"app truncate":           exec(e, e.app, `TRUNCATE audit.events`),
		"app seal_batch":         exec(e, e.app, `SELECT audit.seal_batch(10)`),
		"app drop fn":            exec(e, e.app, `SELECT audit.drop_archived_partition('events_2026_01')`),
		"app chain_head update":  exec(e, e.app, `UPDATE audit.chain_head SET last_seq = 0`),
		"app checkpoint insert":  exec(e, e.app, `INSERT INTO audit.checkpoints VALUES (1, sha256('x'), now(), 'k', '\x00')`),
		"app archives":           exec(e, e.app, `INSERT INTO audit.archives (partition_name) VALUES ('x')`),
		"worker update":          exec(e, e.work, `UPDATE audit.events SET object_name = 'x'`),
		"worker delete":          exec(e, e.work, `DELETE FROM audit.events`),
		"worker archives":        exec(e, e.work, `INSERT INTO audit.archives (partition_name) VALUES ('x')`),
		"worker chain_head":      exec(e, e.work, `UPDATE audit.chain_head SET last_seq = 0`),
		"worker drop unarchived": exec(e, e.work, `SELECT audit.drop_archived_partition('events_2020_01')`),
	} {
		if err == nil {
			t.Errorf("%s: unexpectedly allowed", name)
		}
	}
	// Even the owner is stopped by the append-only triggers.
	for name, err := range map[string]error{
		"owner update":   exec(e, e.owner, `UPDATE audit.events SET object_name = 'x'`),
		"owner delete":   exec(e, e.owner, `DELETE FROM audit.events`),
		"owner truncate": exec(e, e.owner, `TRUNCATE audit.events`),
		"owner head":     exec(e, e.owner, `UPDATE audit.chain_head SET last_seq = 0`),
		"owner chain":    exec(e, e.owner, `UPDATE audit.events SET chain_seq = chain_seq + 100`),
	} {
		if !isPgCode(err, "23001") {
			t.Errorf("%s: want restrict_violation, got %v", name, err)
		}
	}
	// Direct SQL sealing by a client is impossible; the chain is intact.
	res, err := e.verifier("").Run(e.ctx, verifier.Options{})
	if err != nil || !res.Report.OK || res.Report.EventsChecked != 3 {
		t.Fatalf("%+v %v", res.Report, err)
	}
}

func exec(e *env, p *pgxpool.Pool, q string) error {
	_, err := p.Exec(e.ctx, q)
	return err
}
