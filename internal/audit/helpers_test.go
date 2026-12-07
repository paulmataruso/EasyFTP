// SPDX-License-Identifier: AGPL-3.0-only

package audit

import (
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"net/netip"
	"testing"
	"time"
)

var t0 = time.Date(2026, 3, 1, 12, 0, 0, 123456000, time.UTC)

func mkEvent(i int) *Event {
	at := t0.Add(time.Duration(i) * time.Millisecond)
	e := &Event{
		ID: NewUUIDv7(at), RecordedAt: at.Add(time.Microsecond * 7), OccurredAt: at,
		Source: "web", SourceIP: netip.MustParseAddr("192.0.2.10"), UserAgent: "ua/1", Severity: SevInfo,
		Outcome: OutcomeSuccess, Metadata: map[string]any{"bytes": int64(i)},
	}
	switch i % 3 {
	case 0:
		e.EventType, e.Category = "file.upload.started", "file"
		e.ActorType, e.ActorUserID, e.ActorUsername = ActorUser, NewUUIDv7(at), "alice"
		e.ClientID, e.ProjectID, e.ObjectPath, e.TransferID = NewUUIDv7(at), NewUUIDv7(at), "a/b/c€.txt", NewUUIDv7(at)
	case 1:
		e.EventType, e.Category = "system.job.started", "system"
		e.ActorType, e.Source = ActorSystem, "worker"
		e.SourceIP = netip.Addr{}
		e.Metadata = map[string]any{"job": "cleanup"}
	default:
		e.EventType, e.Category = "auth.login.failed", "auth"
		e.Outcome, e.FailureReason = OutcomeFailure, "bad_credentials"
		e.ActorType = ActorAnonymous
		e.Metadata = map[string]any{"attempts": 3}
	}
	return e
}

var testGenesis = Genesis("11111111-2222-7333-8444-555555555555")

func mkChain(tb testing.TB, n int) []*Event {
	tb.Helper()
	cb := NewChainBuilder(testGenesis)
	out := make([]*Event, n)
	for i := range out {
		e := mkEvent(i)
		if err := e.Prepare(); err != nil {
			tb.Fatalf("prepare %d: %v", i, err)
		}
		if err := cb.Seal(e, e.RecordedAt.Add(time.Second)); err != nil {
			tb.Fatal(err)
		}
		out[i] = e
	}
	return out
}

func testKey(tb testing.TB) (ed25519.PublicKey, ed25519.PrivateKey) {
	tb.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		tb.Fatal(err)
	}
	return pub, priv
}

func cpAt(tb testing.TB, priv ed25519.PrivateKey, es []*Event, seq int) Checkpoint {
	tb.Helper()
	e := es[seq-1]
	h, _ := HashFromBytes(e.ChainHash)
	c, err := SignCheckpoint(priv, e.ChainSeq, h, e.SealedAt.Add(time.Minute))
	if err != nil {
		tb.Fatal(err)
	}
	return c
}

func cloneChain(es []*Event) []*Event {
	out := make([]*Event, len(es))
	for i, e := range es {
		c := *e
		c.ContentHash = append([]byte(nil), e.ContentHash...)
		c.PrevHash = append([]byte(nil), e.PrevHash...)
		c.ChainHash = append([]byte(nil), e.ChainHash...)
		c.Metadata = deepCopyMap(e.Metadata)
		out[i] = &c
	}
	return out
}

func deepCopyMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	v, err := normalize(m)
	if err != nil {
		panic(fmt.Sprint(err))
	}
	return v.(map[string]any)
}
