// SPDX-License-Identifier: AGPL-3.0-only

package audit

import (
	"encoding/json"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestPrepareValidEvents(t *testing.T) {
	for i := 0; i < 6; i++ {
		e := mkEvent(i)
		if err := e.Prepare(); err != nil {
			t.Fatalf("%d: %v", i, err)
		}
		if len(e.ContentHash) != 32 {
			t.Fatal("no content hash")
		}
	}
}

func TestValidateRejects(t *testing.T) {
	cases := map[string]func(e *Event){
		"unknown type":      func(e *Event) { e.EventType = "file.exploded" },
		"reserved type":     func(e *Event) { e.EventType, e.Category = "auth.mfa.enrolled", "auth" },
		"category mismatch": func(e *Event) { e.Category = "auth" },
		"bad id":            func(e *Event) { e.ID = strings.ToUpper(e.ID) },
		"v4 id":             func(e *Event) { e.ID = "123e4567-e89b-42d3-a456-426614174000" },
		"bad outcome":       func(e *Event) { e.Outcome = "great" },
		"bad severity":      func(e *Event) { e.Severity = "loud" },
		"bad source":        func(e *Event) { e.Source = "carrier-pigeon" },
		"bad actor":         func(e *Event) { e.ActorType = "robot" },
		"actor not allowed": func(e *Event) {
			e.EventType, e.Category, e.ActorType, e.ActorUserID = "audit.accessed", "audit", ActorAnonymous, ""
		},
		"user w/o id":      func(e *Event) { e.ActorUserID = "" },
		"missing required": func(e *Event) { e.TransferID = "" },
		"missing path":     func(e *Event) { e.ObjectPath = "" },
		"outcome mismatch": func(e *Event) { e.Outcome, e.FailureReason = OutcomeFailure, "x" },
		"no occurred":      func(e *Event) { e.OccurredAt = time.Time{} },
		"unknown metadata": func(e *Event) { e.Metadata["surprise"] = 1 },
		"float metadata":   func(e *Event) { e.Metadata["bytes"] = 1.5 },
		"nul text":         func(e *Event) { e.ObjectPath = "a\x00b" },
		"bad utf8":         func(e *Event) { e.ObjectName = "a\xffb" },
		"bad uuid field":   func(e *Event) { e.ClientID = "nope" },
		"zoned ip":         func(e *Event) { e.SourceIP = netip.MustParseAddr("fe80::1%eth0") },
		"huge int":         func(e *Event) { e.Metadata["bytes"] = int64(1) << 60 },
		"chan in details":  func(e *Event) { e.Metadata["bytes"] = make(chan int) },
	}
	for name, mut := range cases {
		e := mkEvent(0)
		mut(e)
		if err := e.Prepare(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// failure outcome without reason
	e := mkEvent(2)
	e.FailureReason = ""
	if err := e.Prepare(); err == nil {
		t.Error("failure without reason accepted")
	}
	// settings section enum + required metadata
	s := &Event{ID: NewUUIDv7(t0), OccurredAt: t0, EventType: "admin.settings.changed", Category: "admin", Outcome: OutcomeSuccess,
		Severity: SevNotice, ActorType: ActorUser, ActorUserID: NewUUIDv7(t0), Source: "web", Metadata: map[string]any{}}
	if s.Prepare() == nil {
		t.Error("missing section accepted")
	}
	s.Metadata = map[string]any{"section": "bogus"}
	if s.Prepare() == nil {
		t.Error("bad section accepted")
	}
	s.Metadata = map[string]any{"section": "audit"}
	if err := s.Prepare(); err != nil {
		t.Errorf("good section rejected: %v", err)
	}
	// writer must not preset chain fields
	c := mkEvent(0)
	c.ChainSeq = 5
	if c.Prepare() == nil {
		t.Error("preset chain accepted")
	}
}

func TestPrepareRedactsAndNeverStoresSecrets(t *testing.T) {
	e := mkEvent(0)
	e.Metadata["note"] = "password=hunter2 and Bearer abcdef123456"
	e.NewValue = map[string]any{"password_hash": "$argon2id$xyz", "name": "ok", "nested": map[string]any{"api_key": "AKEY123"}}
	e.UserAgent = "curl Authorization: Basic dXNlcjpwYXNz"
	if err := e.Prepare(); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(e)
	for _, s := range []string{"hunter2", "abcdef123456", "$argon2id", "AKEY123", "dXNlcjpwYXNz"} {
		if strings.Contains(string(b), s) {
			t.Errorf("secret %q survived: %s", s, b)
		}
	}
	if e.NewValue["name"] != "ok" {
		t.Error("benign value lost")
	}
}

func TestContentHashSensitiveToEveryField(t *testing.T) {
	base := mkEvent(0)
	base.PreviousValue = map[string]any{"a": 1}
	base.NewValue = map[string]any{"a": 2}
	base.ObjectName, base.ObjectType, base.ObjectID, base.TargetPath = "n", "file", NewUUIDv7(t0), "t"
	base.ActorKind, base.ActorRole, base.SessionRef, base.RequestID, base.CorrelationID = "k", "client_member", "s", "r", NewUUIDv7(t0)
	h0, err := base.ComputeContentHash()
	if err != nil {
		t.Fatal(err)
	}
	muts := map[string]func(e *Event){
		"id": func(e *Event) { e.ID = NewUUIDv7(t0) }, "occurred": func(e *Event) { e.OccurredAt = e.OccurredAt.Add(time.Microsecond) },
		"type": func(e *Event) { e.EventType += "x" }, "category": func(e *Event) { e.Category += "x" },
		"outcome": func(e *Event) { e.Outcome = OutcomeDenied }, "severity": func(e *Event) { e.Severity = SevCritical },
		"actor_type": func(e *Event) { e.ActorType = ActorSystem }, "actor_user": func(e *Event) { e.ActorUserID = "" },
		"username": func(e *Event) { e.ActorUsername = "bob" }, "kind": func(e *Event) { e.ActorKind = "z" }, "role": func(e *Event) { e.ActorRole = "z" },
		"client": func(e *Event) { e.ClientID = "" }, "project": func(e *Event) { e.ProjectID = "" },
		"otype": func(e *Event) { e.ObjectType = "folder" }, "oid": func(e *Event) { e.ObjectID = "" }, "oname": func(e *Event) { e.ObjectName = "m" },
		"opath": func(e *Event) { e.ObjectPath += "." }, "target": func(e *Event) { e.TargetPath = "" },
		"prev": func(e *Event) { e.PreviousValue = nil }, "new": func(e *Event) { e.NewValue["a"] = 3 },
		"source": func(e *Event) { e.Source = "api" }, "ip": func(e *Event) { e.SourceIP = netip.MustParseAddr("192.0.2.11") },
		"ua": func(e *Event) { e.UserAgent = "" }, "session": func(e *Event) { e.SessionRef = "" }, "req": func(e *Event) { e.RequestID = "q" },
		"corr": func(e *Event) { e.CorrelationID = "" }, "transfer": func(e *Event) { e.TransferID = "" },
		"reason": func(e *Event) { e.FailureReason = "why" }, "meta": func(e *Event) { e.Metadata["bytes"] = int64(99) },
		"metakey": func(e *Event) { e.Metadata["extra"] = true }, "ver": func(e *Event) { e.SchemaVer = 2 },
	}
	for name, m := range muts {
		e := *base
		e.Metadata, e.NewValue, e.PreviousValue = deepCopyMap(base.Metadata), deepCopyMap(base.NewValue), deepCopyMap(base.PreviousValue)
		m(&e)
		h, err := e.ComputeContentHash()
		if err != nil || h == h0 {
			t.Errorf("%s: hash unchanged (err=%v)", name, err)
		}
	}
	// Fields that must NOT affect the content hash (they are bound by the chain hash instead).
	e := *base
	e.RecordedAt = e.RecordedAt.Add(time.Hour)
	e.ChainSeq, e.SealedAt = 9, t0
	if h, _ := e.ComputeContentHash(); h != h0 {
		t.Error("recorded_at / chain fields leaked into the content hash")
	}
	// nil vs empty string vs "" collapse consistently; nil metadata == {}
	e2 := *base
	e2.Metadata = nil
	e3 := *base
	e3.Metadata = map[string]any{}
	h2, _ := e2.ComputeContentHash()
	h3, _ := e3.ComputeContentHash()
	if h2 != h3 {
		t.Error("nil metadata must hash like {}")
	}
}

func TestContentHashDeterministicAndKeyOrderIndependent(t *testing.T) {
	a := mkEvent(0)
	a.Metadata = map[string]any{"bytes": 1, "items": 2, "size": 3}
	b := *a
	b.Metadata = map[string]any{"size": 3, "items": 2, "bytes": 1}
	ha, _ := a.ComputeContentHash()
	hb, _ := b.ComputeContentHash()
	if ha != hb {
		t.Fatal("map order affects hash")
	}
	// json.Number / int / float64-integer all hash the same (DB round trip yields float64)
	c := *a
	c.Metadata = map[string]any{"bytes": json.Number("1"), "items": float64(2), "size": int64(3)}
	hc, err := c.ComputeContentHash()
	if err != nil || hc != ha {
		t.Fatalf("numeric representations diverge: %v", err)
	}
}

func TestTimestampFormat(t *testing.T) {
	got := ts(time.Date(2026, 1, 2, 3, 4, 5, 123456789, time.FixedZone("x", 3600)))
	if got != "2026-01-02T02:04:05.123456Z" {
		t.Fatal(got)
	}
	if ts(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)) != "2026-01-02T03:04:05.000000Z" {
		t.Fatal("six digits required")
	}
}

func TestEventJSONRoundTrip(t *testing.T) {
	es := mkChain(t, 9)
	for _, e := range es {
		e.PreviousValue = map[string]any{"x": []any{1, "é", nil}}
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		var back Event
		if err := json.Unmarshal(b, &back); err != nil {
			t.Fatalf("%v: %s", err, b)
		}
		h1, _ := e.ComputeContentHash()
		h2, err := back.ComputeContentHash()
		if err != nil || h1 != h2 {
			t.Fatalf("content hash changed over JSON round trip: %v", err)
		}
		if back.ChainSeq != e.ChainSeq || string(back.ChainHash) != string(e.ChainHash) || !back.RecordedAt.Equal(e.RecordedAt) {
			t.Fatal("chain fields changed over round trip")
		}
	}
	var x Event
	if json.Unmarshal([]byte(`{"id":"x","bogus":1}`), &x) == nil {
		t.Error("unknown field accepted")
	}
}

func TestUUIDv7(t *testing.T) {
	id := NewUUIDv7(t0)
	if !IsUUIDv7(id) || IsUUIDv7(strings.ToUpper(id)) || IsUUIDv7("") {
		t.Fatal(id)
	}
}
