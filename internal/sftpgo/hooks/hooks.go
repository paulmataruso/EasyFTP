// Package hooks is the listener SFTPGo calls for external auth, actions and
// connection events (port 8081, never routed by Caddy).
package hooks

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"

	"github.com/paulmataruso/easyftp/internal/platform/httpx"
)

// SecretHeader carries the shared secret on every hook call.
const SecretHeader = "X-EasyFTP-Hook-Secret"

const maxBody = 1 << 20

// NewHandler builds the hook router. Every /internal/sftpgo/* route requires
// the shared secret. Phase 3 stubs: auth always denies, the rest accept.
func NewHandler(secret string, log *slog.Logger) http.Handler {
	want := sha256.Sum256([]byte(secret))
	authed := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			got := sha256.Sum256([]byte(r.Header.Get(SecretHeader)))
			// Hashing first makes the compare length-independent.
			if secret == "" || subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
				log.Warn("hook call rejected", "path", r.URL.Path, "remote", r.RemoteAddr)
				httpx.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, maxBody)
			next(w, r)
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /internal/healthz", func(w http.ResponseWriter, _ *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("POST /internal/sftpgo/auth", authed(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Username string `json:"username"`
			Protocol string `json:"protocol"`
		}
		// A malformed body still gets denied; only the username is logged.
		_ = json.NewDecoder(r.Body).Decode(&req)
		log.Info("sftpgo auth denied (phase 3 stub)", "username", req.Username, "protocol", req.Protocol)
		httpx.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "authentication_not_available"})
	}))
	mux.HandleFunc("POST /internal/sftpgo/action", authed(stub("action", log)))
	// SFTPGo calls the connection hooks with GET (query parameters, no body);
	// POST is accepted too so the contract's documented method also works.
	for _, name := range []string{"connect", "disconnect"} {
		h := authed(stub(name, log))
		mux.HandleFunc("GET /internal/sftpgo/"+name, h)
		mux.HandleFunc("POST /internal/sftpgo/"+name, h)
	}
	return mux
}

// stub acknowledges a hook without acting on it (Phase 3).
func stub(name string, log *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		log.Info("sftpgo hook received", "hook", name, "method", r.Method)
		w.WriteHeader(http.StatusOK)
	}
}
