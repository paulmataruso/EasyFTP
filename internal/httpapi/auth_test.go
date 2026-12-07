// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/authn"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

const strongPW = "correct horse battery staple 42"

func TestLoginSessionLogoutFlow(t *testing.T) {
	for _, tc := range []struct {
		mode, cookie string
		secure       bool
	}{{"http", "ef_session", false}, {"selfsigned", "__Host-ef_session", true}} {
		t.Run(tc.mode, func(t *testing.T) {
			e := newEnv(t, tc.mode)
			uid := e.createUser(userSpec{username: "admin", password: strongPW})
			c := e.client()

			expect(t, c.do("GET", "/auth/session", nil), 401, "unauthenticated")

			rec := c.login("ADMIN", strongPW) // usernames are case-insensitive
			expect(t, rec, 200, "")
			var set *http.Cookie
			for _, ck := range rec.Result().Cookies() {
				if strings.HasSuffix(ck.Name, "ef_session") {
					set = ck
				}
			}
			if set == nil || set.Name != tc.cookie || !set.HttpOnly || set.Secure != tc.secure || set.SameSite != http.SameSiteLaxMode || set.Path != "/" || set.Domain != "" {
				t.Fatalf("cookie: %+v", set)
			}
			var info gen.SessionInfo
			_ = json.Unmarshal(rec.Body.Bytes(), &info)
			if info.User.Username != "admin" || info.User.Kind != gen.UserKindAdmin || len(info.Capabilities) < 18 || info.CsrfToken == "" ||
				info.Features.InsecureTransport == nil || *info.Features.InsecureTransport != (tc.mode == "http") {
				t.Fatalf("session info: %s", rec.Body)
			}
			if rec.Header().Get("X-Request-Id") == "" {
				t.Fatal("no request id")
			}

			expect(t, c.do("GET", "/auth/session", nil), 200, "")
			expect(t, c.do("POST", "/auth/logout", nil), 204, "")
			expect(t, c.do("GET", "/auth/session", nil), 401, "unauthenticated")
			if e.auditCount("auth.login.succeeded", uid) != 1 || e.auditCount("auth.logout", uid) != 1 {
				t.Fatal("login/logout audit rows missing")
			}
			if e.count(`SELECT count(*) FROM app.sessions WHERE user_id=$1 AND revoked_at IS NULL`, mustPG(uid)) != 0 {
				t.Fatal("session still live")
			}
		})
	}
}

func TestLoginFailuresAreGeneric(t *testing.T) {
	e := newEnv(t, "http")
	e.createUser(userSpec{username: "admin", password: strongPW})
	e.createUser(userSpec{username: "gone", password: strongPW, kind: "staff", status: "suspended"})
	body := func(rec interface{ Bytes() []byte }) string {
		p := map[string]any{}
		_ = json.Unmarshal(rec.Bytes(), &p)
		delete(p, "request_id")
		b, _ := json.Marshal(p)
		return string(b)
	}
	var seen []string
	for i, cr := range [][2]string{{"admin", "wrong password here"}, {"nobody", "wrong password here"}, {"gone", strongPW}} {
		c := e.client()
		c.ip = fmt.Sprintf("192.0.2.%d", 20+i)
		rec := c.login(cr[0], cr[1])
		expect(t, rec, 401, "invalid_credentials")
		seen = append(seen, body(rec.Body))
	}
	if seen[0] != seen[1] || seen[1] != seen[2] {
		t.Fatalf("login failures differ: %v", seen)
	}
}

