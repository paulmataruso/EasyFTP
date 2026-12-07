// SPDX-License-Identifier: AGPL-3.0-only

package audit

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"iter"
	"net/netip"
	"testing"
	"time"
)

func verifyAll(t *testing.T, es []*Event, cps []Checkpoint, pub ed25519.PublicKey) *Report {
	t.Helper()
	r, err := Verify(Events(es), cps, pub, Options{Genesis: testGenesis})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func hasKind(r *Report, k FailureKind) bool {
	for _, f := range r.Failures {
		if f.Kind == k {
			return true
		}
	}
	return false
}

func TestVerifyCleanChain(t *testing.T) {
	pub, priv := testKey(t)
	es := mkChain(t, 30)
	cps := []Checkpoint{cpAt(t, priv, es, 10), cpAt(t, priv, es, 20), cpAt(t, priv, es, 30)}
	r := verifyAll(t, es, cps, pub)
	if !r.OK || r.FirstBadSeq != 0 || r.EventsChecked != 30 || r.LastVerifiedSeq != 30 || r.CheckpointsVerified != 3 ||
		r.LastVerifiedCheckpoint == nil || r.LastVerifiedCheckpoint.ChainSeq != 30 || r.Result() != "ok" {
		t.Fatalf("%+v", r)
	}
	// empty chain, no checkpoints
	if r := verifyAll(t, nil, nil, nil); !r.OK || r.EventsChecked != 0 {
		t.Fatal("empty chain")
	}
	if _, err := Verify(Events(es), cps, nil, Options{Genesis: testGenesis}); err == nil {
		t.Fatal("checkpoints without key must be an error")
	}
}

type mutation struct {
	name string
	// apply returns the tampered chain; the expected first-bad seq (0 = skip check)
	apply func(es []*Event, at int) ([]*Event, int64)
}

func fieldMutations() []mutation {
	m := func(name string, f func(e *Event)) mutation {
		return mutation{name, func(es []*Event, at int) ([]*Event, int64) {
			f(es[at])
			return es, int64(at + 1)
		}}
	}
	return []mutation{
		m("occurred_at", func(e *Event) { e.OccurredAt = e.OccurredAt.Add(time.Microsecond) }),
		m("event_type", func(e *Event) { e.EventType = "file.upload.completed" }),
		m("outcome", func(e *Event) { e.Outcome = OutcomeDenied }),
		m("severity", func(e *Event) { e.Severity = SevCritical }),
		m("actor_username", func(e *Event) { e.ActorUsername += "x" }),
		m("object_path", func(e *Event) { e.ObjectPath = "evil" }),
		m("source_ip", func(e *Event) { e.SourceIP = netip.MustParseAddr("203.0.113.1") }),
		m("user_agent", func(e *Event) { e.UserAgent = "other" }),
		m("failure_reason", func(e *Event) { e.FailureReason = "x" }),
		m("metadata value", func(e *Event) { e.Metadata["bytes"] = int64(123456) }),
		m("metadata key", func(e *Event) { e.Metadata["injected"] = true }),
		m("new_value", func(e *Event) { e.NewValue = map[string]any{"a": 1} }),
		m("schema", func(e *Event) { e.SchemaVer = 7 }),
		m("id", func(e *Event) { e.ID = NewUUIDv7(t0) }),
		m("recorded_at", func(e *Event) { e.RecordedAt = e.RecordedAt.Add(time.Microsecond) }),
		m("content_hash byte", func(e *Event) { e.ContentHash[5] ^= 1 }),
		m("prev_hash byte", func(e *Event) { e.PrevHash[31] ^= 1 }),
		m("chain_hash byte", func(e *Event) { e.ChainHash[0] ^= 0x80 }),
		m("chain_seq", func(e *Event) { e.ChainSeq += 1 }),
	}
}

func TestTamperEveryFieldEveryPosition(t *testing.T) {
	pub, priv := testKey(t)
	base := mkChain(t, 12)
	cps := []Checkpoint{cpAt(t, priv, base, 6), cpAt(t, priv, base, 12)}
	for _, mu := range fieldMutations() {
		for at := 0; at < len(base); at++ {
			es := cloneChain(base)
			es, want := mu.apply(es, at)
			r := verifyAll(t, es, cps, pub)
			if r.OK {
				t.Errorf("%s @%d: tampering NOT detected", mu.name, at+1)
				continue
			}
			if want != 0 && r.FirstBadSeq != want {
				t.Errorf("%s @%d: first bad %d want %d (%+v)", mu.name, at+1, r.FirstBadSeq, want, r.Failures)
			}
		}
	}
}

func TestTamperDeleteInsertReorder(t *testing.T) {
	pub, priv := testKey(t)
	base := mkChain(t, 12)
	cps := []Checkpoint{cpAt(t, priv, base, 12)}

	for at := 0; at < 12; at++ {
		es := cloneChain(base)
		es = append(es[:at], es[at+1:]...)
		r := verifyAll(t, es, cps, pub)
		if r.OK {
			t.Fatalf("delete @%d undetected", at+1)
		}
		if at < 11 && (r.FirstBadSeq != int64(at+1) || !hasKind(r, KindGap)) {
			t.Errorf("delete @%d: %+v", at+1, r.Failures)
		}
		if at == 11 && !hasKind(r, KindTruncated) { // tail deletion caught by the signed checkpoint
			t.Errorf("tail delete: %+v", r.Failures)
		}
	}
	// truncate tail with no checkpoint after: unavoidable without an external anchor (documented)
	if r := verifyAll(t, cloneChain(base)[:8], nil, nil); !r.OK {
		t.Error("an unanchored tail truncation is indistinguishable from a shorter chain")
	}
	// ... but a checkpoint past the cut catches it
	if r := verifyAll(t, cloneChain(base)[:8], cps, pub); r.OK || !hasKind(r, KindTruncated) || r.FirstBadSeq != 12 {
		t.Errorf("truncation: %+v", r)
	}
	// drop everything
	if r := verifyAll(t, nil, cps, pub); r.OK {
		t.Error("empty vs checkpoint")
	}

	// reorder adjacent
	for at := 0; at+1 < 12; at++ {
		es := cloneChain(base)
		es[at], es[at+1] = es[at+1], es[at]
		r := verifyAll(t, es, cps, pub)
		if r.OK || r.FirstBadSeq != int64(at+1) || !hasKind(r, KindReorder) {
			t.Errorf("swap @%d: %+v", at+1, r.Failures)
		}
	}
	// far swap
	es := cloneChain(base)
	es[2], es[9] = es[9], es[2]
	if r := verifyAll(t, es, cps, pub); r.OK {
		t.Error("far swap undetected")
	}
	// duplicate event
	es = cloneChain(base)
	es = append(es[:5], append([]*Event{es[4]}, es[5:]...)...)
	if r := verifyAll(t, es, cps, pub); r.OK || !hasKind(r, KindReorder) {
		t.Errorf("duplicate: %+v", r)
	}
	// insert a forged event (valid content hash, copied chain fields) in the middle
	for at := 1; at < 11; at++ {
		es = cloneChain(base)
		forged := mkEvent(100 + at)
		if err := forged.Prepare(); err != nil {
			t.Fatal(err)
		}
		forged.ChainSeq = int64(at + 1)
		forged.PrevHash, forged.ChainHash = es[at].PrevHash, es[at].ChainHash
		es = append(es[:at], append([]*Event{forged}, es[at:]...)...)
		if r := verifyAll(t, es, cps, pub); r.OK {
			t.Errorf("insert @%d undetected", at)
		}
	}
	// insert with a sequence number nobody expects
	es = cloneChain(base)
	extra := *es[3]
	extra.ChainSeq = 4
	es = append(es[:4], append([]*Event{&extra}, es[4:]...)...)
	if r := verifyAll(t, es, cps, pub); r.OK {
		t.Error("renumbered insert undetected")
	}
	// unsealed row mixed in
	es = cloneChain(base)
	un := mkEvent(77)
	_ = un.Prepare()
	es[6] = un
	if r := verifyAll(t, es, cps, pub); r.OK || !hasKind(r, KindMalformed) {
		t.Errorf("unsealed: %+v", r)
	}
	if r := verifyAll(t, []*Event{nil}, nil, nil); r.OK {
		t.Error("nil event")
	}
}

// An attacker with database access rewrites event k and recomputes every hash
// after it. Content and chain are then internally consistent: only the signed
// checkpoint exposes it.
func TestRecomputedChainDetectedByCheckpoint(t *testing.T) {
	pub, priv := testKey(t)
	base := mkChain(t, 40)
	cps := []Checkpoint{cpAt(t, priv, base, 10), cpAt(t, priv, base, 25), cpAt(t, priv, base, 40)}

	for _, k := range []int{0, 3, 9, 10, 24, 25, 38, 39} {
		es := cloneChain(base)
		es[k].ObjectPath = "tampered/" + es[k].ObjectPath
		es[k].Metadata["bytes"] = int64(-1)
		// rebuild the whole chain from k onward
		var prev Hash = testGenesis
		if k > 0 {
			prev = mustHash(es[k-1].ChainHash)
		}
		cb, _ := ResumeChainBuilder(int64(k), prev)
		for i := k; i < len(es); i++ {
			h, _ := es[i].ComputeContentHash()
			es[i].ContentHash = h.Bytes()
			es[i].ChainSeq, es[i].PrevHash, es[i].ChainHash = 0, nil, nil
			if err := cb.Seal(es[i], es[i].SealedAt); err != nil {
				t.Fatal(err)
			}
		}
		// without checkpoints the forgery is internally consistent (that is the threat)
		if r := verifyAll(t, es, nil, nil); !r.OK {
			t.Fatalf("recomputation should be self-consistent: %+v", r)
		}
		r := verifyAll(t, es, cps, pub)
		if r.OK || !hasKind(r, KindCheckpointMismatch) {
			t.Fatalf("k=%d: forged recomputed chain not detected: %+v", k, r)
		}
		var firstCP int64
		for _, c := range cps {
			if c.ChainSeq >= int64(k+1) {
				firstCP = c.ChainSeq
				break
			}
		}
		if r.FirstBadSeq != firstCP {
			t.Errorf("k=%d first bad %d want %d", k, r.FirstBadSeq, firstCP)
		}
	}
}

func TestForgedCheckpoints(t *testing.T) {
	pub, priv := testKey(t)
	_, evil := testKey(t)
	base := mkChain(t, 10)
	good := cpAt(t, priv, base, 10)

	// signed by another key
	r := verifyAll(t, base, []Checkpoint{cpAt(t, evil, base, 10)}, pub)
	if r.OK || !hasKind(r, KindBadSignature) {
		t.Errorf("foreign key: %+v", r)
	}
	// altered fields
	bad := good
	bad.ChainHash = mustHash(base[4].ChainHash)
	if r := verifyAll(t, base, []Checkpoint{bad}, pub); r.OK || !hasKind(r, KindBadSignature) {
		t.Errorf("altered hash: %+v", r)
	}
	// properly signed but for a different hash (legit signer, wrong content): checkpoint mismatch
	h := Genesis("other")
	wrong, _ := SignCheckpoint(priv, 10, h, t0)
	if r := verifyAll(t, base, []Checkpoint{wrong}, pub); r.OK || !hasKind(r, KindCheckpointMismatch) || r.FirstBadSeq != 10 {
		t.Errorf("signed wrong hash: %+v", r)
	}
	// duplicate checkpoint at the same seq with different hashes
	if r := verifyAll(t, base, []Checkpoint{good, wrong}, pub); r.OK {
		t.Error("conflicting checkpoints accepted")
	}
	// checkpoint signed past the end
	far, _ := SignCheckpoint(priv, 99, h, t0)
	if r := verifyAll(t, base, []Checkpoint{far}, pub); r.OK || !hasKind(r, KindTruncated) {
		t.Errorf("beyond end: %+v", r)
	}
	// only a clean checkpoint is OK and counted
	if r := verifyAll(t, base, []Checkpoint{good}, pub); !r.OK || r.CheckpointsVerified != 1 {
		t.Errorf("%+v", r)
	}
}

func TestIncrementalAndBoundedVerification(t *testing.T) {
	pub, priv := testKey(t)
	base := mkChain(t, 30)
	cps := []Checkpoint{cpAt(t, priv, base, 10), cpAt(t, priv, base, 20), cpAt(t, priv, base, 30)}
	// resume from checkpoint 10
	r, err := Verify(Events(base[10:]), cps, pub, Options{Genesis: testGenesis, StartSeq: 10, StartHash: mustHash(base[9].ChainHash)})
	if err != nil || !r.OK || r.EventsChecked != 20 || r.CheckpointsVerified != 3 {
		t.Fatalf("%v %+v", err, r)
	}
	// wrong trusted start hash
	r, _ = Verify(Events(base[10:]), cps, pub, Options{Genesis: testGenesis, StartSeq: 10, StartHash: Genesis("x")})
	if r.OK {
		t.Fatal("bad start hash accepted")
	}
	// first event not StartSeq+1
	r, _ = Verify(Events(base[11:]), nil, nil, Options{Genesis: testGenesis, StartSeq: 10, StartHash: mustHash(base[9].ChainHash)})
	if r.OK || !hasKind(r, KindGap) {
		t.Fatalf("%+v", r)
	}
	// bounded: ToSeq stops early, later checkpoints are unverified, not truncated
	r, err = Verify(Events(base), cps, pub, Options{Genesis: testGenesis, ToSeq: 15})
	if err != nil || !r.OK || r.EventsChecked != 15 || r.CheckpointsVerified != 1 || r.CheckpointsUnverified != 2 || r.LastVerifiedSeq != 15 {
		t.Fatalf("%v %+v", err, r)
	}
	if _, err := Verify(Events(base), nil, nil, Options{ToSeq: 3, StartSeq: 5}); err == nil {
		t.Fatal("bad bounds")
	}
	// tampering before ToSeq still detected, after it ignored
	es := cloneChain(base)
	es[20].ObjectPath = "x"
	if r, _ := Verify(Events(es), nil, nil, Options{Genesis: testGenesis, ToSeq: 15}); !r.OK {
		t.Fatal("outside range should not matter")
	}
}

func TestIteratorErrorAndEarlyStop(t *testing.T) {
	base := mkChain(t, 5)
	boom := errors.New("db gone")
	seq := func(yield func(*Event, error) bool) {
		for _, e := range base[:3] {
			if !yield(e, nil) {
				return
			}
		}
		yield(nil, boom)
	}
	r, err := Verify(iter.Seq2[*Event, error](seq), nil, nil, Options{Genesis: testGenesis})
	if !errors.Is(err, boom) || r == nil || r.EventsChecked != 3 {
		t.Fatalf("%v %+v", err, r)
	}
}

func TestFirstBadSeqIsMinimumAcrossFailures(t *testing.T) {
	pub, priv := testKey(t)
	_, evil := testKey(t)
	base := mkChain(t, 20)
	es := cloneChain(base)
	es[14].UserAgent = "tampered"
	r := verifyAll(t, es, []Checkpoint{cpAt(t, evil, base, 3)}, pub)
	if r.OK || r.FirstBadSeq != 3 || len(r.Failures) < 2 {
		t.Fatalf("%+v", r)
	}
	_ = priv
	_ = fmt.Sprint
}

func FuzzVerifyNeverPanics(f *testing.F) {
	f.Add(uint8(3), uint8(1), uint8(0))
	f.Fuzz(func(t *testing.T, n, op, at uint8) {
		es := mkChain(t, int(n%8)+1)
		i := int(at) % len(es)
		switch op % 4 {
		case 0:
			es = append(es[:i], es[i+1:]...)
		case 1:
			es[i].ContentHash[int(at)%32] ^= 1 << (at % 8)
		case 2:
			es[i].PrevHash = nil
		case 3:
			es = append(es, es[i])
		}
		r, err := Verify(Events(es), nil, nil, Options{Genesis: testGenesis})
		if err != nil {
			t.Fatal(err)
		}
		if op%4 != 0 || i != len(es) { // any tamper except tail deletion must be caught
			if r.OK && !(op%4 == 0 && i == len(es)) {
				t.Fatalf("undetected op=%d at=%d len=%d", op%4, i, len(es))
			}
		}
	})
}

// Benchmark: build and verify a 100k-event chain.
func BenchmarkChainBuildVerify100k(b *testing.B) {
	const n = 100_000
	pub, priv := testKey(b)
	// events prepared once (writer cost) so the timed loop measures sealing + verification
	prepared := make([]*Event, n)
	for i := range prepared {
		e := mkEvent(i)
		if err := e.Prepare(); err != nil {
			b.Fatal(err)
		}
		prepared[i] = e
	}
	b.ResetTimer()
	for it := 0; it < b.N; it++ {
		cb := NewChainBuilder(testGenesis)
		es := make([]*Event, n)
		for i, p := range prepared {
			c := *p
			if err := cb.Seal(&c, c.RecordedAt); err != nil {
				b.Fatal(err)
			}
			es[i] = &c
		}
		_, h := cb.Head()
		cp, _ := SignCheckpoint(priv, n, h, t0)
		r, err := Verify(Events(es), []Checkpoint{cp}, pub, Options{Genesis: testGenesis})
		if err != nil || !r.OK {
			b.Fatalf("%v %+v", err, r)
		}
	}
	b.ReportMetric(float64(n)*float64(b.N)/b.Elapsed().Seconds(), "events/s")
}

func BenchmarkPrepareEvent(b *testing.B) {
	for i := 0; i < b.N; i++ {
		e := mkEvent(i)
		if err := e.Prepare(); err != nil {
			b.Fatal(err)
		}
	}
}
