// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/auditlog"
	"github.com/paulmataruso/easyftp/internal/authn"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/mail"
	"github.com/paulmataruso/easyftp/internal/notify"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/authnstore"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// ------------------------------------------------------------------ helpers

func (c *core) authMeta(ctx context.Context) authn.Meta {
	r := auditlog.FromContext(ctx)
	ip := ""
	if r.IP.IsValid() {
		ip = r.IP.String()
	}
	return authn.Meta{IP: ip, UserAgent: r.UserAgent, Channel: authn.ChannelWeb}
}

// tx runs fn in a retried transaction (Pattern A: mutation and audit row).
func (c *core) tx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	return store.WithTx(ctx, c.d.DB, fn)
}

// writeAudit writes events in tx; any failure rolls the transaction back.
func (c *core) writeAudit(ctx context.Context, tx pgx.Tx, evs ...*audit.Event) error {
	return auditlog.Write(ctx, c.d.Audit, tx, evs...)
}

func actorOf(u *authn.User, clientID string) auditlog.Actor {
	return auditlog.Actor{UserID: u.ID, Username: u.Username, Kind: u.Kind, ClientID: clientID}
}

func (c *core) clientIDOf(ctx context.Context, userID string) string {
	id, err := ids.Parse(userID)
	if err != nil {
		return ""
	}
	u, err := c.q.GetUser(ctx, id)
	if err != nil || !u.ClientID.Valid {
		return ""
	}
	return ids.String(u.ClientID)
}

func validation(field, code, msg string) *ProblemError {
	return &ProblemError{Status: http.StatusBadRequest, Code: "validation_failed",
		Errors: []gen.FieldError{{Field: field, Code: code, Message: &msg}}}
}

func policyProblem(field string, vs []authn.Violation) *ProblemError {
	p := &ProblemError{Status: http.StatusBadRequest, Code: "validation_failed"}
	for _, v := range vs {
		msg := v.Message
		p.Errors = append(p.Errors, gen.FieldError{Field: field, Code: v.Code, Message: &msg})
	}
	return p
}

func tooMany(code string, d time.Duration) *ProblemError {
	secs := int(math.Ceil(d.Seconds()))
	if secs < 1 {
		secs = 1
	}
	return &ProblemError{Status: http.StatusTooManyRequests, Code: code, RetryAfterSeconds: secs}
}

// publicLimit applies the per-IP limiter shared by the public endpoints.
func (c *core) publicLimit(ctx context.Context, bucket string, n int, window time.Duration) error {
	if ok, retry := c.limits.allow(bucket+"|"+clientIPFrom(ctx).String(), n, window); !ok {
		return tooMany("rate_limited", retry)
	}
	return nil
}