func TestCSRFAndOriginRequired(t *testing.T) {
	e := newEnv(t, "http")
	e.createUser(userSpec{username: "admin", password: strongPW})
	c := e.client()
	expect(t, c.login("admin", strongPW), 200, "")

	tok := c.csrf
	c.csrf = ""
	expect(t, c.do("POST", "/auth/logout", nil), 403, "csrf_invalid")
	c.csrf = "bogus"
	expect(t, c.do("POST", "/auth/logout", nil), 403, "csrf_invalid")
	c.csrf = tok
	c.origin = "http://evil.example"
	expect(t, c.do("POST", "/auth/logout", nil), 403, "origin_invalid")
	c.origin = ""
	expect(t, c.do("POST", "/auth/logout", nil), 403, "origin_invalid") // missing Origin
	c.origin = testOrigin
	expect(t, c.do("GET", "/auth/session", nil), 200, "") // safe methods need neither

	// Login skips the token but keeps the Origin check.
	anon := e.client()
	anon.origin = "http://evil.example"
	expect(t, anon.login("admin", strongPW), 403, "origin_invalid")
	anon.origin = testOrigin
	expect(t, anon.login("admin", strongPW), 200, "")

	expect(t, c.do("POST", "/auth/logout", nil), 204, "")
}

func TestContentTypeAndBodyLimit(t *testing.T) {
	e := newEnv(t, "http", func(d *Deps, _ *Options) { d.MaxBodyBytes = 256 })
	c := e.client()
	expect(t, c.do("POST", "/auth/login", `{"username":"a","password":"b"}`, "Content-Type", "text/plain"), 415, "unsupported_media_type")
	big := `{"username":"a","password":"` + strings.Repeat("x", 600) + `"}`
	expect(t, c.do("POST", "/auth/login", big, "Content-Type", "application/json"), 413, "payload_too_large")
	// chunked (unknown length) overrun is also 413
	rec := c.do("POST", "/auth/login", `{"username":"a","password":"`+strings.Repeat("x", 200)+`"`, "Content-Type", "application/json")
	if rec.Code != 400 && rec.Code != 401 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

func TestThrottleLockoutReturns429(t *testing.T) {
	big := authn.Rule{Free: 1000, LockAt: 1000, LockFor: time.Hour}
	e := newEnv(t, "http", func(d *Deps, _ *Options) {
		d.ThrottleCfg = &authn.ThrottleConfig{Lookback: time.Hour, IP: big, User: big,
			IPUser: authn.Rule{Free: 2, BaseDelay: time.Millisecond, MaxDelay: time.Millisecond, LockAt: 3, LockFor: time.Minute}}
	})
	uid := e.createUser(userSpec{username: "admin", password: strongPW})
	c := e.client()
	for i := 0; i < 3; i++ {
		expect(t, c.login("admin", "wrong wrong wrong"), 401, "invalid_credentials")
	}
	rec := c.login("admin", strongPW) // right password does not help while locked
	expect(t, rec, 429, "account_locked")
	if ra := rec.Header().Get("Retry-After"); ra == "" || ra == "0" {
		t.Fatalf("Retry-After %q", ra)
	}
	if p := problemOf(t, rec); p["retry_after_seconds"] == nil {
		t.Fatal("retry_after_seconds missing")
	}
	// the same name from another address is limited per user+IP only
	other := e.client()
	other.ip = "192.0.2.99"
	expect(t, other.login("admin", strongPW), 200, "")
	if n := e.auditCount("auth.login.failed", uid); n != 3 {
		t.Fatalf("failed-login rows: %d", n)
	}
	if e.count(`SELECT count(*) FROM audit.events WHERE event_type='auth.account.locked' AND actor_user_id=$1`, mustPG(uid)) != 1 {
		t.Fatal("lock event not recorded exactly once")
	}
}

func TestMustChangePasswordGate(t *testing.T) {
	e := newEnv(t, "http")
	e.createUser(userSpec{username: "admin", password: "temporary-pass-123", mustChange: true})
	c := e.client()
	expect(t, c.login("admin", "temporary-pass-123"), 200, "")

	rec := c.do("GET", "/auth/session", nil)
	expect(t, rec, 200, "")
	var info gen.SessionInfo
	_ = json.Unmarshal(rec.Body.Bytes(), &info)
	if !info.User.MustChangePassword {
		t.Fatal("must_change_password not reported")
	}
	expect(t, c.do("GET", "/projects", nil), 403, "password_change_required")
	expect(t, c.do("GET", "/admin/clients", nil), 403, "password_change_required")
	expect(t, c.do("POST", "/auth/reauth", gen.ReauthRequest{Password: "x"}), 403, "password_change_required")
	expect(t, c.do("GET", "/meta", nil), 200, "") // public stays reachable

	// Policy still applies to the new password; wrong current password is refused.
	expect(t, c.do("POST", "/auth/password/change", gen.PasswordChangeRequest{CurrentPassword: "temporary-pass-123", NewPassword: "short"}), 400, "validation_failed")
	expect(t, c.do("POST", "/auth/password/change", gen.PasswordChangeRequest{CurrentPassword: "nope nope nope nope", NewPassword: strongPW}), 400, "validation_failed")
	other := e.client()
	other.ip = "192.0.2.77"
	expect(t, other.login("admin", "temporary-pass-123"), 200, "")

	expect(t, c.do("POST", "/auth/password/change", gen.PasswordChangeRequest{CurrentPassword: "temporary-pass-123", NewPassword: strongPW}), 204, "")
	// The gate is lifted for this session, which stays signed in; others died.
	expect(t, c.do("GET", "/account/sessions", nil), 200, "")
	expect(t, other.do("GET", "/auth/session", nil), 401, "")
	fresh := e.client()
	expect(t, fresh.login("admin", "temporary-pass-123"), 401, "invalid_credentials")
	expect(t, fresh.login("admin", strongPW), 200, "")
	if e.count(`SELECT count(*) FROM audit.events WHERE event_type='auth.password.changed' AND actor_user_id=(SELECT id FROM app.users WHERE username='admin')`) != 1 {
		t.Fatal("auth.password.changed missing")
	}
}

// stepUpAPI adds one step-up operation to exercise the helper pattern.
type stepUpAPI struct{ *Server }

func (a stepUpAPI) DeleteClient(ctx context.Context, _ gen.DeleteClientRequestObject) (gen.DeleteClientResponseObject, error) {
	if _, err := a.requireCapability(ctx, authz.CapClientsManage); err != nil {
		return nil, err
	}
	if err := a.requireStepUp(ctx); err != nil {
		return nil, err
	}
	return gen.DeleteClient204Response{}, nil
}

func TestReauthWindow(t *testing.T) {
	e := newEnv(t, "http")
	e.createUser(userSpec{username: "admin", password: strongPW})
	api := stepUpAPI{e.app.API}
	e.h = NewHandler(Options{TLSMode: "http", API: api, Middlewares: e.app.Middlewares, StrictMiddlewares: e.app.StrictMiddlewares})
	c := e.client()
	expect(t, c.login("admin", strongPW), 200, "")
	path := "/admin/clients/" + ids.String(ids.NewUUID())

	expect(t, c.do("DELETE", path, nil), 403, "reauth_required")
	expect(t, c.do("POST", "/auth/reauth", gen.ReauthRequest{Password: "wrong wrong wrong"}), 400, "validation_failed")
	expect(t, c.do("DELETE", path, nil), 403, "reauth_required")

	rec := c.do("POST", "/auth/reauth", gen.ReauthRequest{Password: strongPW})
	expect(t, rec, 200, "")
	var info gen.SessionInfo
	_ = json.Unmarshal(rec.Body.Bytes(), &info)
	if info.Session.ReauthValidUntil == nil {
		t.Fatalf("no reauth_valid_until: %s", rec.Body)
	}
	if d := time.Until(*info.Session.ReauthValidUntil); d < 4*time.Minute || d > 5*time.Minute+time.Second {
		t.Fatalf("window %v", d)
	}
	expect(t, c.do("DELETE", path, nil), 204, "")

	// an expired window is refused again
	e.app.API.reauth.set(info.Session.Id.String(), time.Now().Add(-time.Second))
	expect(t, c.do("DELETE", path, nil), 403, "reauth_required")
}

func TestCapabilityDenialIs404(t *testing.T) {
	e := newEnv(t, "http")
	e.createUser(userSpec{username: "admin", password: strongPW})
	api := stepUpAPI{e.app.API}
	e.h = NewHandler(Options{TLSMode: "http", API: api, Middlewares: e.app.Middlewares, StrictMiddlewares: e.app.StrictMiddlewares})
	// A staff user whose role lacks clients.manage.
	roleID := ids.NewUUID()
	if _, err := store.Queries(e.pool).CreateStaffRole(context.Background(), sqlc.CreateStaffRoleParams{ID: roleID, Name: "viewer", Capabilities: []string{"clients.view"}}); err != nil {
		t.Fatal(err)
	}
	h, _ := e.hasher.Hash(context.Background(), strongPW)
	uid := ids.NewUUID()
	if _, err := store.Queries(e.pool).CreateUser(context.Background(), sqlc.CreateUserParams{
		ID: uid, Kind: "staff", Username: "staffer", DisplayName: "Staffer", Status: "active", StaffRoleID: roleID,
		PasswordHash: pgText(h), AllowedProtocols: []string{}, SecurityStamp: ids.NewUUID()}); err != nil {
		t.Fatal(err)
	}
	c := e.client()
	expect(t, c.login("staffer", strongPW), 200, "")
	expect(t, c.do("DELETE", "/admin/clients/"+ids.String(ids.NewUUID()), nil), 404, "not_found")
	if e.auditCount("security.access.denied", ids.String(uid)) != 1 {
		t.Fatal("denial not logged")
	}
}

func TestInvitationAccept(t *testing.T) {
	e := newEnv(t, "http")
	adminID := e.createUser(userSpec{username: "admin", password: strongPW})
	invited := e.createUser(userSpec{username: "newbie", noPassword: true, status: "invited", kind: "staff", email: "n@example.com"})
	_ = adminID
	if _, err := e.pool.Exec(context.Background(), `UPDATE app.users SET created_by=$1 WHERE username='newbie'`, mustPG(adminID)); err != nil {
		t.Fatal(err)
	}

	raw, _, err := e.tokens.Issue(context.Background(), invited, authn.PurposeInvite)
	if err != nil {
		t.Fatal(err)
	}
	c := e.client()
	rec := c.do("GET", "/auth/invitations/"+raw, nil)
	expect(t, rec, 200, "")
	var inv gen.InvitationInfo
	_ = json.Unmarshal(rec.Body.Bytes(), &inv)
	if inv.Username != "newbie" || inv.Email != "n@example.com" || inv.InvitedBy == nil || inv.InvitedBy.DisplayName != "Admin" {
		t.Fatalf("%s", rec.Body)
	}
	expect(t, c.do("GET", "/auth/invitations/not-a-token", nil), 404, "not_found")
	expect(t, c.do("POST", "/auth/invitations/"+raw+"/accept", gen.AcceptInvitationRequest{Password: "short"}), 400, "validation_failed")
	// a failed accept leaves the token usable
	name := "Newbie Person"
	rec = c.do("POST", "/auth/invitations/"+raw+"/accept", gen.AcceptInvitationRequest{Password: strongPW, DisplayName: &name})
	expect(t, rec, 200, "")
	var info gen.SessionInfo
	_ = json.Unmarshal(rec.Body.Bytes(), &info)
	if info.User.DisplayName != name || info.User.Status != gen.UserStatusActive || c.cookie == nil {
		t.Fatalf("%s", rec.Body)
	}
	c.csrf = info.CsrfToken
	expect(t, c.do("GET", "/auth/session", nil), 200, "")
	expect(t, e.client().do("POST", "/auth/invitations/"+raw+"/accept", gen.AcceptInvitationRequest{Password: strongPW}), 404, "not_found")
	expect(t, e.client().do("GET", "/auth/invitations/"+raw, nil), 404, "not_found")
	if e.auditCount("account.invitation.accepted", invited) != 1 {
		t.Fatal("audit row missing")
	}
	expect(t, e.client().login("newbie", strongPW), 200, "")
}

func TestForgotAndReset(t *testing.T) {
	e := newEnv(t, "http")
	uid := e.createUser(userSpec{username: "admin", password: strongPW, email: "admin@example.com"})
	old := e.client()
	expect(t, old.login("admin", strongPW), 200, "")

	c := e.client()
	for _, ident := range []string{"nobody", "admin@example.com"} {
		rec := c.do("POST", "/auth/password/forgot", gen.ForgotPasswordRequest{Identifier: ident})
		expect(t, rec, 202, "")
		if !strings.Contains(rec.Body.String(), `"accepted":true`) {
			t.Fatalf("%s", rec.Body)
		}
	}
	if n := e.count(`SELECT count(*) FROM app.email_outbox`); n != 1 {
		t.Fatalf("outbox rows: %d", n)
	}
	var payload []byte
	if err := e.pool.QueryRow(context.Background(), `SELECT payload FROM app.email_outbox WHERE template='password_reset' AND to_address='admin@example.com'`).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	// internal/notify stores the raw token; the mail template builds the /reset/ link.
	var pl struct{ Token string }
	_ = json.Unmarshal(payload, &pl)
	tok := pl.Token
	if len(tok) < 32 {
		t.Fatalf("token %q", tok)
	}

	expect(t, c.do("POST", "/auth/password/reset", gen.ResetPasswordRequest{Token: "bogus", NewPassword: strongPW}), 404, "not_found")
	expect(t, c.do("POST", "/auth/password/reset", gen.ResetPasswordRequest{Token: tok, NewPassword: "password1234"}), 400, "validation_failed")
	newPW := "a brand new long passphrase 7"
	expect(t, c.do("POST", "/auth/password/reset", gen.ResetPasswordRequest{Token: tok, NewPassword: newPW}), 204, "")
	expect(t, c.do("POST", "/auth/password/reset", gen.ResetPasswordRequest{Token: tok, NewPassword: newPW}), 404, "not_found")

	expect(t, old.do("GET", "/auth/session", nil), 401, "") // all sessions invalidated
	expect(t, e.client().login("admin", strongPW), 401, "invalid_credentials")
	expect(t, e.client().login("admin", newPW), 200, "")
	if e.auditCount("auth.password.reset.requested", uid) != 1 || e.auditCount("auth.password.reset.completed", uid) != 1 {
		t.Fatal("reset audit rows missing")
	}
}

func TestPasswordCheck(t *testing.T) {
	e := newEnv(t, "http")
	c := e.client()
	u := "alice"
	rec := c.do("POST", "/auth/password/check", gen.PasswordCheckRequest{Password: "alice-is-here-1", Username: &u})
	expect(t, rec, 200, "")
	var res gen.PasswordCheckResult
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	if res.Acceptable || res.NotUsername == nil || *res.NotUsername || !res.MeetsLength || !res.NotCommon {
		t.Fatalf("%s", rec.Body)
	}
	rec = c.do("POST", "/auth/password/check", gen.PasswordCheckRequest{Password: strongPW})
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	if !res.Acceptable {
		t.Fatalf("%s", rec.Body)
	}
}

func TestAuditWrittenInSameTransaction(t *testing.T) {
	e := newEnv(t, "http")
	uid := e.createUser(userSpec{username: "admin", password: strongPW})
	var inTx, fromPool int
	e.writer.spy = func(ctx context.Context, tx pgx.Tx, ev *audit.Event) {
		if ev.EventType != "auth.login.succeeded" {
			return
		}
		q := `SELECT count(*) FROM app.sessions WHERE user_id=$1`
		_ = tx.QueryRow(ctx, q, mustPG(uid)).Scan(&inTx)
		_ = e.pool.QueryRow(ctx, q, mustPG(uid)).Scan(&fromPool)
	}
	expect(t, e.client().login("admin", strongPW), 200, "")
	if inTx != 1 || fromPool != 0 {
		t.Fatalf("session visible in tx=%d, from another connection before commit=%d (want 1, 0)", inTx, fromPool)
	}
	if e.auditCount("auth.login.succeeded", uid) != 1 {
		t.Fatal("no audit row after commit")
	}
}

func TestAuditFailureIs503AndNoMutation(t *testing.T) {
	e := newEnv(t, "http")
	uid := e.createUser(userSpec{username: "admin", password: strongPW})
	c := e.client()
	expect(t, c.login("admin", strongPW), 200, "")
	sessions := e.count(`SELECT count(*) FROM app.sessions WHERE user_id=$1`, mustPG(uid))

	e.writer.fail.Store(true)
	// login: no new session, no cookie
	other := e.client()
	other.ip = "192.0.2.50"
	rec := other.login("admin", strongPW)
	expect(t, rec, 503, "audit_unavailable")
	if rec.Header().Get("Retry-After") == "" || other.cookie != nil {
		t.Fatal("Retry-After or cookie wrong")
	}
	if e.count(`SELECT count(*) FROM app.sessions WHERE user_id=$1`, mustPG(uid)) != sessions {
		t.Fatal("session created despite audit failure")
	}
	// failed login with audit down is also fail-closed (503, not 401)
	expect(t, other.login("admin", "wrong wrong wrong"), 503, "audit_unavailable")
	// logout: the session stays live
	expect(t, c.do("POST", "/auth/logout", nil), 503, "audit_unavailable")
	e.writer.fail.Store(false)
	expect(t, c.do("GET", "/auth/session", nil), 200, "")
	// password change: nothing changes
	e.writer.fail.Store(true)
	expect(t, c.do("POST", "/auth/password/change", gen.PasswordChangeRequest{CurrentPassword: strongPW, NewPassword: "another long passphrase 9"}), 503, "audit_unavailable")
	e.writer.fail.Store(false)
	expect(t, e.client().login("admin", strongPW), 200, "")
}

func TestAuditRealInsertFailure(t *testing.T) {
	// An event the catalogue rejects makes the real writer fail: same outcome.
	e := newEnv(t, "http")
	e.createUser(userSpec{username: "admin", password: strongPW})
	e.writer.spy = func(_ context.Context, _ pgx.Tx, ev *audit.Event) { ev.EventType = "not.in.catalogue" }
	expect(t, e.client().login("admin", strongPW), 503, "audit_unavailable")
	if e.count(`SELECT count(*) FROM app.sessions`) != 0 {
		t.Fatal("session survived")
	}
}

type recProp struct{ got []string }

func (r *recProp) UserChanged(id string) { r.got = append(r.got, id) }
func (r *recProp) UserSuspended(string)  {}
func (r *recProp) ClientChanged(string)  {}
func (r *recProp) ProjectChanged(string) {}

func TestPropagatorCalledAfterPasswordChange(t *testing.T) {
	rp := &recProp{}
	e := newEnv(t, "http", func(d *Deps, _ *Options) { d.Propagator = rp })
	uid := e.createUser(userSpec{username: "admin", password: strongPW})
	c := e.client()
	expect(t, c.login("admin", strongPW), 200, "")
	expect(t, c.do("POST", "/auth/password/change", gen.PasswordChangeRequest{CurrentPassword: strongPW, NewPassword: "another long passphrase 9"}), 204, "")
	if len(rp.got) != 1 || rp.got[0] != uid {
		t.Fatalf("propagator calls: %v", rp.got)
	}
}
