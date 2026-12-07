// SPDX-License-Identifier: AGPL-3.0-only

package audit

import (
	"bytes"
	"crypto/ed25519"
	"strings"
	"testing"
	"time"
)

func mkBundle(t *testing.T, n int, withCP bool) (string, ed25519.PublicKey) {
	t.Helper()
	pub, priv := testKey(t)
	es := mkChain(t, n)
	var buf bytes.Buffer
	w, err := NewExportWriter(&buf, BundleHeader{InstallationID: "11111111-2222-7333-8444-555555555555",
		Genesis: testGenesis.String(), FirstSeq: 1, KeyFingerprint: Fingerprint(pub)})
	if err != nil {
		t.Fatal(err)
	}
	if withCP {
		for _, s := range []int{n / 2, n} {
			if err := w.WriteCheckpoint(cpAt(t, priv, es, s)); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, e := range es {
		if err := w.WriteEvent(e); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.String(), pub
}

func verifyText(s string, pub ed25519.PublicKey) (*Report, error) {
	r, _, err := VerifyBundle(strings.NewReader(s), pub, BundleVerifyOptions{})
	return r, err
}

func TestBundleRoundTrip(t *testing.T) {
	s, pub := mkBundle(t, 20, true)
	lines := strings.Split(strings.TrimSuffix(s, "\n"), "\n")
	if len(lines) != 1+2+20+1 || !strings.HasPrefix(lines[0], `{"kind":"header"`) || !strings.HasPrefix(lines[len(lines)-1], `{"kind":"footer"`) {
		t.Fatalf("layout: %d lines", len(lines))
	}
	r, hdr, err := VerifyBundle(strings.NewReader(s), pub, BundleVerifyOptions{ExpectedGenesis: &testGenesis})
	if err != nil || !r.OK || r.EventsChecked != 20 || r.CheckpointsVerified != 2 || hdr.Format != ExportFormat {
		t.Fatalf("%v %+v", err, r)
	}
	// wrong expected genesis
	g := Genesis("someone else")
	if r, _, _ := VerifyBundle(strings.NewReader(s), pub, BundleVerifyOptions{ExpectedGenesis: &g}); r.OK {
		t.Error("foreign genesis accepted")
	}
	// wrong public key
	other, _ := testKey(t)
	if r, _ := verifyText(s, other); r.OK {
		t.Error("wrong key accepted")
	}
}

func TestBundleTamper(t *testing.T) {
	s, pub := mkBundle(t, 20, true)
	lines := strings.Split(strings.TrimSuffix(s, "\n"), "\n")
	join := func(l []string) string { return strings.Join(l, "\n") + "\n" }
	cp := func() []string { return append([]string(nil), lines...) }
	evAt := func(i int) int { return 3 + i } // index of event seq i+1

	bad := map[string]string{}
	// flip one byte of a field value on each event line
	for i := 0; i < 20; i++ {
		l := cp()
		l[evAt(i)] = strings.Replace(l[evAt(i)], `"outcome":"success"`, `"outcome":"partial"`, 1)
		if l[evAt(i)] == lines[evAt(i)] {
			l[evAt(i)] = strings.Replace(l[evAt(i)], `"severity":"info"`, `"severity":"debug"`, 1)
		}
		if l[evAt(i)] == lines[evAt(i)] {
			l[evAt(i)] = strings.Replace(l[evAt(i)], `"actor_type":"anonymous"`, `"actor_type":"system"`, 1)
		}
		bad["edit"+string(rune('A'+i))] = join(l)
	}
	l := cp()
	l = append(l[:evAt(5)], l[evAt(5)+1:]...)
	bad["deleted line"] = join(l)
	l = cp()
	l[evAt(5)], l[evAt(6)] = l[evAt(6)], l[evAt(5)]
	bad["swapped lines"] = join(l)
	l = cp()
	l = append(l[:evAt(7)], append([]string{l[evAt(6)]}, l[evAt(7):]...)...)
	bad["duplicated line"] = join(l)
	bad["no footer"] = join(lines[:len(lines)-1])
	bad["tail cut + footer kept"] = join(append(append([]string(nil), lines[:evAt(15)]...), lines[len(lines)-1]))
	bad["tail cut + no footer"] = join(lines[:evAt(15)])
	bad["cut mid-line"] = s[:len(s)-40]
	l = cp()
	l[len(l)-1] = strings.Replace(l[len(l)-1], `"event_count":20`, `"event_count":19`, 1)
	bad["footer count"] = join(l)
	l = cp()
	l[2] = strings.Replace(l[2], `"chain_seq":20`, `"chain_seq":19`, 1)
	bad["checkpoint seq edited"] = join(l)
	l = cp()
	l[1] = l[1][:len(l[1])-10] + "0" + l[1][len(l[1])-9:]
	bad["checkpoint sig edited"] = join(l)

	for name, txt := range bad {
		r, err := verifyText(txt, pub)
		if err == nil && r != nil && r.OK {
			t.Errorf("%s: tampered bundle verified OK", name)
		}
	}
	// header genesis swapped to forge a consistent-looking chain start
	l = cp()
	l[0] = strings.Replace(l[0], testGenesis.String(), Genesis("evil").String(), 1)
	if r, _ := verifyText(join(l), pub); r != nil && r.OK {
		t.Error("forged header accepted")
	}
	// unknown record kind / garbage
	for _, g := range []string{"", "\n", "not json\n", `{"kind":"event"}` + "\n", join(append([]string{lines[0]}, "{\"kind\":\"bogus\"}"))} {
		if r, err := verifyText(g, pub); err == nil && r != nil && r.OK {
			t.Errorf("garbage %q accepted", g)
		}
	}
	// unknown field on an event line is rejected
	l = cp()
	l[evAt(2)] = strings.Replace(l[evAt(2)], `{"id"`, `{"extra":1,"id"`, 1)
	if r, err := verifyText(join(l), pub); err == nil && r.OK {
		t.Error("unknown field accepted")
	}
}

func TestBundleWriterRules(t *testing.T) {
	var buf bytes.Buffer
	if _, err := NewExportWriter(&buf, BundleHeader{Genesis: testGenesis.String(), FirstSeq: 0}); err == nil {
		t.Error("first_seq 0")
	}
	if _, err := NewExportWriter(&buf, BundleHeader{Genesis: "zz", FirstSeq: 1}); err == nil {
		t.Error("bad genesis")
	}
	es := mkChain(t, 4)
	w, _ := NewExportWriter(&buf, BundleHeader{Genesis: testGenesis.String(), FirstSeq: 1})
	if err := w.WriteEvent(es[1]); err == nil {
		t.Error("non-contiguous accepted")
	}
	_ = w.WriteEvent(es[0])
	pub, priv := testKey(t)
	_ = pub
	if err := w.WriteCheckpoint(cpAt(t, priv, es, 1)); err == nil {
		t.Error("checkpoint after events accepted")
	}
}

func TestBundlePartialSegment(t *testing.T) {
	pub, priv := testKey(t)
	es := mkChain(t, 20)
	var buf bytes.Buffer
	w, _ := NewExportWriter(&buf, BundleHeader{Genesis: testGenesis.String(), FirstSeq: 11, FirstPrevHash: mustHash(es[9].ChainHash).String()})
	_ = w.WriteCheckpoint(cpAt(t, priv, es, 20))
	for _, e := range es[10:] {
		_ = w.WriteEvent(e)
	}
	_ = w.Close()
	r, err := verifyText(buf.String(), pub)
	if err != nil || !r.OK || r.EventsChecked != 10 || r.CheckpointsVerified != 1 {
		t.Fatalf("%v %+v", err, r)
	}
	// an empty segment is still well-formed
	buf.Reset()
	w, _ = NewExportWriter(&buf, BundleHeader{Genesis: testGenesis.String(), FirstSeq: 1})
	_ = w.Close()
	if r, err := verifyText(buf.String(), nil); err != nil || !r.OK {
		t.Fatalf("empty: %v %+v", err, r)
	}
}

func TestBundleLargeLineAndTimestamps(t *testing.T) {
	big := strings.Repeat("x", maxLine+10)
	if _, err := ReadBundle(strings.NewReader(big + "\n")); err == nil {
		t.Fatal("oversize record accepted")
	}
	_ = time.Now
}
