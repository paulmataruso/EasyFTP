// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStubReturnsNotImplementedProblem(t *testing.T) {
	h := NewHandler(Options{TLSMode: "acme"})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/branding", nil))
	if rec.Code != http.StatusNotImplemented || rec.Header().Get("Content-Type") != "application/problem+json" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var p map[string]any
	if json.Unmarshal(rec.Body.Bytes(), &p) != nil || p["code"] != "not_implemented" || p["status"] != float64(501) {
		t.Fatalf("%s", rec.Body)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader("{")))
	if rec.Header().Get("Content-Type") != "application/problem+json" || rec.Code != http.StatusBadRequest {
		t.Fatalf("bad body: %d %s", rec.Code, rec.Body)
	}
}