func (c *core) outbox(ctx context.Context, tx pgx.Tx, to, template string, payload map[string]any) error {
	if to == "" {
		return nil
	}
	// Every caller is an invitation or reset the person must act on: refuse
	// rather than queue mail that can never be delivered.
	raw, err := store.Queries(tx).GetEmailSettings(ctx)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if err != nil || !mail.SettingsConfigured(raw) {
		return emailNotConfigured(emailOffSetPassword)
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return store.Queries(tx).InsertEmailOutbox(ctx, sqlc.InsertEmailOutboxParams{
		ID: ids.NewUUID(), ToAddress: to, Template: template, Payload: b})
}

// txAuthn binds session, token and user stores to tx.
func (c *core) txSessions(tx pgx.Tx) *authn.SessionManager {
	sm := *c.sessions
	sm.Store = authnstore.NewSessions(tx)
	return &sm
}

func (c *core) txTokens(tx pgx.Tx) *authn.TokenService {
	ts := *c.tokens
	ts.Store = authnstore.NewTokens(tx)
	return &ts
}

// cookie-carrying response wrappers
type loginResp struct {
	gen.Login200JSONResponse
	ck cookieHeader
}

func (r loginResp) VisitLoginResponse(w http.ResponseWriter) error {
	r.ck.apply(w)
	return r.Login200JSONResponse.VisitLoginResponse(w)
}

type acceptResp struct {
	gen.AcceptInvitation200JSONResponse
	ck cookieHeader
}

func (r acceptResp) VisitAcceptInvitationResponse(w http.ResponseWriter) error {
	r.ck.apply(w)
	return r.AcceptInvitation200JSONResponse.VisitAcceptInvitationResponse(w)
}

type logoutResp struct {
	gen.Logout204Response
	ck cookieHeader
}

func (r logoutResp) VisitLogoutResponse(w http.ResponseWriter) error {
	r.ck.apply(w)
	return r.Logout204Response.VisitLogoutResponse(w)
}

// -------------------------------------------------------------------- login

// Login implements POST /auth/login.
func (s *Server) Login(ctx context.Context, req gen.LoginRequestObject) (gen.LoginResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	Public(ctx)
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	meta := s.authMeta(ctx)
	u, err := s.auth.Verify(ctx, req.Body.Username, req.Body.Password, meta)
	if err != nil {
		return nil, s.loginFailure(ctx, req.Body.Username, meta, err)
	}
	clientID := s.clientIDOf(ctx, u.ID)
	var token string
	var sess *authn.Session
	newIPEmails := s.newIPLoginEmailsOn(ctx)
	err = s.tx(ctx, func(tx pgx.Tx) error {
		var err error
		newIP, err := s.loginIsNewIP(ctx, tx, u.ID, meta.IP)
		if err != nil {
			return err
		}
		if token, sess, err = s.txSessions(tx).Create(ctx, u, meta); err != nil {
			return err
		}
		if newIP && newIPEmails {
			uid, perr := ids.Parse(u.ID)
			if perr != nil {
				return perr
			}
			if err := notify.NewIPLogin(ctx, tx, uid, meta.IP, meta.UserAgent); err != nil {
				return err
			}
		}
		ectx := auditlog.WithActor(ctx, actorOf(u, clientID), sess.ID)
		return s.writeAudit(ectx, tx, auditlog.New(ectx, "auth.login.succeeded", audit.OutcomeSuccess,
			auditlog.Client(clientID), auditlog.Meta("method", "password")))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	info, err := s.sessionInfo(ctx, u, sess)
	if err != nil {
		return nil, mapErr(err)
	}
	return loginResp{gen.Login200JSONResponse(info), cookieHeader{s.cookies.New(token, sess.AbsoluteExpiresAt)}}, nil
}

// loginIsNewIP reports whether ip has not appeared in the user's sessions in
// the last 90 days while the user has at least one earlier session (the very
// first login is not an alert). Call it before the new session is created.
func (s *Server) loginIsNewIP(ctx context.Context, tx pgx.Tx, userID, ip string) (bool, error) {
	if ip == "" || net.ParseIP(ip) == nil {
		return false, nil
	}
	var total, seen int
	err := tx.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE ip = $2::inet AND created_at > now() - interval '90 days')
FROM app.sessions WHERE user_id = $1::uuid`, userID, ip).Scan(&total, &seen)
	if err != nil {
		return false, err
	}
	return total > 0 && seen == 0, nil
}

// loginFailure maps an authn error to the generic response and audits it.
// The caller learns nothing about whether the account exists (T8): unknown
// user, wrong password, suspended and invited accounts all give the same 401.
func (s *Server) loginFailure(ctx context.Context, username string, meta authn.Meta, err error) error {
	var le *authn.LockedError
	if errors.As(err, &le) {
		code := "rate_limited"
		if le.Hard {
			code = "account_locked"
		}
		return tooMany(code, le.RetryAfter)
	}
	var lerr *authn.LoginError
	if !errors.As(err, &lerr) {
		return mapErr(err) // infrastructure error: fail closed
	}
	uname := authn.NormalizeUsername(username)
	opts := []auditlog.Option{auditlog.Reason(string(lerr.Reason)), auditlog.Meta("method", "password")}
	var actor *auditlog.Actor
	if lerr.UserID != "" {
		if u, gerr := s.users.GetByID(ctx, lerr.UserID); gerr == nil {
			a := actorOf(u, s.clientIDOf(ctx, u.ID))
			actor = &a
			opts = append(opts, auditlog.As(a))
		}
	}
	if actor == nil {
		opts = append(opts, auditlog.Anonymous(truncate(uname, 128)))
	}
	evs := []*audit.Event{auditlog.New(ctx, "auth.login.failed", audit.OutcomeFailure, opts...)}
	// This failure may have tripped the hard lockout: record the transition once.
	if dec, cerr := s.auth.Throttle.Check(ctx, meta.IP, uname); cerr == nil && !dec.Allowed && dec.Locked {
		lo := []auditlog.Option{auditlog.Meta("lockout_seconds", int(dec.RetryAfter.Seconds()))}
		if actor != nil {
			lo = append(lo, auditlog.As(*actor))
		} else {
			lo = append(lo, auditlog.Anonymous(truncate(uname, 128)))
		}
		evs = append(evs, auditlog.New(ctx, "auth.account.locked", audit.OutcomeSuccess, lo...))
	}
	if aerr := auditlog.Standalone(ctx, s.d.DB, s.d.Audit, evs...); aerr != nil {
		return mapErr(aerr)
	}
	return &ProblemError{Status: http.StatusUnauthorized, Code: "invalid_credentials"}
}

// ------------------------------------------------------------------- logout

// Logout implements POST /auth/logout.
func (s *Server) Logout(ctx context.Context, _ gen.LogoutRequestObject) (gen.LogoutResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	p, err := s.requireSession(ctx)
	if err != nil {
		return nil, err
	}
	err = s.tx(ctx, func(tx pgx.Tx) error {
		if err := s.txSessions(tx).Logout(ctx, p.Session); err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "auth.logout", audit.OutcomeSuccess))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	s.reauth.drop(p.Session.ID)
	return logoutResp{ck: cookieHeader{s.cookies.Clear()}}, nil
}

// ------------------------------------------------------------------- reauth

// verifyOwnPassword checks the signed-in user's password under the shared
// throttle. A wrong password counts toward lockout and is audited as
// auth.login.failed; the caller gets a field error.
func (s *Server) verifyOwnPassword(ctx context.Context, p Principal, field, pw string) error {
	meta := s.authMeta(ctx)
	uname := authn.NormalizeUsername(p.User.Username)
	dec, err := s.auth.Throttle.Check(ctx, meta.IP, uname)
	if err != nil {
		return mapErr(err)
	}
	if !dec.Allowed {
		code := "rate_limited"
		if dec.Locked {
			code = "account_locked"
		}
		return tooMany(code, dec.RetryAfter)
	}
	cur, err := s.users.GetByID(ctx, p.User.ID)
	if err != nil {
		return mapErr(err)
	}
	ok := false
	if pw != "" && len(pw) <= 1024 && cur.PasswordHash != "" {
		var verr error
		if ok, _, verr = s.d.Hasher.Verify(ctx, pw, cur.PasswordHash); verr != nil {
			if errors.Is(verr, authn.ErrBusy) || errors.Is(verr, context.Canceled) || errors.Is(verr, context.DeadlineExceeded) {
				return mapErr(verr)
			}
			ok = false
		}
	}
	if ok {
		return nil
	}
	if err := s.auth.Throttle.Fail(ctx, meta.IP, uname); err != nil {
		return mapErr(err)
	}
	ev := auditlog.New(ctx, "auth.login.failed", audit.OutcomeFailure, auditlog.Reason("reauth_failed"), auditlog.Meta("method", "password"))
	if aerr := auditlog.Standalone(ctx, s.d.DB, s.d.Audit, ev); aerr != nil {
		return mapErr(aerr)
	}
	return validation(field, "incorrect", "That password is not correct")
}

// Reauthenticate implements POST /auth/reauth: verifies the password and
// opens the five-minute step-up window.
func (s *Server) Reauthenticate(ctx context.Context, req gen.ReauthenticateRequestObject) (gen.ReauthenticateResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	p, err := s.requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	if err := s.verifyOwnPassword(ctx, p, "password", req.Body.Password); err != nil {
		return nil, err
	}
	s.reauth.set(p.Session.ID, s.now().Add(reauthWindow))
	info, err := s.sessionInfo(ctx, p.User, p.Session)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.Reauthenticate200JSONResponse(info), nil
}

// --------------------------------------------------------- password change

func newStamp() pgtype.UUID { return ids.NewUUID() }

// ChangePassword implements POST /auth/password/change.
func (s *Server) ChangePassword(ctx context.Context, req gen.ChangePasswordRequestObject) (gen.ChangePasswordResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	p, err := s.requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	cur, err := s.users.GetByID(ctx, p.User.ID)
	if err != nil {
		return nil, mapErr(err)
	}
	if vs := s.policy().Validate(req.Body.NewPassword, authn.PolicyContext{Username: cur.Username, Email: cur.Email}); len(vs) > 0 {
		return nil, policyProblem("new_password", vs)
	}
	if req.Body.NewPassword == req.Body.CurrentPassword {
		return nil, validation("new_password", "unchanged", "Choose a password you have not used just now")
	}
	if err := s.verifyOwnPassword(ctx, p, "current_password", req.Body.CurrentPassword); err != nil {
		return nil, err
	}
	hash, err := s.d.Hasher.Hash(ctx, req.Body.NewPassword)
	if err != nil {
		return nil, mapErr(err)
	}
	uid, _ := ids.Parse(p.User.ID)
	var revoked int
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		stamp := newStamp()
		if _, err := q.SetUserPassword(ctx, sqlc.SetUserPasswordParams{
			ID: uid, PasswordHash: pgtype.Text{String: hash, Valid: true}, MustChangePassword: false, SecurityStamp: stamp}); err != nil {
			return err
		}
		sessions := authnstore.NewSessions(tx)
		// The current session moves onto the new stamp; every other one dies.
		if err := sessions.SetStamp(ctx, p.Session.ID, ids.String(stamp)); err != nil {
			return err
		}
		n, err := sessions.RevokeAllForUser(ctx, p.User.ID, authn.RevokePassword, s.now(), p.Session.ID)
		if err != nil {
			return err
		}
		revoked = n
		if err := s.notifyPasswordChanged(ctx, tx, cur.ID); err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "auth.password.changed", audit.OutcomeSuccess,
			auditlog.Object("user", p.User.ID, p.User.Username), auditlog.Meta("session_count", revoked)))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	s.prop.UserChanged(p.User.ID)
	return gen.ChangePassword204Response{}, nil
}

// CheckPassword implements POST /auth/password/check (pure computation).
func (s *Server) CheckPassword(ctx context.Context, req gen.CheckPasswordRequestObject) (gen.CheckPasswordResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	Public(ctx)
	if err := s.publicLimit(ctx, "pwcheck", 60, time.Minute); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	pc := authn.PolicyContext{}
	if req.Body.Username != nil {
		pc.Username = *req.Body.Username
	}
	res := gen.PasswordCheckResult{MeetsLength: true, NotCommon: true}
	var notUser *bool
	if req.Body.Username != nil {
		notUser = ptr(true)
	}
	vs := s.policy().Validate(req.Body.Password, pc)
	for _, v := range vs {
		switch v.Code {
		case authn.ViolationTooShort, authn.ViolationTooLong, authn.ViolationInvalidChars:
			res.MeetsLength = false
		case authn.ViolationCommon:
			res.NotCommon = false
		case authn.ViolationContainsUser:
			if notUser != nil {
				*notUser = false
			}
		}
	}
	res.NotUsername = notUser
	res.Acceptable = len(vs) == 0
	return gen.CheckPassword200JSONResponse(res), nil
}

// ------------------------------------------------------------ forgot/reset

var forgotAccepted = gen.ForgotPassword202JSONResponse{Accepted: gen.True,
	Message: ptr("If the account exists, an email with a reset link is on its way.")}

// ForgotPassword implements POST /auth/password/forgot. The answer is always
// 202 whether or not the account exists or has an email address.
func (s *Server) ForgotPassword(ctx context.Context, req gen.ForgotPasswordRequestObject) (gen.ForgotPasswordResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	Public(ctx)
	if err := s.publicLimit(ctx, "forgot", 10, 10*time.Minute); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	ident := authn.NormalizeUsername(req.Body.Identifier)
	if ident == "" || len(ident) > 254 {
		return forgotAccepted, nil
	}
	// Per account (and, with the per-IP limit above, per recipient): excess
	// requests are dropped silently so the response never changes.
	if ok, _ := s.limits.allow("forgot-acct|"+ident, 3, time.Hour); !ok {
		return forgotAccepted, nil
	}
	// Without SMTP nothing can be delivered; answer the same way, queue nothing.
	if ok, err := s.emailConfigured(ctx); err != nil {
		return nil, mapErr(err)
	} else if !ok {
		return forgotAccepted, nil
	}
	u, err := s.users.GetByUsername(ctx, ident)
	if errors.Is(err, authn.ErrNotFound) || (err == nil && (u.Status != "active" || u.Email == "")) {
		return forgotAccepted, nil
	}
	if err != nil {
		return nil, mapErr(err)
	}
	err = s.tx(ctx, func(tx pgx.Tx) error {
		raw, exp, err := s.txTokens(tx).Issue(ctx, u.ID, authn.PurposePasswordReset)
		if err != nil {
			return err
		}
		if u.Email != "" {
			if err := notify.PasswordResetRequested(ctx, tx, notify.PasswordReset{To: u.Email, Name: u.Username, Token: raw, Expires: exp}); err != nil {
				return err
			}
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "auth.password.reset.requested", audit.OutcomeSuccess,
			auditlog.Anonymous(u.Username), auditlog.Object("user", u.ID, u.Username)))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return forgotAccepted, nil
}

// ResetPassword implements POST /auth/password/reset.
func (s *Server) ResetPassword(ctx context.Context, req gen.ResetPasswordRequestObject) (gen.ResetPasswordResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	Public(ctx)
	if err := s.publicLimit(ctx, "reset", 20, 10*time.Minute); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	// Peek first so a weak password does not burn the single-use token.
	userID, err := s.tokens.Peek(ctx, authn.PurposePasswordReset, req.Body.Token)
	if err != nil {
		if errors.Is(err, authn.ErrInvalidToken) {
			return nil, errNotFound()
		}
		return nil, mapErr(err)
	}
	u, err := s.users.GetByID(ctx, userID)
	if err != nil {
		return nil, errNotFound()
	}
	if vs := s.policy().Validate(req.Body.NewPassword, authn.PolicyContext{Username: u.Username, Email: u.Email}); len(vs) > 0 {
		return nil, policyProblem("new_password", vs)
	}
	hash, err := s.d.Hasher.Hash(ctx, req.Body.NewPassword)
	if err != nil {
		return nil, mapErr(err)
	}
	uid, _ := ids.Parse(u.ID)
	clientID := s.clientIDOf(ctx, u.ID)
	err = s.tx(ctx, func(tx pgx.Tx) error {
		if _, err := s.txTokens(tx).Consume(ctx, authn.PurposePasswordReset, req.Body.Token); err != nil {
			return err // ErrInvalidToken: raced with another use
		}
		if _, err := store.Queries(tx).SetUserPassword(ctx, sqlc.SetUserPasswordParams{
			ID: uid, PasswordHash: pgtype.Text{String: hash, Valid: true}, MustChangePassword: false, SecurityStamp: newStamp()}); err != nil {
			return err
		}
		n, err := authnstore.NewSessions(tx).RevokeAllForUser(ctx, u.ID, authn.RevokePassword, s.now(), "")
		if err != nil {
			return err
		}
		if err := s.notifyPasswordChanged(ctx, tx, u.ID); err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "auth.password.reset.completed", audit.OutcomeSuccess,
			auditlog.As(actorOf(u, clientID)), auditlog.Object("user", u.ID, u.Username), auditlog.Meta("session_count", n)))
	})
	if err != nil {
		if errors.Is(err, authn.ErrInvalidToken) {
			return nil, errNotFound()
		}
		return nil, mapErr(err)
	}
	_ = s.auth.Throttle.Unlock(ctx, u.Username) // a reset clears the lockout
	s.prop.UserChanged(u.ID)
	return gen.ResetPassword204Response{}, nil
}

// -------------------------------------------------------------- invitations

func (s *Server) invitedUser(ctx context.Context, token string) (sqlc.GetInvitationUserViewRow, error) {
	uid, err := s.tokens.Peek(ctx, authn.PurposeInvite, token)
	if err != nil {
		if errors.Is(err, authn.ErrInvalidToken) {
			return sqlc.GetInvitationUserViewRow{}, errNotFound()
		}
		return sqlc.GetInvitationUserViewRow{}, mapErr(err)
	}
	id, err := ids.Parse(uid)
	if err != nil {
		return sqlc.GetInvitationUserViewRow{}, errNotFound()
	}
	row, err := s.q.GetInvitationUserView(ctx, id)
	if err != nil {
		return sqlc.GetInvitationUserViewRow{}, mapErr(err)
	}
	if row.Status != "invited" {
		return sqlc.GetInvitationUserViewRow{}, errNotFound()
	}
	return row, nil
}

// GetInvitation implements GET /auth/invitations/{token}.
func (s *Server) GetInvitation(ctx context.Context, req gen.GetInvitationRequestObject) (gen.GetInvitationResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	Public(ctx)
	if err := s.publicLimit(ctx, "invite", 60, time.Minute); err != nil {
		return nil, err
	}
	row, err := s.invitedUser(ctx, req.Token)
	if err != nil {
		return nil, err
	}
	tok, err := s.q.GetPendingInvitationForUser(ctx, row.ID)
	if err != nil {
		return nil, mapErr(err)
	}
	info := gen.InvitationInfo{
		CompanyName: s.companyName(ctx), DisplayName: row.DisplayName, Email: row.Email.String,
		ExpiresAt: tok.ExpiresAt.Time.UTC(), Username: row.Username, Kind: ptr(gen.UserKind(row.Kind)),
	}
	if row.ClientID.Valid {
		info.Client = &gen.ClientRef{Id: gen.Uuid(row.ClientID.Bytes), Name: row.ClientName.String}
	}
	if row.ClientRole.Valid {
		info.ClientRole = ptr(gen.ClientRole(row.ClientRole.String))
	}
	if row.CreatedBy.Valid {
		info.InvitedBy = &gen.UserRef{Id: gen.Uuid(row.CreatedBy.Bytes), DisplayName: row.InviterName.String}
	}
	return gen.GetInvitation200JSONResponse(info), nil
}

func (s *Server) companyName(ctx context.Context) string {
	for _, st := range []string{"published", "live"} {
		if b, err := s.q.GetBrandingState(ctx, st); err == nil && b.CompanyName != "" {
			return b.CompanyName
		}
	}
	return "EasyFTP"
}

// AcceptInvitation implements POST /auth/invitations/{token}/accept: it
// activates the account, sets the password and signs the user in.
func (s *Server) AcceptInvitation(ctx context.Context, req gen.AcceptInvitationRequestObject) (gen.AcceptInvitationResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	Public(ctx)
	if err := s.publicLimit(ctx, "accept", 20, 10*time.Minute); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	row, err := s.invitedUser(ctx, req.Token)
	if err != nil {
		return nil, err
	}
	if vs := s.policy().Validate(req.Body.Password, authn.PolicyContext{Username: row.Username, Email: row.Email.String}); len(vs) > 0 {
		return nil, policyProblem("password", vs)
	}
	name := ""
	if req.Body.DisplayName != nil {
		if name = strings.TrimSpace(*req.Body.DisplayName); name == "" || len(name) > 200 {
			return nil, validation("display_name", "invalid", "Enter a name up to 200 characters")
		}
	}
	hash, err := s.d.Hasher.Hash(ctx, req.Body.Password)
	if err != nil {
		return nil, mapErr(err)
	}
	clientID := ""
	if row.ClientID.Valid {
		clientID = ids.String(row.ClientID)
	}
	meta := s.authMeta(ctx)
	var token string
	var sess *authn.Session
	var user *authn.User
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		if _, err := s.txTokens(tx).Consume(ctx, authn.PurposeInvite, req.Token); err != nil {
			return err
		}
		if _, err := q.SetUserPassword(ctx, sqlc.SetUserPasswordParams{
			ID: row.ID, PasswordHash: pgtype.Text{String: hash, Valid: true}, MustChangePassword: false, SecurityStamp: newStamp()}); err != nil {
			return err // SetUserPassword also flips invited -> active
		}
		if name != "" {
			if _, err := q.UpdateUser(ctx, sqlc.UpdateUserParams{ID: row.ID, DisplayName: pgtype.Text{String: name, Valid: true}}); err != nil {
				return err
			}
		}
		var err error
		if user, err = authnstore.NewUsers(tx).GetByID(ctx, ids.String(row.ID)); err != nil {
			return err
		}
		if token, sess, err = s.txSessions(tx).Create(ctx, user, meta); err != nil {
			return err
		}
		ectx := auditlog.WithActor(ctx, actorOf(user, clientID), sess.ID)
		return s.writeAudit(ectx, tx, auditlog.New(ectx, "account.invitation.accepted", audit.OutcomeSuccess,
			auditlog.Object("user", user.ID, user.Username), auditlog.Client(clientID)))
	})
	if err != nil {
		if errors.Is(err, authn.ErrInvalidToken) || errors.Is(err, authn.ErrNotFound) {
			return nil, errNotFound()
		}
		return nil, mapErr(err)
	}
	s.prop.UserChanged(user.ID)
	info, err := s.sessionInfo(ctx, user, sess)
	if err != nil {
		return nil, mapErr(err)
	}
	return acceptResp{gen.AcceptInvitation200JSONResponse(info), cookieHeader{s.cookies.New(token, sess.AbsoluteExpiresAt)}}, nil
}

// notifyPasswordChanged queues the "your password was changed" email in the
// caller's transaction (internal/notify renders it with the right data).
func (c *core) notifyPasswordChanged(ctx context.Context, tx pgx.Tx, userID string) error {
	id, err := ids.Parse(userID)
	if err != nil {
		return err
	}
	return notify.PasswordChanged(ctx, tx, id, clientIPFrom(ctx).String())
}
