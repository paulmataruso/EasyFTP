// SPDX-License-Identifier: AGPL-3.0-only

package audit

import (
	"crypto/sha256"
	"encoding/binary"
	"testing"
	"time"
)

func TestGenesis(t *testing.T) {
	want := sha256.Sum256([]byte("easyftp-audit-genesis-v1" + "abc"))
	if Genesis("abc") != want {
		t.Fatal("genesis construction")
	}
	if Genesis("abc") == Genesis("abd") {
		t.Fatal("installation id ignored")
	}
}

func TestComputeEntryHashExactConstruction(t *testing.T) {
	prev := sha256.Sum256([]byte("p"))
	content := sha256.Sum256([]byte("c"))
	id := "01890000-0000-7000-8000-0123456789ab"
	at := time.Date(2026, 5, 6, 7, 8, 9, 123456000, time.UTC)
	got, err := ComputeEntryHash(prev, content, 42, at, id)
	if err != nil {
		t.Fatal(err)
	}
	var buf []byte
	buf = append(buf, prev[:]...)
	buf = append(buf, content[:]...)
	buf = binary.BigEndian.AppendUint64(buf, 42)
	buf = binary.BigEndian.AppendUint64(buf, uint64(at.UnixMicro()))
	u, _ := parseUUID(id)
	buf = append(buf, u[:]...)
	if got != sha256.Sum256(buf) {
		t.Fatal("entry hash is not SHA-256(prev||content||seq||recorded_us||uuid)")
	}
	// every input matters
	alts := []func() (Hash, error){
		func() (Hash, error) { return ComputeEntryHash(content, content, 42, at, id) },
		func() (Hash, error) { return ComputeEntryHash(prev, prev, 42, at, id) },
		func() (Hash, error) { return ComputeEntryHash(prev, content, 43, at, id) },
		func() (Hash, error) { return ComputeEntryHash(prev, content, 42, at.Add(time.Microsecond), id) },
		func() (Hash, error) {
			return ComputeEntryHash(prev, content, 42, at, "01890000-0000-7000-8000-0123456789ac")
		},
	}
	for i, f := range alts {
		if h, _ := f(); h == got {
			t.Errorf("input %d not bound", i)
		}
	}
	// sub-microsecond precision is ignored (timestamptz precision)
	if h, _ := ComputeEntryHash(prev, content, 42, at.Add(999*time.Nanosecond), id); h != got {
		t.Error("nanoseconds leaked into hash")
	}
	if _, err := ComputeEntryHash(prev, content, 1, at, "NOT-A-UUID"); err == nil {
		t.Error("bad uuid accepted")
	}
}

func TestChainBuilder(t *testing.T) {
	es := mkChain(t, 50)
	var prev = testGenesis
	for i, e := range es {
		if e.ChainSeq != int64(i+1) {
			t.Fatalf("seq %d at %d", e.ChainSeq, i)
		}
		if string(e.PrevHash) != string(prev[:]) {
			t.Fatal("link broken")
		}
		prev, _ = HashFromBytes(e.ChainHash)
	}
	// resume produces the same chain as continuous building
	cb, _ := ResumeChainBuilder(25, mustHash(es[24].ChainHash))
	e := mkEvent(25)
	e.RecordedAt = es[25].RecordedAt
	e.ID = es[25].ID
	e.ContentHash = es[25].ContentHash
	if err := cb.Seal(e, es[25].SealedAt); err != nil || string(e.ChainHash) != string(es[25].ChainHash) {
		t.Fatalf("resume diverged: %v", err)
	}
	seq, h := cb.Head()
	if seq != 26 || h != mustHash(e.ChainHash) {
		t.Fatal("head")
	}
	if cb.Seal(e, t0) == nil {
		t.Fatal("double seal accepted")
	}
	if (&ChainBuilder{}).Seal(&Event{}, t0) == nil {
		t.Fatal("seal without content hash accepted")
	}
	if _, err := ResumeChainBuilder(-1, Hash{}); err == nil {
		t.Fatal("negative resume")
	}
}

func mustHash(b []byte) Hash {
	h, err := HashFromBytes(b)
	if err != nil {
		panic(err)
	}
	return h
}

func TestHashParse(t *testing.T) {
	h := Genesis("x")
	p, err := ParseHash(h.String())
	if err != nil || p != h {
		t.Fatal("round trip")
	}
	for _, s := range []string{"", "zz", h.String()[:62], h.String() + "00"} {
		if _, err := ParseHash(s); err == nil {
			t.Errorf("%q accepted", s)
		}
	}
}
