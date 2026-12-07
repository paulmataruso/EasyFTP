// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

// Public side of share links (Phase 7). No session: possession of the token
// is necessary but never sufficient. Every call re-validates the link, its
// project and the creator's CURRENT permissions (I6, T16) and answers the one
// 404 for unknown, revoked, expired, over-limit and out-of-scope links.
//
// The ef_share cookie (HttpOnly, SameSite=Lax, Secure except in http TLS mode,
// Path = /api/v1/public/shares/<token>, 30 minutes) is an HMAC-signed claim
// bound to the link, the password hash version and the verified email. A typed
// handler cannot see request cookies, so the integrator must add
// ShareCookieMiddleware to Options.Middlewares (any position after realIP).
// Without it protected links never read as unlocked (fail closed).

import (
	"archive/zip"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"mime"
	"net/http"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/auditlog"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/notify"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

const (
	// ShareCookieName is the unlock cookie.
	ShareCookieName  = "ef_share"
	sharesCookieTTL  = 30 * time.Minute
	sharesOTPTTL     = 10 * time.Minute
	sharesZipMaxFile = 20000
)

// ----------------------------------------------------------------- cookie

type sharesCookieKey struct{}

// ShareCookieMiddleware copies the ef_share cookie of requests under
// /public/shares/ into the request context (read by the share handlers and
// ShareUploadAuthorizer). Mount it in Options.Middlewares.
func ShareCookieMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/public/shares/") {
			if ck, err := r.Cookie(ShareCookieName); err == nil && ck.Value != "" {
				r = r.WithContext(WithShareCookie(r.Context(), ck.Value))
			}
		}
		next.ServeHTTP(w, r)
	})
}

// WithShareCookie hands a raw ef_share cookie value to the share handlers (for
// callers that do not use ShareCookieMiddleware, such as the tus handler).
func WithShareCookie(ctx context.Context, value string) context.Context {
	return context.WithValue(ctx, sharesCookieKey{}, value)
}

type sharesCookie struct {
	S string `json:"s"`           // share id
	E string `json:"e,omitempty"` // verified email
	P bool   `json:"p,omitempty"` // password accepted
	O bool   `json:"o,omitempty"` // email OTP verified
	X int64  `json:"x"`           // expiry, unix seconds
	F string `json:"f,omitempty"` // fingerprint of the password hash (a new password voids old cookies)
}

var (
	sharesFallbackOnce sync.Once
	sharesFallbackKey  []byte
)

func (c *core) sharesKey() []byte {
	if c.d.CSRF != nil && len(c.d.CSRF.Key) >= 32 {
		m := hmac.New(sha256.New, c.d.CSRF.Key)
		m.Write([]byte("easyftp-share-cookie-v1"))
		return m.Sum(nil)
	}
	sharesFallbackOnce.Do(func() {
		sharesFallbackKey = make([]byte, 32)
		_, _ = rand.Read(sharesFallbackKey)
	})
	return sharesFallbackKey
}

func sharesFingerprint(pwHash pgtype.Text) string {
	if !pwHash.Valid {
		return ""
	}
	h := sha256.Sum256([]byte("pw\x00" + pwHash.String))
	return hex.EncodeToString(h[:6])
}

