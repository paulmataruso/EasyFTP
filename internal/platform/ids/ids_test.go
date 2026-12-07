// SPDX-License-Identifier: AGPL-3.0-only

package ids

import (
	"github.com/jackc/pgx/v5/pgtype"
	"sort"
	"testing"
	"time"
)

func TestNewIsV7AndRoundTrips(t *testing.T) {
	u := NewUUID()
	if Version(u) != 7 || u.Bytes[8]>>6 != 0b10 {
		t.Fatalf("bad version/variant: %v", u.Bytes)
	}
	s := String(u)
	back, err := Parse(s)
	if err != nil || back != u {
		t.Fatalf("round trip: %v %v", back, err)
	}
	if d := time.Since(Time(u)); d < -time.Second || d > time.Minute {
		t.Fatalf("embedded time off: %v", d)
	}
}

func TestMonotonic(t *testing.T) {
	const n = 20000 // far beyond 4096/ms, forcing counter overflow
	out := make([]string, n)
	for i := range out {
		out[i] = New()
	}
	if !sort.StringsAreSorted(out) {
		t.Fatal("ids not increasing")
	}
	for i := 1; i < n; i++ {
		if out[i] == out[i-1] {
			t.Fatal("duplicate")
		}
	}
}

func TestMonotonicAcrossClockRegression(t *testing.T) {
	orig := now
	defer func() { now = orig }()
	base := time.Now()
	now = func() time.Time { return base }
	a := New()
	now = func() time.Time { return base.Add(-time.Hour) }
	b := New()
	if b <= a {
		t.Fatalf("regressed clock broke ordering: %s <= %s", b, a)
	}
}

func TestConcurrentUnique(t *testing.T) {
	const g, per = 8, 2000
	ch := make(chan string, g*per)
	for i := 0; i < g; i++ {
		go func() {
			for j := 0; j < per; j++ {
				ch <- New()
			}
		}()
	}
	seen := map[string]bool{}
	for i := 0; i < g*per; i++ {
		s := <-ch
		if seen[s] {
			t.Fatal("duplicate under concurrency")
		}
		seen[s] = true
	}
}

func TestParse(t *testing.T) {
	good := "0190a1b2-c3d4-7e5f-8a6b-7c8d9e0f1a2b"
	if u, err := Parse(good); err != nil || String(u) != good {
		t.Fatalf("%v %v", u, err)
	}
	if u, err := Parse("0190A1B2-C3D4-7E5F-8A6B-7C8D9E0F1A2B"); err != nil || String(u) != good {
		t.Fatal("uppercase should parse and normalise")
	}
	for _, bad := range []string{"", "x", good[:35], good + "0", "0190a1b2c3d47e5f8a6b7c8d9e0f1a2b0000", "0190a1b2-c3d4-7e5f-8a6b-7c8d9e0f1a2g"} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("Parse(%q) succeeded", bad)
		}
	}
	if u, err := Nullable(""); err != nil || u.Valid {
		t.Fatal("Nullable empty")
	}
	if String(pgtype.UUID{}) != "" {
		t.Fatal("null renders empty")
	}
}
