// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"regexp"
	"strings"
	"testing"

	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
)

// forgetfulAPI has handlers that skip authorization (or do it right).
type forgetfulAPI struct{ *Server }

// GetAbout is public in the spec but never calls Public: the guard must catch it.
func (a forgetfulAPI) GetAbout(context.Context, gen.GetAboutRequestObject) (gen.GetAboutResponseObject, error) {
	return gen.GetAbout200JSONResponse{}, nil
}

// GetBranding is public and does it right.
func (a forgetfulAPI) GetBranding(ctx context.Context, _ gen.GetBrandingRequestObject) (gen.GetBrandingResponseObject, error) {
	Public(ctx)
	return nil, &ProblemError{Status: 418, Code: "teapot"}
}

// ListClients needs a capability but forgets the check.
func (a forgetfulAPI) ListClients(context.Context, gen.ListClientsRequestObject) (gen.ListClientsResponseObject, error) {
	return gen.ListClients200JSONResponse{}, nil
}

// ListProjects is still a stub here: 501 is exempt from the guard.
func (a forgetfulAPI) ListProjects(context.Context, gen.ListProjectsRequestObject) (gen.ListProjectsResponseObject, error) {
	return nil, gen.ErrNotImplemented
}

func TestGuardCatchesHandlerThatForgetsAuthz(t *testing.T) {
	e := newEnv(t, "http")
	e.createUser(userSpec{username: "admin", password: strongPW})
	e.h = NewHandler(Options{TLSMode: "http", API: forgetfulAPI{e.app.API}, Middlewares: e.app.Middlewares, StrictMiddlewares: e.app.StrictMiddlewares})
	c := e.client()

	expect(t, c.do("GET", "/about", nil), 500, "authz_not_enforced")
	expect(t, c.do("GET", "/branding", nil), 418, "teapot") // decision recorded: not a guard failure

	// unauthenticated callers never reach a non-public handler
	expect(t, c.do("GET", "/admin/clients", nil), 401, "unauthenticated")
	expect(t, c.login("admin", strongPW), 200, "")
	expect(t, c.do("GET", "/admin/clients", nil), 500, "authz_not_enforced")
	// 501 stubs are exempt
	expect(t, c.do("GET", "/admin/projects", nil), 501, "not_implemented")
}

func TestGuardLogOnlyWhenNotEnforced(t *testing.T) {
	e := newEnv(t, "http", func(d *Deps, _ *Options) { d.GuardEnforce = false })
	e.h = NewHandler(Options{TLSMode: "http", API: forgetfulAPI{e.app.API}, Middlewares: e.app.Middlewares, StrictMiddlewares: e.app.StrictMiddlewares})
	expect(t, e.client().do("GET", "/about", nil), 200, "")
}

var specPathParam = regexp.MustCompile(`\{[^}]+\}`)

// TestGuardEveryOperation sends every spec operation through the real stack as
// the portal admin. Whatever is implemented must record an authorization
// decision (never authz_not_enforced); everything else must be a 501 stub.
func TestGuardEveryOperation(t *testing.T) {
	e := newEnv(t, "http")
	e.createUser(userSpec{username: "admin", password: strongPW})
	signedIn := e.client()
	expect(t, signedIn.login("admin", strongPW), 200, "")
	anon := e.client()
	anon.ip = "192.0.2.200"

	implemented := 0
	for _, op := range gen.OpsMeta {
		path := specPathParam.ReplaceAllString(op.Path, ids.String(ids.NewUUID()))
		for name, c := range map[string]*client{"signed-in": signedIn, "anonymous": anon} {
			var body any
			if op.Mutating() {
				body = "{}"
			}
			if strings.Contains(op.Path, "branding") && op.Mutating() {
				body = nil
			}
			rec := c.do(op.Method, path, body)
			if rec.Code >= 500 && rec.Code != 501 && rec.Code != 503 {
				t.Errorf("%s %s as %s: %d %s", op.Method, op.Path, name, rec.Code, rec.Body)
			}
			if rec.Code != 501 && name == "signed-in" {
				implemented++
			}
		}
		// the strict guard must never be bypassed: signed-out access to a
		// non-public operation is 401 (or 501 for stubs of public operations)
		if !opIsPublic(op) {
			rec := anon.do(op.Method, path, "{}")
			if rec.Code != 401 && rec.Code != 400 && rec.Code != 415 && rec.Code != 403 {
				t.Errorf("%s %s anonymous: %d, want 401", op.Method, op.Path, rec.Code)
			}
		}
	}
	if implemented < 10 {
		t.Fatalf("only %d operations answered by handlers", implemented)
	}
}

func TestClientIPTrustsForwardedForOnlyFromProxies(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("172.18.0.0/16")}
	mk := func(remote string, xff ...string) *http.Request {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = remote
		for _, v := range xff {
			r.Header.Add("X-Forwarded-For", v)
		}
		return r
	}
	for _, tc := range []struct {
		name string
		r    *http.Request
		want string
	}{
		{"direct, header ignored", mk("203.0.113.9:1", "1.2.3.4"), "203.0.113.9"},
		{"via proxy", mk("172.18.0.5:1", "198.51.100.7"), "198.51.100.7"},
		{"spoofed left entry ignored", mk("172.18.0.5:1", "6.6.6.6, 198.51.100.7"), "198.51.100.7"},
		{"chained proxies", mk("172.18.0.5:1", "198.51.100.7", "172.18.0.9"), "198.51.100.7"},
		{"malformed chain", mk("172.18.0.5:1", "garbage"), "172.18.0.5"},
		{"no header", mk("172.18.0.5:1"), "172.18.0.5"},
	} {
		if got := ClientIP(tc.r, trusted); got.String() != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}
	if got := ClientIP(mk("172.18.0.5:1", "1.2.3.4"), nil); got.String() != "172.18.0.5" {
		t.Errorf("no trusted proxies: %s", got)
	}
}
