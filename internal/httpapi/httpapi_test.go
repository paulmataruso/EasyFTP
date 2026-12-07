// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func get(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func ok() Check { return Check{Name: "a", Run: func(context.Context) error { return nil }} }
func fail() Check {
	return Check{Name: "b", Run: func(context.Context) error { return errors.New("down") }}
}

func TestHealthz(t *testing.T) {
	if rec := get(t, NewHandler(Options{TLSMode: "acme"}), "/healthz"); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
}

func TestReadyz(t *testing.T) {
	rec := get(t, NewHandler(Options{TLSMode: "acme", Checks: []Check{ok()}}), "/readyz")
	if rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	rec = get(t, NewHandler(Options{TLSMode: "acme", Checks: []Check{ok(), fail()}}), "/readyz")
	if rec.Code != 503 {
		t.Fatal(rec.Code)
	}
	var body struct {
		Status string
		Checks map[string]struct{ Status, Error string }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Status != "unavailable" || body.Checks["b"].Status != "fail" || body.Checks["a"].Status != "ok" {
		t.Fatalf("%+v", body)
	}
}

func TestMetaAndNotFound(t *testing.T) {
	h := NewHandler(Options{TLSMode: "http"})
	var m map[string]any
	rec := get(t, h, "/api/v1/meta")
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil || m["insecure_transport"] != true || m["tls_mode"] != "http" {
		t.Fatalf("%v %v", m, err)
	}
	rec = get(t, h, "/api/v1/nothing")
	if rec.Code != 404 || rec.Header().Get("Content-Type") == "" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var e map[string]any
	if json.Unmarshal(rec.Body.Bytes(), &e) != nil || e["code"] != "not_found" || rec.Header().Get("Content-Type") != "application/problem+json" {
		t.Fatalf("not JSON 404: %s", rec.Body)
	}
}

func TestSecurityHeaders(t *testing.T) {
	rec := get(t, NewHandler(Options{TLSMode: "http"}), "/healthz")
	if rec.Header().Get("Strict-Transport-Security") != "" {
		t.Error("HSTS must not be set in http mode")
	}
	for k, v := range map[string]string{"X-Content-Type-Options": "nosniff", "Referrer-Policy": "strict-origin-when-cross-origin"} {
		if rec.Header().Get(k) != v {
			t.Errorf("%s = %q", k, rec.Header().Get(k))
		}
	}
	csp := rec.Header().Get("Content-Security-Policy")
	if csp == "" || !contains(csp, "default-src 'self'") || !contains(csp, "frame-ancestors 'none'") {
		t.Errorf("csp = %q", csp)
	}
	if get(t, NewHandler(Options{TLSMode: "acme"}), "/healthz").Header().Get("Strict-Transport-Security") == "" {
		t.Error("HSTS expected in acme mode")
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestDataWritableCheck(t *testing.T) {
	if err := DataWritableCheck(t.TempDir()).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := DataWritableCheck("/nonexistent-dir-xyz").Run(context.Background()); err == nil {
		t.Fatal("want error")
	}
}
