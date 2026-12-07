// SPDX-License-Identifier: AGPL-3.0-only

package logging

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"
)

func TestSecretsNeverAppear(t *testing.T) {
	const pw, tok, cookie, bearer, hook = "hunter2-pass", "tok-abc123xyz", "sess=deadbeefcafe", "Bearer eyJhbGciOi", "hook-secret-value"
	var buf bytes.Buffer
	log := New(&buf, slog.LevelDebug, hook)

	h := http.Header{}
	h.Set("Authorization", bearer)
	h.Set("Cookie", cookie)
	h.Set("X-EasyFTP-Hook-Secret", hook)
	h.Set("User-Agent", "curl/8")

	log.Info("login attempt", "username", "alice", "password", pw, "access_token", tok)
	log.Info("request", "headers", h, "Set-Cookie", cookie, "authorization", bearer)
	log.With("csrf_key", "csrfvalue123").Info("nested", slog.Group("auth", slog.String("password", pw), slog.String("api_key", tok)))
	log.Error("failed", "err", errors.New("dial with "+hook+" failed"))
	log.Warn("value leak in message " + hook)

	out := buf.String()
	for _, s := range []string{pw, tok, cookie, bearer, hook, "csrfvalue123"} {
		if strings.Contains(out, s) {
			t.Errorf("log output leaked %q:\n%s", s, out)
		}
	}
	for _, s := range []string{"alice", "curl/8", redacted} {
		if !strings.Contains(out, s) {
			t.Errorf("log output missing %q", s)
		}
	}
}

func TestParseLevel(t *testing.T) {
	if ParseLevel("debug") != slog.LevelDebug || ParseLevel("nonsense") != slog.LevelInfo {
		t.Fatal("level parsing")
	}
}
