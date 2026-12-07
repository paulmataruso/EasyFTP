// SPDX-License-Identifier: AGPL-3.0-only

package hooks

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/audit/writer"
	"github.com/paulmataruso/easyftp/internal/authn"
	"github.com/paulmataruso/easyftp/internal/platform/httpx"
	"github.com/paulmataruso/easyftp/internal/sftpgo/provision"
	"github.com/paulmataruso/easyftp/internal/sftpgo/userdef"
)

// Verifier is the shared credential check (*authn.Authenticator).
type Verifier interface {
	Verify(ctx context.Context, username, password string, meta authn.Meta) (*authn.User, error)
}

// Accounts supplies the protocol view of a user (*provision.Builder).
type Accounts interface {
	ByUserID(ctx context.Context, userID string) (*provision.Account, error)
	Protocols(ctx context.Context) (provision.ProtocolSettings, error)
}

// AuditWriter writes one audit event inside tx. Implementations must abort tx
// on failure (internal/audit/writer.Write does).
type AuditWriter interface {
	Write(ctx context.Context, tx pgx.Tx, ev *audit.Event) error
}

// Beginner opens the transaction an audit event is written in (*pgxpool.Pool).
type Beginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// KillSwitch, when it answers false, denies every protocol login.
type KillSwitch interface{ Allow() bool }

// authRequest is SFTPGo's external-auth request. Public keys and
// keyboard-interactive are not used: those logins carry no password and are
// denied.
type authRequest struct {
	Username            string `json:"username"`
	Password            string `json:"password"`
	IP                  string `json:"ip"`
	Protocol            string `json:"protocol"`
	PublicKey           string `json:"public_key"`
	KeyboardInteractive string `json:"keyboard_interactive"`
	TLSCert             string `json:"tls_cert"`
}

// denyBody is the SFTPGo "no user" answer: any non-200 status already denies;
// the empty username makes a mistaken 200 deny as well.
var denyBody = map[string]string{"username": ""}