func (c *core) sharesSign(ck sharesCookie) string {
	b, _ := json.Marshal(ck)
	m := hmac.New(sha256.New, c.sharesKey())
	m.Write(b)
	return base64.RawURLEncoding.EncodeToString(b) + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// sharesParse verifies a cookie for this link; ok is false for anything
// forged, expired, for another link, or from before a password change.
func (c *core) sharesParse(raw string, v sharesView) (sharesCookie, bool) {
	var ck sharesCookie
	body, sig, found := strings.Cut(raw, ".")
	if !found {
		return ck, false
	}
	b, err1 := base64.RawURLEncoding.DecodeString(body)
	got, err2 := base64.RawURLEncoding.DecodeString(sig)
	if err1 != nil || err2 != nil {
		return ck, false
	}
	m := hmac.New(sha256.New, c.sharesKey())
	m.Write(b)
	if !hmac.Equal(m.Sum(nil), got) || json.Unmarshal(b, &ck) != nil {
		return sharesCookie{}, false
	}
	if ck.S != ids.String(v.ID) || c.now().Unix() >= ck.X || ck.F != sharesFingerprint(v.PasswordHash) {
		return sharesCookie{}, false
	}
	return ck, true
}

func (c *core) sharesHTTPCookie(token string, ck sharesCookie) *http.Cookie {
	exp := time.Unix(ck.X, 0)
	return &http.Cookie{Name: ShareCookieName, Value: c.sharesSign(ck), Path: "/api/v1/public/shares/" + token,
		Expires: exp, MaxAge: int(time.Until(exp).Seconds()), HttpOnly: true, Secure: c.cookies.Secure, SameSite: http.SameSiteLaxMode}
}

// setShareCookies sets the unlock cookie for the share's API path and a copy
// scoped to /uploads/, so a protected upload-request link can be used over tus
// (a cookie has one path). Both carry the same signed value, bound to the share
// and its password fingerprint; unlocking another link replaces the /uploads/
// copy, which only means re-entering that link's password.
func setShareCookies(w http.ResponseWriter, ck *http.Cookie) {
	http.SetCookie(w, ck)
	up := *ck
	up.Path = "/uploads/"
	http.SetCookie(w, &up)
}

type sharesUnlockResp struct {
	gen.UnlockShare200JSONResponse
	ck *http.Cookie
}

func (r sharesUnlockResp) VisitUnlockShareResponse(w http.ResponseWriter) error {
	setShareCookies(w, r.ck)
	return r.UnlockShare200JSONResponse.VisitUnlockShareResponse(w)
}

type sharesVerifyResp struct {
	gen.VerifyShareOtp200JSONResponse
	ck *http.Cookie
}

func (r sharesVerifyResp) VisitVerifyShareOtpResponse(w http.ResponseWriter) error {
	setShareCookies(w, r.ck)
	return r.VerifyShareOtp200JSONResponse.VisitVerifyShareOtpResponse(w)
}

// ---------------------------------------------------------------- resolve

type sharesAccessCtx struct {
	v        sharesView
	token    string
	cookie   sharesCookie
	hasCk    bool
	unlocked bool
}

func (a *sharesAccessCtx) requiresPassword() bool { return a.v.PasswordHash.Valid }

func (a *sharesAccessCtx) computeUnlocked() {
	a.unlocked = (!a.v.PasswordHash.Valid || (a.hasCk && a.cookie.P)) && (!a.v.RequireEmailOtp || (a.hasCk && a.cookie.O))
}

// sharesUnknown audits a token that matches no link (rate limited per IP so
// guessing cannot flood the log) and answers the uniform 404.
func (s *Server) sharesUnknown(ctx context.Context) error {
	if ok, _ := s.denials.allow("shareunknown|"+clientIPFrom(ctx).String(), 10, time.Minute); ok {
		ev := auditlog.New(ctx, "security.access.denied", audit.OutcomeDenied, auditlog.Anonymous(""),
			auditlog.AtSource("share"), auditlog.Reason("unknown_share_token"), auditlog.Meta("rule", "share_token"))
		if err := auditlog.Standalone(ctx, s.d.DB, s.d.Audit, ev); err != nil {
			s.logger().Warn("share denial audit failed", "err", err)
		}
	}
	return errNotFound()
}

// sharesDeny audits a refused access to a known link and answers the uniform 404.
func (s *Server) sharesDeny(ctx context.Context, v sharesView, reason string) error {
	if ok, _ := s.denials.allow("sharedeny|"+ids.String(v.ID)+"|"+clientIPFrom(ctx).String(), 20, time.Minute); ok {
		ev := auditlog.New(ctx, "share.link.accessed", audit.OutcomeDenied, sharesObject(v),
			auditlog.Project(ids.String(v.ProjectID)), auditlog.Client(sharesClientOf(v)), sharesActor(ids.String(v.ID)), auditlog.Reason(reason))
		if err := auditlog.Standalone(ctx, s.d.DB, s.d.Audit, ev); err != nil {
			s.logger().Warn("share denial audit failed", "err", err)
		}
	}
	return errNotFound()
}

func shortHex(b []byte) string { return hex.EncodeToString(b[:6]) }

// sharesResolve is the single entry of every public operation.
func (s *Server) sharesResolve(ctx context.Context, token string) (*sharesAccessCtx, error) {
	Public(ctx)
	if err := s.publicLimit(ctx, "share", 300, time.Minute); err != nil {
		return nil, err
	}
	if len(token) < 20 || len(token) > 128 {
		return nil, s.sharesUnknown(ctx)
	}
	hash := sharesHashToken(token)
	if ok, retry := s.limits.allow("sharetok|"+shortHex(hash)+"|"+clientIPFrom(ctx).String(), 120, time.Minute); !ok {
		return nil, tooMany("rate_limited", retry)
	}
	rows, err := s.q.ListShareViews(ctx, sqlc.ListShareViewsParams{LockSeconds: sharesLockSeconds(), TokenHash: hash, Lim: 1})
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, s.sharesUnknown(ctx)
	}
	v := rows[0]
	switch {
	case v.RevokedAt.Valid:
		return nil, s.sharesDeny(ctx, v, "revoked")
	case v.IsExpired:
		return nil, s.sharesDeny(ctx, v, "expired")
	case v.MaxDownloads.Valid && v.DownloadCount >= v.MaxDownloads.Int32:
		return nil, s.sharesDeny(ctx, v, "download_limit")
	}
	why, err := s.sharesBlock(ctx, v)
	if err != nil {
		return nil, err
	}
	if why != "" {
		return nil, s.sharesDeny(ctx, v, why)
	}
	a := &sharesAccessCtx{v: v, token: token}
	if raw, _ := ctx.Value(sharesCookieKey{}).(string); raw != "" {
		a.cookie, a.hasCk = s.sharesParse(raw, v)
	}
	a.computeUnlocked()
	return a, nil
}

// sharesNeedDownload resolves a download link that is fully unlocked.
func (s *Server) sharesNeedDownload(ctx context.Context, token string) (*sharesAccessCtx, error) {
	a, err := s.sharesResolve(ctx, token)
	if err != nil {
		return nil, err
	}
	if a.v.Kind != "download" || !a.unlocked {
		return nil, errNotFound()
	}
	return a, nil
}

func (s *Server) sharesAccessedEvent(ctx context.Context, v sharesView, newValue map[string]any) *audit.Event {
	opts := []auditlog.Option{sharesObject(v), auditlog.Project(ids.String(v.ProjectID)), auditlog.Client(sharesClientOf(v)), sharesActor(ids.String(v.ID))}
	if newValue != nil {
		opts = append(opts, auditlog.NewValue(newValue))
	}
	return auditlog.New(ctx, "share.link.accessed", audit.OutcomeSuccess, opts...)
}

// ------------------------------------------------------------ public view

