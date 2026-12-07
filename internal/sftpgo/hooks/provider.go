// SPDX-License-Identifier: AGPL-3.0-only

package hooks

import (
	"io"
	"net/http"
	"net/netip"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/audit/writer"
	"github.com/paulmataruso/easyftp/internal/platform/httpx"
	"github.com/paulmataruso/easyftp/internal/sftpgo/bootstrap"
)

// EventDrift is the audit event for a SFTPGo change not made by easyftp-svc.
const EventDrift = "security.sftpgo.drift_detected"

// provider handles POST /internal/sftpgo/provider (data_provider.actions). SFTPGo
// calls it after every add/update/delete of an admin, user, folder, API key...
// with the acting admin in `username` (spike Q13). Anything not done by the
// service identity (a person with REST/UI access, a leftover admin) is drift
// and is recorded; the drift job repairs from authz. Provider actions are not
// fired for external-auth user changes, so legitimate logins never land here.
// The call is async on SFTPGo's side, so a failure is only logged and retried
// by the periodic drift job; it answers 503 when the audit write fails.
func (h *handler) provider(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body) // the object JSON is never needed (and may hold hashes)
	q := r.URL.Query()
	actor := cleanText(q.Get("username"), 128)
	if actor == bootstrap.ServiceAdmin || expectedLoad(actor, q.Get("action"), q.Get("object_type"), q.Get("object_name")) {
		w.WriteHeader(http.StatusOK)
		return
	}
	if h.d.Audit == nil || h.d.DB == nil {
		httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "not configured"})
		return
	}
	var ip netip.Addr
	if a, err := netip.ParseAddr(q.Get("ip")); err == nil {
		ip = a.Unmap().WithZone("")
	}
	ev := writer.NewEvent(writer.WithRequest(r.Context(), writer.Request{
		ActorType: audit.ActorSystem, Source: "system", IP: ip, UserAgent: "sftpgo",
	}), EventDrift)
	objType, objName, action := cleanText(q.Get("object_type"), 32), cleanText(q.Get("object_name"), 128), cleanText(q.Get("action"), 16)
	// The catalogue allows only a free-form "detail" for this event; the object goes in the object fields.
	ev.ObjectType, ev.ObjectName = "sftpgo_"+objType, objName
	ev.Metadata = map[string]any{"detail": "SFTPGo " + objType + " " + action + " by SFTPGo actor " + `"` + actor + `"` +
		" (not " + bootstrap.ServiceAdmin + ")"}
	if err := h.record(r.Context(), ev); err != nil {
		h.log.Error("sftpgo provider hook: audit write failed", "err", err)
		httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "audit unavailable"})
		return
	}
	h.log.Warn("sftpgo configuration drift", "actor", actor, "action", q.Get("action"), "object_type", cleanText(q.Get("object_type"), 32))
	w.WriteHeader(http.StatusOK)
}

// systemActor is the actor SFTPGo reports for changes it makes itself, such as
// the startup load of bootstrap.json (verified on v2.7.6). It cannot be set
// through the REST API.
const systemActor = "__system__"

// expectedLoad reports whether the event is the startup load of the service
// identity: adding the easyftp-svc admin and its API key (the key's name in the
// event is its random id, so any api_key add by SFTPGo itself is accepted). Any
// other admin, or any update or delete, stays drift.
func expectedLoad(actor, action, objType, objName string) bool {
	if actor != systemActor || action != "add" {
		return false
	}
	return objType == "api_key" || (objType == "admin" && objName == bootstrap.ServiceAdmin)
}
