package hooks

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/paulmataruso/easyftp/internal/audit/killswitch"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/platform/httpx"
	"github.com/paulmataruso/easyftp/internal/sftpgo/capture"
)

// Authorizer is the fresh permission check (authz.Authorizer). The pre-hooks
// call it on every operation, so SFTPGo's 300 s cached user can never outlive
// a revoked permission.
type Authorizer interface {
	Effective(ctx context.Context, userID, projectID, path string, now time.Time) (authz.Decision, error)
}

// ScanGate decides whether a file may be downloaded over a protocol while
// hold-until-scanned is on (decision D9). A false answer or an error denies.
type ScanGate interface {
	Allowed(ctx context.Context, projectID, path string) (bool, error)
}

// permissiveGate is the default until the storage module provides the real gate.
type permissiveGate struct{}

func (permissiveGate) Allowed(context.Context, string, string) (bool, error) { return true, nil }

// PermissiveScanGate allows every download. It is the placeholder gate.
func PermissiveScanGate() ScanGate { return permissiveGate{} }

type killAllow struct{ k KillSwitch }

func (a killAllow) State() killswitch.State {
	if a.k.Allow() {
		return killswitch.State{Level: killswitch.Healthy}
	}
	return killswitch.State{Level: killswitch.Tripped, Reason: "kill switch"}
}

// gate returns the kill switch to consult. With none configured the pre-hooks
// fail closed.
func (h *handler) gate() killswitch.Checker {
	switch {
	case h.d.Kill != nil:
		return h.d.Kill
	case h.d.KillSwitch != nil:
		return killAllow{h.d.KillSwitch}
	}
	return nil
}

func isPre(action string) bool {
	return action == capture.ActPreUpload || action == capture.ActPreDownload || action == capture.ActPreDelete
}

// action is the SFTPGo action hook. pre-upload, pre-download and pre-delete
// can deny (fail closed); the other actions are recorded synchronously, and a
// failure to record answers 503 so SFTPGo retries (every handler is idempotent)
// while the log witness backfills anything that is still missing.
func (h *handler) action(w http.ResponseWriter, r *http.Request) {
	pre := false
	defer func() {
		if rec := recover(); rec != nil {
			h.log.Error("sftpgo action hook panic", "panic", rec)
			code := http.StatusServiceUnavailable
			if pre {
				code = http.StatusForbidden
			}
			httpx.WriteJSON(w, code, map[string]string{"error": "internal"})
		}
	}()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		httpx.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "bad request"})
		return
	}
	op, err := capture.ParseHook(body)
	if err != nil || op.Action == "" {
		httpx.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "bad payload"})
		return
	}
	pre = isPre(op.Action)
	if pre {
		code := h.preCheck(r.Context(), op)
		if code != http.StatusOK {
			httpx.WriteJSON(w, code, map[string]string{"error": "denied"})
			return
		}
		w.WriteHeader(http.StatusOK)
		return
	}
	if h.d.Capture == nil {
		h.log.Error("sftpgo action hook: capture not configured", "action", op.Action)
		httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "not configured"})
		return
	}
	if _, err := h.d.Capture.Record(r.Context(), op, false, nil); err != nil {
		h.log.Error("sftpgo action hook: audit write failed", "action", op.Action, "session", op.SessionID, "err", err)
		httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "audit unavailable"})
		return
	}
	w.WriteHeader(http.StatusOK)
}

