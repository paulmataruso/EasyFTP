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
	for _, p := range []string{"auth", "action", "connect", "disconnect"} {
		path := "/internal/sftpgo/" + p
		if c := call(h, "POST", path, "", "{}"); c != 401 {
			t.Errorf("%s missing secret: %d", p, c)
		}
		if c := call(h, "POST", path, "wrong", "{}"); c != 401 {
			t.Errorf("%s wrong secret: %d", p, c)
		}
	}
}

func TestStubs(t *testing.T) {
	h := NewHandler("s3cret-value", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if c := call(h, "POST", "/internal/sftpgo/auth", "s3cret-value", `{"username":"alice","password":"x"}`); c != 403 {
		t.Errorf("auth: %d", c)
	}
	if c := call(h, "POST", "/internal/sftpgo/auth", "s3cret-value", `not json`); c != 403 {
		t.Errorf("auth bad body: %d", c)
	}
	for _, p := range []string{"action", "connect", "disconnect"} {
		if c := call(h, "POST", "/internal/sftpgo/"+p, "s3cret-value", "{}"); c != 200 {
			t.Errorf("%s: %d", p, c)
		}
	}
	for _, p := range []string{"connect", "disconnect"} {
		if c := call(h, "GET", "/internal/sftpgo/"+p, "s3cret-value", ""); c != 200 {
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
