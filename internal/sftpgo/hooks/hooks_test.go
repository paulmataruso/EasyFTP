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

func call(h http.Handler, method, path, secret, body string) int {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if secret != "" {
		req.Header.Set(SecretHeader, secret)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code
}

func TestSecretRequired(t *testing.T) {
	h := NewHandler("s3cret-value", slog.New(slog.NewTextHandler(io.Discard, nil)))
	for _, p := range []string{"auth", "action", "connect", "disconnect", "provider"} {
		path := "/internal/sftpgo/" + p
		if c := call(h, "POST", path, "", "{}"); c != 401 {
			t.Errorf("%s missing secret: %d", p, c)
		}
		if c := call(h, "POST", path, "wrong", "{}"); c != 401 {
			t.Errorf("%s wrong secret: %d", p, c)
		}
	}
}

func TestUnconfiguredHooksFailClosed(t *testing.T) {
	h := NewHandler("s3cret-value", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if c := call(h, "POST", "/internal/sftpgo/auth", "s3cret-value", `{"username":"alice","password":"x"}`); c != 403 {
		t.Errorf("auth: %d", c)
	}
	if c := call(h, "POST", "/internal/sftpgo/auth", "s3cret-value", `not json`); c != 403 {
		t.Errorf("auth bad body: %d", c)
	}
	// Without capture dependencies every hook fails closed (never a 200).
	for p, want := range map[string]int{"action": 400, "connect": 403, "disconnect": 503} {
		if c := call(h, "POST", "/internal/sftpgo/"+p, "s3cret-value", "{}"); c != want {
			t.Errorf("%s: %d, want %d", p, c, want)
		}
	}
	if c := call(h, "POST", "/internal/sftpgo/action", "s3cret-value", `{"action":"upload","username":"a"}`); c != 503 {
		t.Errorf("unconfigured upload action: %d", c)
	}
	if c := call(h, "POST", "/internal/sftpgo/action", "s3cret-value", `{"action":"pre-upload","username":"a"}`); c != 403 {
		t.Errorf("unconfigured pre-upload: %d", c)
	}
	for p, want := range map[string]int{"connect": 403, "disconnect": 503} {
		if c := call(h, "GET", "/internal/sftpgo/"+p, "s3cret-value", ""); c != want {
			t.Errorf("GET %s: %d", p, c)
		}
		if c := call(h, "GET", "/internal/sftpgo/"+p, "", ""); c != 401 {
			t.Errorf("GET %s without secret: %d", p, c)
		}
	}
	if c := call(h, "GET", "/internal/healthz", "", ""); c != 200 {
		t.Errorf("healthz: %d", c)
	}
}

func TestEmptyConfiguredSecretNeverMatches(t *testing.T) {
	h := NewHandler("", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if c := call(h, "POST", "/internal/sftpgo/connect", "", "{}"); c != 401 {
		t.Errorf("%d", c)
	}
}