// preCheck decides a pre-upload, pre-download or pre-delete. It returns 200 to
// allow, 403 for a deliberate denial, 503 when a dependency failed. Anything it
// cannot decide is a denial.
func (h *handler) preCheck(ctx context.Context, op capture.Op) int {
	k := h.gate()
	if k == nil || h.d.Capture == nil || h.d.Authz == nil {
		h.log.Error("sftpgo pre-hook denied: not configured", "action", op.Action)
		return http.StatusForbidden
	}
	if err := killswitch.Ready(k); err != nil {
		h.log.Warn("sftpgo pre-hook denied", "action", op.Action, "err", err)
		return http.StatusForbidden
	}
	t, err := h.d.Capture.Resolve(ctx, op)
	if err != nil {
		h.log.Error("sftpgo pre-hook: resolve failed", "action", op.Action, "err", err)
		return http.StatusServiceUnavailable
	}
	if t.User == nil || t.Proj == nil || t.Source == "" {
		h.deny(ctx, op, t, "unresolved_operation")
		return http.StatusForbidden
	}
	var need authz.PermSet
	switch op.Action {
	case capture.ActPreUpload:
		need = authz.PermUpload
	case capture.ActPreDownload:
		need = authz.PermDownload
	default:
		need = authz.PermDelete
	}
	d, err := h.d.Authz.Effective(ctx, t.User.ID, t.Proj.ID, t.Rel, time.Now())
	if err != nil {
		h.log.Error("sftpgo pre-hook: authz failed", "action", op.Action, "err", err)
		return http.StatusServiceUnavailable
	}
	if !d.Has(need) {
		h.deny(ctx, op, t, "permission_revoked")
		return http.StatusForbidden
	}
	if op.Action == capture.ActPreDownload {
		gate := h.d.Scan
		if gate == nil {
			gate = permissiveGate{}
		}
		ok, err := gate.Allowed(ctx, t.Proj.ID, t.Rel)
		if err != nil {
			h.log.Error("sftpgo pre-hook: scan gate failed", "err", err)
			return http.StatusServiceUnavailable
		}
		if !ok {
			h.deny(ctx, op, t, "not_scanned_clean")
			return http.StatusForbidden
		}
	}
	if op.Action == capture.ActPreDelete {
		return http.StatusOK // the delete action records the deletion
	}
	// Commit the "started" event before allowing the transfer: no event, no transfer.
	if _, err := h.d.Capture.Record(ctx, op, false, nil); err != nil {
		h.log.Error("sftpgo pre-hook denied: audit write failed", "action", op.Action, "err", err)
		return http.StatusServiceUnavailable
	}
	return http.StatusOK
}

func (h *handler) deny(ctx context.Context, op capture.Op, t capture.Target, reason string) {
	h.log.Info("sftpgo operation denied", "action", op.Action, "user", op.Username, "reason", reason)
	if err := h.d.Capture.RecordDenied(ctx, op, t, reason); err != nil {
		h.log.Error("sftpgo pre-hook: denial audit failed", "err", err) // still denied
	}
}

// session handles the connect and disconnect hooks (GET with query
// parameters: ip, protocol, and for disconnect username and
// connection_duration in milliseconds). They record the protocol session and
// cover logins SFTPGo validated from its auth cache.
func (h *handler) session(ended bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				h.log.Error("sftpgo session hook panic", "panic", rec)
				httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "internal"})
			}
		}()
		_, _ = io.Copy(io.Discard, r.Body)
		if !ended { // a new connection while the audit store is unhealthy is refused
			k := h.gate()
			if k == nil || killswitch.Ready(k) != nil {
				h.log.Warn("sftpgo connect denied: kill switch or not configured")
				httpx.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "denied"})
				return
			}
		}
		if h.d.Capture == nil {
			httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "not configured"})
			return
		}
		q := r.URL.Query()
		s := capture.Session{Ended: ended, Username: q.Get("username"), Protocol: q.Get("protocol"),
			IP: q.Get("ip"), At: time.Now().UTC()}
		if v := q.Get("connection_duration"); v != "" {
			if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 {
				s.DurationMS = n
			}
		}
		if err := h.d.Capture.RecordSession(r.Context(), s); err != nil {
			h.log.Error("sftpgo session hook: audit write failed", "ended", ended, "err", err)
			code := http.StatusServiceUnavailable
			if errors.Is(err, context.Canceled) {
				code = http.StatusRequestTimeout
			}
			httpx.WriteJSON(w, code, map[string]string{"error": "audit unavailable"})
			return
		}
		w.WriteHeader(http.StatusOK)
	}
}
