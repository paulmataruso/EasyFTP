// SPDX-License-Identifier: AGPL-3.0-only

package hooks

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func providerHandler(fa *fakeAudit) http.Handler {
	return New(Deps{Secret: "s", Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Audit: fa, DB: fakeDB{}})
}

func postProvider(h http.Handler, query string) int {
	req := httptest.NewRequest("POST", "/internal/sftpgo/provider?"+query, strings.NewReader(`{"username":"x","has_password":true}`))
	req.Header.Set(SecretHeader, "s")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code
}

func TestProviderServiceActorIsNotDrift(t *testing.T) {
	fa := &fakeAudit{}
	if c := postProvider(providerHandler(fa), "action=update&object_type=user&object_name=alice&username=easyftp-svc&ip=172.30.77.5"); c != 200 {
		t.Fatalf("status %d", c)
	}
	if len(fa.events) != 0 {
		t.Fatalf("service-identity change recorded as drift: %+v", fa.events)
	}
}

func TestProviderOtherActorIsDrift(t *testing.T) {
	fa := &fakeAudit{}
	if c := postProvider(providerHandler(fa), "action=add&object_type=admin&object_name=mallory&username=admin&ip=10.0.0.9"); c != 200 {
		t.Fatalf("status %d", c)
	}
	if len(fa.events) != 1 {
		t.Fatalf("want 1 event, got %d", len(fa.events))
	}
	ev := fa.events[0]
	if ev.EventType != EventDrift || !strings.Contains(ev.Metadata["detail"].(string), `"admin"`) || ev.ObjectType != "sftpgo_admin" ||
		ev.ObjectName != "mallory" || ev.SourceIP.String() != "10.0.0.9" {
		t.Fatalf("bad event %+v", ev)
	}
}

func TestProviderUnconfiguredFailsClosed(t *testing.T) {
	h := NewHandler("s", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if c := postProvider(h, "action=add&object_type=admin&object_name=m&username=admin"); c != 503 {
		t.Fatalf("status %d", c)
	}
}

func TestProviderStartupLoadIsExpected(t *testing.T) {
	fa := &fakeAudit{}
	h := providerHandler(fa)
	for _, q := range []string{
		"action=add&object_type=admin&object_name=easyftp-svc&username=__system__",
		"action=add&object_type=api_key&object_name=AbCdEfGh&username=__system__",
	} {
		if c := postProvider(h, q); c != 200 {
			t.Fatalf("%s: %d", q, c)
		}
	}
	if len(fa.events) != 0 {
		t.Fatalf("startup load recorded as drift: %d", len(fa.events))
	}
	// A different admin, or a delete, by the system actor is still drift.
	for _, q := range []string{
		"action=add&object_type=admin&object_name=mallory&username=__system__",
		"action=delete&object_type=admin&object_name=easyftp-svc&username=__system__",
	} {
		_ = postProvider(h, q)
	}
	if len(fa.events) != 2 {
		t.Fatalf("want 2 drift events, got %d", len(fa.events))
	}
}