func (h *handler) auth(w http.ResponseWriter, r *http.Request) {
	deny := func() { httpx.WriteJSON(w, http.StatusForbidden, denyBody) }
	defer func() {
		if rec := recover(); rec != nil { // T28: never a 200 on a failure path
			h.log.Error("sftpgo auth hook panic", "panic", rec)
			deny()
		}
	}()
	if h.d.KillSwitch != nil && !h.d.KillSwitch.Allow() {
		h.log.Warn("sftpgo auth denied: kill switch")
		deny()
		return
	}
	if h.d.Verifier == nil || h.d.Accounts == nil || h.d.Audit == nil || h.d.DB == nil {
		h.log.Error("sftpgo auth denied: hook not configured")
		deny()
		return
	}
	var req authRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Username == "" || req.Password == "" ||
		req.PublicKey != "" || req.KeyboardInteractive != "" || req.TLSCert != "" {
		deny()
		return
	}
	ctx := r.Context()
	status, body := h.authenticate(ctx, &req)
	if status != http.StatusOK {
		deny()
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// authenticate runs the whole login decision. It returns 200 and the exact
// SFTPGo user JSON only when every check and the audit write succeeded.
func (h *handler) authenticate(ctx context.Context, req *authRequest) (int, []byte) {
	ip := parseIP(req.IP)
	gs, err := h.d.Accounts.Protocols(ctx)
	if err != nil {
		h.log.Error("sftpgo auth: protocol settings", "err", err)
		return http.StatusForbidden, nil
	}
	ch, ok := channelFor(req.Protocol, gs)
	if !ok {
		h.log.Warn("sftpgo auth denied: unsupported protocol", "protocol", req.Protocol)
		return http.StatusForbidden, nil
	}
	meta := authn.Meta{IP: ip.String(), UserAgent: "sftpgo", Channel: ch}
	if !ip.IsValid() {
		meta.IP = ""
	}
	uname := authn.NormalizeUsername(req.Username)

	var (
		userID, stamp string
		fromCache     bool
	)
	if uid, st, hit := h.d.Cache.Get(uname, req.Password); hit {
		userID, stamp, fromCache = uid, st, true
	}
	if !fromCache {
		// Single-flight: a burst of the same user's logins does one argon2id verify.
		var err error
		userID, stamp, err = h.d.Cache.Verify(ctx, req.Username, req.Password,
			func(ctx context.Context) (string, string, error) {
				u, err := h.d.Verifier.Verify(ctx, req.Username, req.Password, meta)
				if err != nil {
					return "", "", err
				}
				return u.ID, u.SecurityStamp, nil
			})
		if err != nil {
			h.auditFailure(ctx, req, ch, ip, err)
			return http.StatusForbidden, nil
		}
	}

	gen := h.d.Cache.Generation(userID)
	acct, err := h.d.Accounts.ByUserID(ctx, userID)
	if err != nil {
		h.log.Error("sftpgo auth: load account", "err", err)
		return http.StatusForbidden, nil
	}
	if fromCache && (acct.SecurityStamp != stamp || acct.RawStatus != "active") {
		h.d.Cache.Drop(uname, req.Password)
		return h.retryUncached(ctx, req)
	}
	reason := ""
	switch {
	case !acct.Active():
		reason = "suspended"
	case !acct.IPAllowed(req.IP):
		reason = "ip_rule"
	case !channelAllowed(acct.Input.Protocols, ch):
		reason = "protocol_denied"
	}
	if reason != "" {
		h.auditDenied(ctx, acct, req, ch, ip, reason)
		return http.StatusForbidden, nil
	}
	ch = refineChannel(ch, acct.Input.Protocols)

	in := acct.Input
	in.CacheTimeSeconds = h.d.CacheTimeSeconds
	body, _, err := userdef.ExternalAuthResponse(in)
	if err != nil {
		h.log.Error("sftpgo auth: compile", "user", acct.Username, "err", err)
		return http.StatusForbidden, nil
	}
	if h.d.Cache.Generation(userID) != gen { // an access change raced this compile
		h.log.Info("sftpgo auth denied: access changed during login", "user", acct.Username)
		return http.StatusForbidden, nil
	}

	ev := h.newEvent(ctx, "auth.login.succeeded", acct.UserID, acct.Username, acct.Kind, acct.ClientID, ch, ip)
	if err := h.record(ctx, ev); err != nil { // fail closed
		h.log.Error("sftpgo auth denied: audit write failed", "err", err)
		return http.StatusForbidden, nil
	}
	if !fromCache {
		h.d.Cache.Put(uname, req.Password, userID, stamp)
	}
	return http.StatusOK, body
}

// retryUncached handles a cache hit that no longer validates: do the full check.
func (h *handler) retryUncached(ctx context.Context, req *authRequest) (int, []byte) {
	h.log.Info("sftpgo auth: stale credential cache entry dropped")
	cp := *req
	// Bypass the cache by making the next lookup a miss (entry was dropped).
	return h.authenticate(ctx, &cp)
}

func (h *handler) newEvent(ctx context.Context, typ, userID, username, kind, clientID string, ch authn.Channel, ip netip.Addr) *audit.Event {
	rq := writer.Request{
		ActorType: audit.ActorAnonymous, ActorUsername: cleanText(username, 128), ActorKind: kind, ClientID: clientID,
		Source: audit.Source(ch), IP: ip, UserAgent: "sftpgo",
	}
	if userID != "" {
		rq.ActorType, rq.ActorUserID = audit.ActorUser, userID
	}
	ev := writer.NewEvent(writer.WithRequest(ctx, rq), typ)
	ev.Metadata = map[string]any{"protocol": string(ch)}
	return ev
}

func (h *handler) auditFailure(ctx context.Context, req *authRequest, ch authn.Channel, ip netip.Addr, err error) {
	reason, outcome := "internal_error", audit.OutcomeFailure
	userID := ""
	var le *authn.LoginError
	var lk *authn.LockedError
	switch {
	case errors.As(err, &lk):
		reason, outcome = "throttled", audit.OutcomeDenied
	case errors.As(err, &le):
		reason = string(le.Reason)
		userID = le.UserID
		switch le.Reason {
		case authn.ReasonSuspended, authn.ReasonProtocolDenied, authn.ReasonAdminLocked:
			outcome = audit.OutcomeDenied
		}
	case errors.Is(err, authn.ErrBusy):
		reason = "busy"
	}
	ev := h.newEvent(ctx, "auth.login.failed", userID, req.Username, "", "", ch, ip)
	ev.Outcome, ev.FailureReason = outcome, reason
	if rerr := h.record(ctx, ev); rerr != nil {
		h.log.Error("sftpgo auth: audit write failed for a denied login", "err", rerr)
	}
	h.log.Info("sftpgo login denied", "user", cleanText(req.Username, 64), "protocol", ch, "reason", reason)
}

func (h *handler) auditDenied(ctx context.Context, a *provision.Account, req *authRequest, ch authn.Channel, ip netip.Addr, reason string) {
	ev := h.newEvent(ctx, "auth.login.failed", a.UserID, a.Username, a.Kind, a.ClientID, ch, ip)
	ev.Outcome, ev.FailureReason = audit.OutcomeDenied, reason
	if err := h.record(ctx, ev); err != nil {
		h.log.Error("sftpgo auth: audit write failed for a denied login", "err", err)
	}
	h.log.Info("sftpgo login denied", "user", a.Username, "protocol", ch, "reason", reason)
}

// record writes ev in its own transaction and commits it.
func (h *handler) record(ctx context.Context, ev *audit.Event) error {
	tx, err := h.d.DB.Begin(ctx)
	if err != nil {
		return err
	}
	if err := h.d.Audit.Write(ctx, tx, ev); err != nil {
		_ = tx.Rollback(context.WithoutCancel(ctx))
		return err
	}
	return tx.Commit(ctx)
}

// channelFor maps SFTPGo's protocol name to the authn channel. SFTPGo reports
// FTP and FTPS both as "FTP". With plain FTP globally off (the default, D4)
// every FTP login is FTPS, so the stricter channel applies; with it on the
// channel is the permissive FTP one and the account's own protocol list (plus
// SFTPGo's per-user TLS requirement for FTPS-only users) decides.
func channelFor(protocol string, gs provision.ProtocolSettings) (authn.Channel, bool) {
	switch strings.ToUpper(protocol) {
	case "SSH", "SFTP", "SCP":
		return authn.ChannelSFTP, true
	case "DAV":
		return authn.ChannelWebDAV, true
	case "FTP":
		if gs.FTP {
			return authn.ChannelFTP, true
		}
		return authn.ChannelFTPS, true
	}
	return "", false // HTTP and anything else: never
}

// channelAllowed checks the effective protocol list (user AND client AND
// global enablement) against the channel.
func channelAllowed(protos []userdef.Protocol, ch authn.Channel) bool {
	has := func(want userdef.Protocol) bool {
		for _, p := range protos {
			if p == want {
				return true
			}
		}
		return false
	}
	switch ch {
	case authn.ChannelSFTP:
		return has(userdef.ProtoSFTP)
	case authn.ChannelWebDAV:
		return has(userdef.ProtoWebDAV)
	case authn.ChannelFTPS:
		return has(userdef.ProtoFTPS)
	case authn.ChannelFTP:
		return has(userdef.ProtoFTP) || has(userdef.ProtoFTPS)
	}
	return false
}

// refineChannel labels an ambiguous FTP login for the audit trail.
func refineChannel(ch authn.Channel, protos []userdef.Protocol) authn.Channel {
	if ch != authn.ChannelFTP {
		return ch
	}
	for _, p := range protos {
		if p == userdef.ProtoFTP {
			return authn.ChannelFTP
		}
	}
	return authn.ChannelFTPS
}

func parseIP(s string) netip.Addr {
	s = strings.TrimSpace(s)
	if a, err := netip.ParseAddr(s); err == nil {
		return a.WithZone("").Unmap()
	}
	if ap, err := netip.ParseAddrPort(s); err == nil {
		return ap.Addr().WithZone("").Unmap()
	}
	return netip.Addr{}
}

func cleanText(s string, max int) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.Map(func(r rune) rune {
		if r == 0 || r < 0x20 {
			return -1
		}
		return r
	}, s)
	for len(s) > max {
		_, n := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-n]
	}
	return s
}
