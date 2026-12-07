// SPDX-License-Identifier: AGPL-3.0-only

// Package hooks is the listener SFTPGo calls for external auth, actions and
// connection events (port 8081, never routed by Caddy).
package hooks

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"log/slog"
	"net/http"

	"github.com/paulmataruso/easyftp/internal/audit/killswitch"
	"github.com/paulmataruso/easyftp/internal/platform/httpx"
	"github.com/paulmataruso/easyftp/internal/sftpgo/capture"
)

// SecretHeader carries the shared secret on every hook call.
const SecretHeader = "X-EasyFTP-Hook-Secret"

const maxBody = 1 << 20

// Deps are the hook listener's dependencies. Auth needs Verifier, Accounts,
// Audit and DB; without them every login is denied (fail closed).
type Deps struct {
	Secret   string
	Log      *slog.Logger
	Verifier Verifier // shared credential check: *authn.Authenticator
	Accounts Accounts // *provision.Builder
	Audit    AuditWriter
	DB       Beginner // *pgxpool.Pool; audit events are written in their own tx
	// KillSwitch is optional; when it answers false every login is denied.
	KillSwitch KillSwitch
	// Cache is the T11 verified-credential cache (nil disables caching).
	Cache *CredCache
	// CacheTimeSeconds is filters.external_auth_cache_time; 0 means 300.
	CacheTimeSeconds int

	// Phase 5 protocol audit capture. Without Capture every pre-hook denies and
	// every action hook answers 503 (fail closed).
	Capture *capture.Recorder
	// Kill is the audit kill switch (*killswitch.Monitor). The pre-hooks and
	// the connect hook deny when it is tripped or absent.
	Kill killswitch.Checker
	// Authz re-checks the permission on every pre-upload/download/delete.
	Authz Authorizer
	// Scan is the hold-until-scanned gate for pre-download; nil allows all.
	Scan ScanGate
	// Floor enforces the global free-space floor in pre-upload (storage.md section 9);
	// nil skips the check.
	Floor DiskFloor
	// Index brings the file index in line after a successful protocol operation
	// (nil: the index only catches up with the periodic reconciler).
	Index IndexSyncer
}

// DiskFloor answers whether an upload of size bytes keeps free space above the
// configured floor (*diskfloor.Floor).
type DiskFloor interface {
	Check(ctx context.Context, size int64) (bool, error)
}

// IndexSyncer updates the file index after a protocol operation that the capture
// already audited. Implementations must not write audit events and must not fail the
// hook: errors are logged by the caller.
type IndexSyncer interface {
	// SyncPath indexes one file or folder (upload, mkdir) as the given user.
	SyncPath(ctx context.Context, projectID, path, userID, username, source string) error
	// SyncProject repairs the whole project index (rename, copy, delete, rmdir); it may
	// run in the background.
	SyncProject(projectID, userID, username, source string)
	// TrashPath moves a file to the project trash (pre-delete): SFTPGo then finds it gone
	// and skips its own, permanent, removal.
	TrashPath(ctx context.Context, projectID, path, userID, username, source string) error
}

type handler struct {
	d   Deps
	log *slog.Logger
}

// NewHandler builds a hook router with no auth dependencies: every login is
// denied. Kept for callers that only need the secret check and the stubs.
func NewHandler(secret string, log *slog.Logger) http.Handler {
	return New(Deps{Secret: secret, Log: log})
}

// New builds the hook router. Every /internal/sftpgo/* route requires the
// shared secret. auth is the real external-auth handler; action records file operations and
// the pre-* actions can deny; connect and disconnect record protocol sessions. SFTPGo calls connect and
// disconnect with GET; POST is accepted too.
func New(d Deps) http.Handler {
	log := d.Log
	if log == nil {
		log = slog.Default()
	}
	h := &handler{d: d, log: log}
	secret := d.Secret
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
	mux.HandleFunc("POST /internal/sftpgo/auth", authed(h.auth))
	mux.HandleFunc("POST /internal/sftpgo/action", authed(h.action))
	mux.HandleFunc("POST /internal/sftpgo/provider", authed(h.provider))
	for name, ended := range map[string]bool{"connect": false, "disconnect": true} {
		hh := authed(h.session(ended))
		mux.HandleFunc("GET /internal/sftpgo/"+name, hh)
		mux.HandleFunc("POST /internal/sftpgo/"+name, hh)
	}
	return mux
}