func (s *Server) sharesPublicView(ctx context.Context, a *sharesAccessCtx) (gen.PublicShare, error) {
	v := a.v
	by, company := v.CreatorName, s.companyName(ctx)
	ps := gen.PublicShare{Kind: gen.ShareKind(v.Kind), NodeKind: gen.NodeKind(v.NodeKind.String),
		RequiresPassword: v.PasswordHash.Valid, RequiresEmailOtp: v.RequireEmailOtp, Unlocked: a.unlocked,
		SharedBy: &by, CompanyName: &company}
	if v.IsLocked && v.PasswordHash.Valid {
		t := true
		ps.LockedOut = &t
	}
	if !a.unlocked {
		return ps, nil
	}
	ps.Name = v.NodeName.String
	ps.ExpiresAt = sharesTimePtr(v.ExpiresAt)
	if v.Kind == "upload_request" {
		if v.MaxUploadBytes.Valid {
			n := v.MaxUploadBytes.Int64
			ps.MaxUploadBytes = &n
		}
		return ps, nil
	}
	c, b, err := s.sharesTotals(ctx, v)
	if err != nil {
		return ps, err
	}
	n := int(c)
	ps.FileCount, ps.TotalBytes = &n, &b
	return ps, nil
}

// GetPublicShare implements GET /public/shares/{token}.
func (s *Server) GetPublicShare(ctx context.Context, req gen.GetPublicShareRequestObject) (gen.GetPublicShareResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	a, err := s.sharesResolve(ctx, req.Token)
	if err != nil {
		return nil, err
	}
	ps, err := s.sharesPublicView(ctx, a)
	if err != nil {
		return nil, mapErr(err)
	}
	err = s.tx(ctx, func(tx pgx.Tx) error {
		if err := store.Queries(tx).TouchShareAccess(ctx, a.v.ID); err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, s.sharesAccessedEvent(ctx, a.v, map[string]any{"unlocked": a.unlocked}))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.GetPublicShare200JSONResponse(ps), nil
}

// ----------------------------------------------------------------- unlock

// UnlockShare implements POST /public/shares/{token}/unlock.
func (s *Server) UnlockShare(ctx context.Context, req gen.UnlockShareRequestObject) (gen.UnlockShareResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	a, err := s.sharesResolve(ctx, req.Token)
	if err != nil {
		return nil, err
	}
	v := a.v
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	if !v.PasswordHash.Valid {
		return nil, validation("password", "not_required", "This link has no password")
	}
	if v.IsLocked {
		return nil, tooMany("share_locked", time.Until(v.LockedAt.Time.Add(sharesLockWindow)))
	}
	ip := clientIPFrom(ctx).String()
	if ok, retry := s.limits.allow("shareunlock|"+ids.String(v.ID)+"|"+ip, 20, 10*time.Minute); !ok {
		return nil, tooMany("rate_limited", retry)
	}
	ok, _, err := s.d.Hasher.Verify(ctx, req.Body.Password, v.PasswordHash.String)
	if err != nil {
		return nil, mapErr(err)
	}
	if !ok {
		locked := false
		err = s.tx(ctx, func(tx pgx.Tx) error {
			r, err := store.Queries(tx).RegisterSharePasswordFailure(ctx, sqlc.RegisterSharePasswordFailureParams{
				ID: v.ID, MaxAttempts: sharesMaxAttempts, LockSeconds: sharesLockSeconds()})
			if err != nil {
				return err
			}
			base := []auditlog.Option{sharesObject(v), auditlog.Project(ids.String(v.ProjectID)), auditlog.Client(sharesClientOf(v)),
				sharesActor(ids.String(v.ID)), auditlog.Meta("attempts", int(r.FailedPasswordAttempts)), auditlog.Meta("max_attempts", sharesMaxAttempts)}
			evs := []*audit.Event{auditlog.New(ctx, "share.password.failed", audit.OutcomeFailure, append(base, auditlog.Reason("wrong_password"))...)}
			if locked = r.LockedAt.Valid; locked {
				evs = append(evs, auditlog.New(ctx, "share.link.locked", audit.OutcomeDenied, append(base, auditlog.Reason("too_many_attempts"))...))
			}
			return s.writeAudit(ctx, tx, evs...)
		})
		if err != nil {
			return nil, mapErr(err)
		}
		if locked {
			return nil, tooMany("share_locked", sharesLockWindow)
		}
		return nil, validation("password", "invalid", "The password is not correct")
	}
	ck := sharesCookie{S: ids.String(v.ID), P: true, F: sharesFingerprint(v.PasswordHash), X: s.now().Add(sharesCookieTTL).Unix()}
	if a.hasCk {
		ck.E, ck.O = a.cookie.E, a.cookie.O
	}
	err = s.tx(ctx, func(tx pgx.Tx) error {
		if err := store.Queries(tx).ResetSharePasswordFailures(ctx, v.ID); err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, s.sharesAccessedEvent(ctx, v, map[string]any{"unlocked": true, "step": "password"}))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	a.cookie, a.hasCk = ck, true
	a.computeUnlocked()
	ps, err := s.sharesPublicView(ctx, a)
	if err != nil {
		return nil, mapErr(err)
	}
	return sharesUnlockResp{UnlockShare200JSONResponse: gen.UnlockShare200JSONResponse(ps), ck: s.sharesHTTPCookie(req.Token, ck)}, nil
}

// ------------------------------------------------------------------- OTP

func sharesOTPHash(shareID, email, code string) []byte {
	h := sha256.Sum256([]byte("easyftp-share-otp\x00" + shareID + "\x00" + strings.ToLower(email) + "\x00" + code))
	return h[:]
}

func sharesEmail(in string) (addr, domain string, ok bool) {
	addr = strings.ToLower(strings.TrimSpace(in))
	at := strings.LastIndexByte(addr, '@')
	if at < 1 || at == len(addr)-1 || len(addr) > 254 || strings.ContainsAny(addr, " \t\r\n<>,;\"") {
		return "", "", false
	}
	return addr, addr[at+1:], true
}

func sharesDomainAllowed(v sharesView, domain string) bool {
	if len(v.AllowedEmailDomains) == 0 {
		return true
	}
	for _, d := range v.AllowedEmailDomains {
		if strings.EqualFold(d, domain) {
			return true
		}
	}
	return false
}

var sharesAccepted = gen.RequestShareOtp202JSONResponse{Accepted: gen.True,
	Message: ptr("If the address may receive a code, it is on its way.")}

// RequestShareOtp implements POST /public/shares/{token}/otp. Always 202 for a valid link.
func (s *Server) RequestShareOtp(ctx context.Context, req gen.RequestShareOtpRequestObject) (gen.RequestShareOtpResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	a, err := s.sharesResolve(ctx, req.Token)
	if err != nil {
		return nil, err
	}
	v := a.v
	if !v.RequireEmailOtp {
		return nil, errNotFound()
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	if err := s.publicLimit(ctx, "shareotp", 10, 10*time.Minute); err != nil {
		return nil, err
	}
	email, domain, ok := sharesEmail(req.Body.Email)
	if !ok {
		return nil, validation("email", "invalid", "Enter a valid email address")
	}
	sid := ids.String(v.ID)
	// Past these limits the answer stays 202 and nothing is sent.
	if ok, _ := s.limits.allow("shareotp-addr|"+sid+"|"+email, 3, 10*time.Minute); !ok {
		return sharesAccepted, nil
	}
	if ok, _ := s.limits.allow("shareotp-link|"+sid, 30, time.Hour); !ok {
		return sharesAccepted, nil
	}
	base := []auditlog.Option{sharesObject(v), auditlog.Project(ids.String(v.ProjectID)), auditlog.Client(sharesClientOf(v)),
		sharesActor(sid), auditlog.Meta("email_domain", domain)}
	if !sharesDomainAllowed(v, domain) {
		ev := auditlog.New(ctx, "share.email_otp.failed", audit.OutcomeDenied, append(base, auditlog.Reason("domain_not_allowed"))...)
		if err := auditlog.Standalone(ctx, s.d.DB, s.d.Audit, ev); err != nil {
			return nil, mapErr(err)
		}
		return sharesAccepted, nil
	}
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return nil, err
	}
	code := fmt.Sprintf("%06d", n.Int64())
	err = s.tx(ctx, func(tx pgx.Tx) error {
		if err := store.Queries(tx).InsertShareOtp(ctx, sqlc.InsertShareOtpParams{ID: ids.NewUUID(),
			TokenHash: sharesOTPHash(sid, email, code), ExpiresAt: pgtype.Timestamptz{Time: s.now().Add(sharesOTPTTL), Valid: true}}); err != nil {
			return err
		}
		if err := notify.ShareEmailOTP(ctx, tx, email, sharesLabel(v), code, int(sharesOTPTTL/time.Minute)); err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "share.email_otp.sent", audit.OutcomeSuccess, base...))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return sharesAccepted, nil
}

// VerifyShareOtp implements POST /public/shares/{token}/otp/verify.
func (s *Server) VerifyShareOtp(ctx context.Context, req gen.VerifyShareOtpRequestObject) (gen.VerifyShareOtpResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	a, err := s.sharesResolve(ctx, req.Token)
	if err != nil {
		return nil, err
	}
	v := a.v
	if !v.RequireEmailOtp {
		return nil, errNotFound()
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	sid := ids.String(v.ID)
	ip := clientIPFrom(ctx).String()
	email, domain, ok := sharesEmail(req.Body.Email)
	if !ok {
		return nil, validation("email", "invalid", "Enter a valid email address")
	}
	if ok, retry := s.limits.allow("shareotpv-addr|"+sid+"|"+email, 5, 10*time.Minute); !ok {
		return nil, tooMany("rate_limited", retry)
	}
	if ok, retry := s.limits.allow("shareotpv-ip|"+sid+"|"+ip, 15, 10*time.Minute); !ok {
		return nil, tooMany("rate_limited", retry)
	}
	base := []auditlog.Option{sharesObject(v), auditlog.Project(ids.String(v.ProjectID)), auditlog.Client(sharesClientOf(v)),
		sharesActor(sid), auditlog.Meta("email_domain", domain)}
	code := strings.TrimSpace(req.Body.Code)
	good := sharesDomainAllowed(v, domain) && len(code) == 6
	if good {
		err = s.tx(ctx, func(tx pgx.Tx) error {
			n, err := store.Queries(tx).ConsumeShareOtp(ctx, sharesOTPHash(sid, email, code))
			if err != nil {
				return err
			}
			if good = n == 1; !good {
				return nil
			}
			return s.writeAudit(ctx, tx, auditlog.New(ctx, "share.email_otp.verified", audit.OutcomeSuccess,
				append(base, auditlog.NewValue(map[string]any{"email": email}))...))
		})
		if err != nil {
			return nil, mapErr(err)
		}
	}
	if !good {
		ev := auditlog.New(ctx, "share.email_otp.failed", audit.OutcomeFailure, append(base, auditlog.Reason("wrong_code"))...)
		if err := auditlog.Standalone(ctx, s.d.DB, s.d.Audit, ev); err != nil {
			return nil, mapErr(err)
		}
		return nil, validation("code", "invalid", "The code is not correct or has expired")
	}
	ck := sharesCookie{S: sid, E: email, O: true, F: sharesFingerprint(v.PasswordHash), X: s.now().Add(sharesCookieTTL).Unix()}
	if a.hasCk {
		ck.P = a.cookie.P
	}
	a.cookie, a.hasCk = ck, true
	a.computeUnlocked()
	ps, err := s.sharesPublicView(ctx, a)
	if err != nil {
		return nil, mapErr(err)
	}
	return sharesVerifyResp{VerifyShareOtp200JSONResponse: gen.VerifyShareOtp200JSONResponse(ps), ck: s.sharesHTTPCookie(req.Token, ck)}, nil
}

// ---------------------------------------------------------------- listing

func sharesInSubtree(root, n sqlc.AppFileNode) bool {
	return n.ProjectID == root.ProjectID &&
		(n.Path == root.Path || strings.HasPrefix(n.Path, strings.TrimRight(root.Path, "/")+"/"))
}

func (s *Server) sharesFilesOrUnavailable() (*files.Service, error) {
	if s.d.Ext.Files == nil {
		return nil, unavailable()
	}
	return s.d.Ext.Files, nil
}

func sharesPublicNode(n sqlc.AppFileNode, blocked *string) gen.PublicNode {
	pn := gen.PublicNode{Id: sharesUUID(n.ID), Name: n.Name, Kind: gen.NodeKind(n.Kind), ModifiedAt: n.ModifiedAt.Time, DownloadBlockedReason: blocked}
	if !n.ModifiedAt.Valid {
		pn.ModifiedAt = n.FsMtime.Time
	}
	if n.Kind == "file" {
		if n.SizeBytes.Valid {
			sz := n.SizeBytes.Int64
			pn.SizeBytes = &sz
		}
		if n.MimeType.Valid {
			m := n.MimeType.String
			pn.MimeType = &m
		}
	}
	return pn
}

func (s *Server) sharesBlockedReason(ctx context.Context, n sqlc.AppFileNode) (*string, error) {
	if n.Kind != "file" || s.d.Ext.Scan == nil {
		return nil, nil
	}
	dec, err := s.d.Ext.Scan.CheckNode(ctx, n)
	if err != nil || dec.Allowed {
		return nil, err
	}
	r := dec.Reason
	return &r, nil
}

// ListPublicShareNodes implements GET /public/shares/{token}/nodes.
func (s *Server) ListPublicShareNodes(ctx context.Context, req gen.ListPublicShareNodesRequestObject) (gen.ListPublicShareNodesResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	a, err := s.sharesNeedDownload(ctx, req.Token)
	if err != nil {
		return nil, err
	}
	fs, err := s.sharesFilesOrUnavailable()
	if err != nil {
		return nil, err
	}
	v := a.v
	root, err := s.q.GetNode(ctx, v.NodeID)
	if err != nil {
		return nil, s.sharesDeny(ctx, v, "node_missing")
	}
	if root.Kind == "file" {
		if req.Params.ParentId != nil {
			return nil, errNotFound()
		}
		blocked, err := s.sharesBlockedReason(ctx, root)
		if err != nil {
			return nil, err
		}
		return gen.ListPublicShareNodes200JSONResponse{Items: []gen.PublicNode{sharesPublicNode(root, blocked)},
			Breadcrumbs: []gen.NodeCrumb{{Id: sharesUUID(root.ID), Name: root.Name}}}, nil
	}
	parent := root
	if req.Params.ParentId != nil && root.ID.Bytes != [16]byte(*req.Params.ParentId) {
		p, err := s.q.GetNode(ctx, pgtype.UUID{Bytes: *req.Params.ParentId, Valid: true})
		if err != nil || p.Kind != "dir" || !sharesInSubtree(root, p) {
			return nil, s.sharesDeny(ctx, v, "out_of_scope")
		}
		parent = p
	}
	lp := files.ListParams{ProjectID: root.ProjectID, ParentID: parent.ID}
	if req.Params.Cursor != nil {
		lp.Cursor = *req.Params.Cursor
	}
	if req.Params.Limit != nil {
		lp.Limit = *req.Params.Limit
	}
	l, err := fs.List(ctx, lp)
	if err != nil {
		if files.Code(err) == files.CodeNotFound {
			return nil, errNotFound()
		}
		return nil, err
	}
	out := gen.PublicNodeListing{Items: make([]gen.PublicNode, 0, len(l.Items)), Breadcrumbs: []gen.NodeCrumb{}}
	for _, n := range l.Items {
		blocked, err := s.sharesBlockedReason(ctx, n)
		if err != nil {
			return nil, err
		}
		out.Items = append(out.Items, sharesPublicNode(n, blocked))
	}
	if l.NextCursor != "" {
		out.NextCursor = &l.NextCursor
	}
	anc, err := fs.Breadcrumbs(ctx, parent)
	if err != nil {
		return nil, err
	}
	for _, c := range anc {
		if sharesInSubtree(root, c) {
			out.Breadcrumbs = append(out.Breadcrumbs, gen.NodeCrumb{Id: sharesUUID(c.ID), Name: c.Name})
		}
	}
	out.Breadcrumbs = append(out.Breadcrumbs, gen.NodeCrumb{Id: sharesUUID(parent.ID), Name: parent.Name})
	return gen.ListPublicShareNodes200JSONResponse(out), nil
}

// -------------------------------------------------------------- downloads

func sharesFileOpt(n sqlc.AppFileNode, transfer string) auditlog.Option {
	return func(e *audit.Event) {
		e.ObjectType, e.ObjectID, e.ObjectName, e.ObjectPath, e.TransferID = "file", ids.String(n.ID), n.Name, n.Path, transfer
	}
}

func sharesDisposition(name string) string {
	return mime.FormatMediaType("attachment", map[string]string{"filename": name})
}

// sharesCounts reports whether a request counts as a download: ranged resumes
// do not count again.
func sharesCounts(rangeHdr string) bool {
	return rangeHdr == "" || strings.HasPrefix(rangeHdr, "bytes=0-")
}

var errSharesLimit = errors.New("share download limit reached")

type sharesCountWriter struct {
	http.ResponseWriter
	n int64
}

func (w *sharesCountWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	w.n += int64(n)
	return n, err
}

func (w *sharesCountWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

type sharesFileResp struct {
	f      *os.File
	node   sqlc.AppFileNode
	rng    string
	onDone func(sent int64)
}

func (r sharesFileResp) VisitDownloadPublicShareFileResponse(w http.ResponseWriter) error {
	defer r.f.Close()
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Disposition", sharesDisposition(r.node.Name))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "private, no-store")
	h.Set("Referrer-Policy", "no-referrer")
	cw := &sharesCountWriter{ResponseWriter: w}
	hr := &http.Request{Method: http.MethodGet, Header: http.Header{}}
	if r.rng != "" {
		hr.Header.Set("Range", r.rng)
	}
	http.ServeContent(cw, hr, "", r.node.FsMtime.Time, r.f)
	r.onDone(cw.n)
	return nil
}

// sharesDownloadSetup holds what both download operations share.
type sharesCreatorGate struct {
	snap authz.Snapshot
	now  time.Time
}

func (g sharesCreatorGate) canDownload(path string) bool {
	return authz.Evaluate(g.snap, path, g.now).Has(authz.PermDownload | authz.PermShare)
}

func (s *Server) sharesGate(ctx context.Context, v sharesView) (sharesCreatorGate, error) {
	snap, err := s.authz.a.Store.LoadSnapshot(ctx, ids.String(v.CreatedBy), ids.String(v.ProjectID))
	return sharesCreatorGate{snap: snap, now: s.now()}, err
}

// DownloadPublicShareFile implements GET /public/shares/{token}/files/{node_id}/content.
func (s *Server) DownloadPublicShareFile(ctx context.Context, req gen.DownloadPublicShareFileRequestObject) (gen.DownloadPublicShareFileResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	a, err := s.sharesNeedDownload(ctx, req.Token)
	if err != nil {
		return nil, err
	}
	fs, err := s.sharesFilesOrUnavailable()
	if err != nil {
		return nil, err
	}
	if s.d.Ext.Scan == nil {
		return nil, unavailable()
	}
	v := a.v
	root, err := s.q.GetNode(ctx, v.NodeID)
	if err != nil {
		return nil, s.sharesDeny(ctx, v, "node_missing")
	}
	node, err := s.q.GetNode(ctx, pgtype.UUID{Bytes: req.NodeId, Valid: true})
	if err != nil || node.Kind != "file" || !sharesInSubtree(root, node) {
		return nil, s.sharesDeny(ctx, v, "out_of_scope")
	}
	gate, err := s.sharesGate(ctx, v)
	if err != nil {
		return nil, err
	}
	if !gate.canDownload(node.Path) {
		return nil, s.sharesDeny(ctx, v, "creator_permission_lost")
	}
	cid, sid, tid := sharesClientOf(v), ids.String(v.ID), ids.New()
	dec, err := s.d.Ext.Scan.CheckNode(ctx, node)
	if err != nil {
		return nil, err
	}
	if !dec.Allowed {
		if cid != "" {
			ev := auditlog.New(ctx, "file.download.failed", audit.OutcomeDenied, sharesActor(sid), auditlog.Project(ids.String(v.ProjectID)),
				auditlog.Client(cid), sharesFileOpt(node, tid), auditlog.Reason("scan_"+dec.Reason))
			if err := auditlog.Standalone(ctx, s.d.DB, s.d.Audit, ev); err != nil {
				return nil, mapErr(err)
			}
		}
		return nil, &ProblemError{Status: http.StatusConflict, Code: "scan_hold"}
	}
	f, _, err := fs.OpenFile(ctx, node.ID)
	if err != nil {
		if files.Code(err) == files.CodeNotFound {
			return nil, s.sharesDeny(ctx, v, "file_missing")
		}
		return nil, err
	}
	rng := ""
	if req.Params.Range != nil {
		rng = *req.Params.Range
	}
	count := sharesCounts(rng)
	ip := clientIPFrom(ctx).String()
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		if count {
			if _, err := q.ClaimShareDownload(ctx, v.ID); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return errSharesLimit
				}
				return err
			}
		} else if err := q.TouchShareAccess(ctx, v.ID); err != nil {
			return err
		}
		evs := []*audit.Event{s.sharesAccessedEvent(ctx, v, map[string]any{"file": node.Name})}
		if cid != "" {
			evs = append(evs, auditlog.New(ctx, "file.download.started", audit.OutcomeSuccess, sharesActor(sid),
				auditlog.Project(ids.String(v.ProjectID)), auditlog.Client(cid), sharesFileOpt(node, tid)))
		}
		if err := s.writeAudit(ctx, tx, evs...); err != nil {
			return err
		}
		if count {
			return notify.ShareDownloaded(ctx, tx, notify.Share{ID: v.ID, CreatorID: v.CreatedBy, Label: sharesLabel(v),
				NotifyOnDownload: v.NotifyOnDownload, File: node.Name, EventID: tid}, ip)
		}
		return nil
	})
	if err != nil {
		_ = f.Close()
		if errors.Is(err, errSharesLimit) {
			return nil, s.sharesDeny(ctx, v, "download_limit")
		}
		return nil, mapErr(err)
	}
	dctx := context.WithoutCancel(ctx)
	return sharesFileResp{f: f, node: node, rng: rng, onDone: func(sent int64) {
		if cid == "" {
			return
		}
		out := audit.OutcomeSuccess
		if rng == "" && node.SizeBytes.Valid && sent < node.SizeBytes.Int64 {
			out = audit.OutcomePartial
		}
		ev := auditlog.New(dctx, "file.download.completed", out, sharesActor(sid), auditlog.Project(ids.String(v.ProjectID)),
			auditlog.Client(cid), sharesFileOpt(node, tid), auditlog.Meta("bytes_sent", sent))
		if err := auditlog.Standalone(dctx, s.d.DB, s.d.Audit, ev); err != nil {
			s.logger().Warn("share download completion audit failed", "err", err)
		}
	}}, nil
}

