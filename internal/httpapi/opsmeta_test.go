// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"

	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
)

var pathParam = regexp.MustCompile(`\{[^}]+\}`)

func TestOpsMetaComplete(t *testing.T) {
	if len(gen.OpsMeta) != 177 {
		t.Errorf("operations = %d, want 177", len(gen.OpsMeta))
	}
	for _, m := range gen.OpsMeta {
		if len(m.Authz) == 0 {
			t.Errorf("%s: missing x-authz", m.OperationID)
		}
		if m.Phase == 0 {
			t.Errorf("%s: missing x-phase", m.OperationID)
		}
		if m.Mutating() && len(m.Audit) == 0 && !m.AuditNone {
			t.Errorf("%s %s (%s): mutating operation without x-audit-event", m.Method, m.Path, m.OperationID)
		}
	}
}

// Every spec operation must be routed under /api/v1: none may fall through to
// the generic /api/ 404. Path parameters are filled with a placeholder.
func TestEveryOperationIsRouted(t *testing.T) {
	h := NewHandler(Options{TLSMode: "acme"})
	for _, m := range gen.OpsMeta {
		path := "/api/v1" + pathParam.ReplaceAllString(m.Path, "x")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(m.Method, path, nil))
		if rec.Code == http.StatusNotFound || rec.Code == http.StatusMethodNotAllowed {
			t.Errorf("%s %s (%s) not routed: %d %s", m.Method, path, m.OperationID, rec.Code, rec.Body)
		}
	}
}