// ------------------------------------------------------------------- zip

type sharesZipItem struct {
	node sqlc.AppFileNode
	name string
}

type sharesZipResp struct {
	pr     *io.PipeReader
	name   string
	done   <-chan struct{}
	finish func()
}

func (r sharesZipResp) VisitDownloadPublicShareZipResponse(w http.ResponseWriter) error {
	h := w.Header()
	h.Set("Content-Type", "application/zip")
	h.Set("Content-Disposition", sharesDisposition(r.name))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "private, no-store")
	h.Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(http.StatusOK)
	_, err := io.Copy(w, r.pr)
	_ = r.pr.Close()
	<-r.done
	r.finish()
	return err
}

// sharesCollect expands the requested nodes (the whole link by default) into
// the files the creator may download and the scan gate releases.
func (s *Server) sharesCollect(ctx context.Context, v sharesView, root sqlc.AppFileNode, req []gen.Uuid) ([]sharesZipItem, error) {
	gate, err := s.sharesGate(ctx, v)
	if err != nil {
		return nil, err
	}
	base := path.Dir(root.Path)
	rel := func(p string) string { return strings.TrimPrefix(p, strings.TrimRight(base, "/")+"/") }
	var roots []sqlc.AppFileNode
	if len(req) == 0 {
		roots = []sqlc.AppFileNode{root}
	}
	for _, id := range req {
		n, err := s.q.GetNode(ctx, pgtype.UUID{Bytes: id, Valid: true})
		if err != nil || !sharesInSubtree(root, n) {
			return nil, errNotFound()
		}
		roots = append(roots, n)
	}
	var out []sharesZipItem
	seen := map[pgtype.UUID]bool{}
	add := func(n sqlc.AppFileNode) error {
		if seen[n.ID] || !gate.canDownload(n.Path) {
			return nil
		}
		seen[n.ID] = true
		if s.d.Ext.Scan != nil {
			dec, err := s.d.Ext.Scan.CheckNode(ctx, n)
			if err != nil {
				return err
			}
			if !dec.Allowed {
				return nil
			}
		}
		if len(out) >= sharesZipMaxFile {
			return validation("node_ids", "too_many", "Too many files for one archive")
		}
		out = append(out, sharesZipItem{node: n, name: rel(n.Path)})
		return nil
	}
	for _, r := range roots {
		if r.Kind == "file" {
			if err := add(r); err != nil {
				return nil, err
			}
			continue
		}
		after := ""
		for {
			rows, err := s.q.ListShareSubtreeFiles(ctx, sqlc.ListShareSubtreeFilesParams{ProjectID: r.ProjectID,
				Prefix: strings.TrimRight(r.Path, "/") + "/", AfterPath: after, Lim: 500})
			if err != nil {
				return nil, err
			}
			for _, n := range rows {
				if err := add(n); err != nil {
					return nil, err
				}
				after = n.Path
			}
			if len(rows) < 500 {
				break
			}
		}
	}
	return out, nil
}

// DownloadPublicShareZip implements POST /public/shares/{token}/downloads.
func (s *Server) DownloadPublicShareZip(ctx context.Context, req gen.DownloadPublicShareZipRequestObject) (gen.DownloadPublicShareZipResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	a, err := s.sharesNeedDownload(ctx, req.Token)
	if err != nil {
		return nil, err
	}
	fs, err := s.sharesFilesOrUnavailable()
	if err != nil {
		return nil, err
	}
	v := a.v
	root, err := s.q.GetNode(ctx, v.NodeID)
	if err != nil {
		return nil, s.sharesDeny(ctx, v, "node_missing")
	}
	var want []gen.Uuid
	if req.Body != nil && req.Body.NodeIds != nil {
		want = *req.Body.NodeIds
	}
	items, err := s.sharesCollect(ctx, v, root, want)
	if err != nil {
		var pe *ProblemError
		if errors.As(err, &pe) {
			return nil, err
		}
		return nil, mapErr(err)
	}
	if len(items) == 0 {
		return nil, s.sharesDeny(ctx, v, "nothing_downloadable")
	}
	sid, cid, corr := ids.String(v.ID), sharesClientOf(v), ids.New()
	ip := clientIPFrom(ctx).String()
	bulk := func(typ string, out audit.Outcome, opts ...auditlog.Option) *audit.Event {
		base := []auditlog.Option{sharesActor(sid), auditlog.Project(ids.String(v.ProjectID)), auditlog.Client(cid), sharesObject(v),
			auditlog.Correlation(corr), auditlog.Meta("items", len(items))}
		return auditlog.New(ctx, typ, out, append(base, opts...)...)
	}
	err = s.tx(ctx, func(tx pgx.Tx) error {
		if _, err := store.Queries(tx).ClaimShareDownload(ctx, v.ID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return errSharesLimit
			}
			return err
		}
		evs := []*audit.Event{s.sharesAccessedEvent(ctx, v, map[string]any{"file": fmt.Sprintf("%d files", len(items))})}
		if cid != "" {
			evs = append(evs, bulk("file.download.bulk.started", audit.OutcomeSuccess))
		}
		if err := s.writeAudit(ctx, tx, evs...); err != nil {
			return err
		}
		return notify.ShareDownloaded(ctx, tx, notify.Share{ID: v.ID, CreatorID: v.CreatedBy, Label: sharesLabel(v),
			NotifyOnDownload: v.NotifyOnDownload, File: fmt.Sprintf("%d files", len(items)), EventID: corr}, ip)
	})
	if err != nil {
		if errors.Is(err, errSharesLimit) {
			return nil, s.sharesDeny(ctx, v, "download_limit")
		}
		return nil, mapErr(err)
	}
	pr, pw := io.Pipe()
	done := make(chan struct{})
	var (
		sent, written int64
		failure       error
	)
	go func() {
		defer close(done)
		zw := zip.NewWriter(pw)
		for _, it := range items {
			f, _, err := fs.OpenFile(ctx, it.node.ID)
			if err != nil {
				continue // vanished since indexing: skip
			}
			hdr := &zip.FileHeader{Name: it.name, Method: zip.Deflate, Modified: it.node.FsMtime.Time}
			w, err := zw.CreateHeader(hdr)
			if err != nil {
				_ = f.Close()
				failure = err
				break
			}
			n, err := io.Copy(w, f)
			_ = f.Close()
			sent += n
			if err != nil {
				failure = err
				break
			}
			written++
		}
		if failure == nil {
			failure = zw.Close()
		}
		_ = pw.CloseWithError(failure)
	}()
	dctx := context.WithoutCancel(ctx)
	return sharesZipResp{pr: pr, name: root.Name + ".zip", done: done, finish: func() {
		if cid == "" {
			return
		}
		out := audit.OutcomeSuccess
		if failure != nil || int(written) < len(items) {
			out = audit.OutcomePartial
		}
		ev := bulk("file.download.bulk.completed", out, auditlog.Meta("bytes", sent))
		ev.OccurredAt = time.Now().UTC()
		if err := auditlog.Standalone(dctx, s.d.DB, s.d.Audit, ev); err != nil {
			s.logger().Warn("share zip completion audit failed", "err", err)
		}
	}}, nil
}

// ------------------------------------------------------- upload requests

// ShareUploadTarget is what the tus upload agent needs to accept a file
// through an upload-request link.
type ShareUploadTarget struct {
	ProjectID string
	// Path is the project-relative destination folder: the shared folder plus the relative path asked for.
	Path     string
	ShareID  string
	ClientID string
	// MaxUploadBytes is the link's per-file cap (0 = none).
	MaxUploadBytes int64
	// Actor attributes the upload (actor_type share_link, source share). Pass it to files.IngestParams.
	Actor files.Actor
	// Notify identifies the link for notify.UploadRequestReceived (call it in the ingest transaction).
	Notify notify.Share
}

// ShareUploadTarget validates an upload-request link (re-checking the creator's
// permission to upload at the shared folder, the switches, expiry and
// revocation, and that password or OTP protection was satisfied through the
// ef_share cookie in ctx, see WithShareCookie) and resolves rel, a path inside
// the shared folder ("" or "/" for the folder itself), to a project path.
// Every refusal is the uniform 404 ProblemError.
func (s *Server) ShareUploadTarget(ctx context.Context, shareToken, rel string) (ShareUploadTarget, error) {
	if s.core == nil {
		return ShareUploadTarget{}, gen.ErrNotImplemented
	}
	a, err := s.sharesResolve(ctx, shareToken)
	if err != nil {
		return ShareUploadTarget{}, err
	}
	v := a.v
	if v.Kind != "upload_request" || !a.unlocked {
		return ShareUploadTarget{}, errNotFound()
	}
	if strings.ContainsRune(rel, 0) || strings.Contains(rel, "\\") {
		return ShareUploadTarget{}, errNotFound()
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == ".." {
			return ShareUploadTarget{}, s.sharesDeny(ctx, v, "out_of_scope")
		}
	}
	full := strings.TrimRight(v.NodePath.String, "/")
	if c := path.Clean("/" + rel); c != "/" {
		full += c
	}
	sid := ids.String(v.ID)
	r := auditlog.FromContext(ctx)
	t := ShareUploadTarget{ProjectID: ids.String(v.ProjectID), Path: full, ShareID: sid, ClientID: sharesClientOf(v),
		Actor: files.Actor{Type: audit.ActorShareLink, Username: "share:" + sid, Role: "share", Source: "share",
			IP: clientIPFrom(ctx), UserAgent: r.UserAgent, RequestID: r.RequestID},
		Notify: notify.Share{ID: v.ID, CreatorID: v.CreatedBy, Label: sharesLabel(v)}}
	if v.MaxUploadBytes.Valid {
		t.MaxUploadBytes = v.MaxUploadBytes.Int64
	}
	return t, nil
}

// ShareUploadAuthorizer is the signature the tus upload agent calls: it
// authorizes an upload of a file at path (relative to the shared folder)
// through an upload-request link and returns the project and the actor to
// ingest as. Use ShareUploadTarget for the full destination path and limits.
func (s *Server) ShareUploadAuthorizer(ctx context.Context, shareToken, path string) (projectID string, actor files.Actor, err error) {
	t, err := s.ShareUploadTarget(ctx, shareToken, path)
	if err != nil {
		return "", files.Actor{}, err
	}
	return t.ProjectID, t.Actor, nil
}
