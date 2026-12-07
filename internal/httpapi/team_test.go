// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// teamSpy records propagation calls.
type teamSpy struct {
	mu    sync.Mutex
	calls []string
}

func (s *teamSpy) rec(c string)             { s.mu.Lock(); s.calls = append(s.calls, c); s.mu.Unlock() }
func (s *teamSpy) UserChanged(id string)    { s.rec("changed:" + id) }
func (s *teamSpy) UserSuspended(id string)  { s.rec("suspended:" + id) }
func (s *teamSpy) ClientChanged(id string)  {}
func (s *teamSpy) ProjectChanged(id string) {}
func (s *teamSpy) has(c string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, x := range s.calls {
		if x == c {
			return true
		}
	}
	return false
}

type teamWorld struct {
	e                              *env
	spy                            *teamSpy
	clientA, clientB               pgtype.UUID
	projA1, projA2, projB          pgtype.UUID
	masterA, memberA, masterB, mB1 string
	start                          time.Time // audit rows are append-only: count only this test's
}

type teamUserSpec struct {
	username, role, status string
	client                 pgtype.UUID
	protocols              []string
	email                  string
}

func (w *teamWorld) user(s teamUserSpec) string {
	w.e.t.Helper()
	h, err := w.e.hasher.Hash(context.Background(), strongPW)
	if err != nil {
		w.e.t.Fatal(err)
	}
	if s.status == "" {
		s.status = "active"
	}
	if s.protocols == nil {
		s.protocols = []string{}
	}
	id := ids.NewUUID()
	p := sqlc.CreateUserParams{ID: id, Kind: "client", Username: s.username, DisplayName: strings.ToUpper(s.username[:1]) + s.username[1:],
		Status: s.status, ClientID: s.client, PasswordHash: pgText(h), AllowedProtocols: s.protocols,
		ClientRole: pgText(s.role), SecurityStamp: ids.NewUUID()}
	if s.email != "" {
		p.Email = pgText(s.email)
	}
	if s.role == "member" {
		p.MemberAccessMode = pgText("all_client_projects")
	}
	if _, err := store.Queries(w.e.pool).CreateUser(context.Background(), p); err != nil {
		w.e.t.Fatal(err)
	}
	return ids.String(id)
}

func teamSeed(t *testing.T) *teamWorld {
	t.Helper()
	spy := &teamSpy{}
	e := newEnv(t, "http", func(d *Deps, _ *Options) { d.Propagator = spy })
	w := &teamWorld{e: e, spy: spy}
	if err := e.pool.QueryRow(context.Background(), `SELECT clock_timestamp()`).Scan(&w.start); err != nil {
		t.Fatal(err)
	}
	q := store.Queries(e.pool)
	ctx := context.Background()
	mkClient := func(name, code string) pgtype.UUID {
		id := ids.NewUUID()
		if _, err := q.CreateClient(ctx, sqlc.CreateClientParams{ID: id, Name: name, Code: code, AllowedProtocols: []string{"sftp", "ftps"},
			SharingEnabled: true, UploadRequestsEnabled: true}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	mkProject := func(code string) pgtype.UUID {
		id := ids.NewUUID()
		if _, err := q.CreateProject(ctx, sqlc.CreateProjectParams{ID: id, Code: code, Name: "Project " + code, StorageKey: ids.NewUUID()}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	grant := func(p, c pgtype.UUID, profile string) {
		if _, err := q.CreateProjectGrant(ctx, sqlc.CreateProjectGrantParams{ID: ids.NewUUID(), ProjectID: p, PrincipalType: "client",
			PrincipalID: c, Profile: profile, CreatedBy: ids.NewUUID()}); err != nil {
			t.Fatal(err)
		}
	}
	w.clientA, w.clientB = mkClient("Acme", "acme"), mkClient("Birch", "birch")
	w.projA1, w.projA2, w.projB = mkProject("a1"), mkProject("a2"), mkProject("b1")
	grant(w.projA1, w.clientA, "contributor")
	grant(w.projA2, w.clientA, "read_only")
	grant(w.projB, w.clientB, "full")
	w.masterA = w.user(teamUserSpec{username: "mastera", role: "master", client: w.clientA, email: "ma@a.test", protocols: []string{"sftp", "ftps"}})
	w.memberA = w.user(teamUserSpec{username: "membera", role: "member", client: w.clientA, email: "mem@a.test", protocols: []string{"sftp", "ftp"}})
	w.masterB = w.user(teamUserSpec{username: "masterb", role: "master", client: w.clientB, email: "mb@b.test"})
	w.mB1 = w.user(teamUserSpec{username: "memberb", role: "member", client: w.clientB, email: "mem@b.test"})
	return w
}

func (w *teamWorld) login(username string) *client {
	w.e.t.Helper()
	c := w.e.client()
	expect(w.e.t, c.login(username, strongPW), 200, "")
	return c
}

func teamJSON[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %T: %v: %s", v, err, rec.Body)
	}
	return v
}

func (w *teamWorld) audits(evType string) int {
	return w.e.count(`SELECT count(*) FROM audit.events WHERE event_type=$1 AND recorded_at >= $2`, evType, w.start)
}

func (w *teamWorld) status(id string) string {
	var s string
	if err := w.e.pool.QueryRow(context.Background(), `SELECT status FROM app.users WHERE id=$1`, mustPG(id)).Scan(&s); err != nil {
		w.e.t.Fatal(err)
	}
	return s
}

func TestTeamProfileAndSessions(t *testing.T) {
	w := teamSeed(t)
	c1, c2 := w.login("membera"), w.login("membera")

	rec := c1.do("PATCH", "/account/profile", gen.ProfileUpdate{DisplayName: ptr(" New Name "), Preferences: &gen.UserPreferences{Theme: ptr(gen.ThemeDark)}})
	expect(t, rec, 200, "")
	su := teamJSON[gen.SessionUser](t, rec)
	if su.DisplayName != "New Name" || *su.Preferences.Theme != gen.ThemeDark {
		t.Fatalf("profile: %s", rec.Body)
	}
	if w.e.auditCount("account.user.updated", w.memberA) != 1 {
		t.Fatal("no account.user.updated audit")
	}
	expect(t, c1.do("PATCH", "/account/profile", gen.ProfileUpdate{DisplayName: ptr("   ")}), 400, "validation_failed")
	expect(t, c1.do("PATCH", "/account/profile", gen.ProfileUpdate{}), 400, "validation_failed")
	w.e.writer.fail.Store(true)
	expect(t, c1.do("PATCH", "/account/profile", gen.ProfileUpdate{DisplayName: ptr("Rolled Back")}), 503, "audit_unavailable")
	w.e.writer.fail.Store(false)
	var dn string
	_ = w.e.pool.QueryRow(context.Background(), `SELECT display_name FROM app.users WHERE id=$1`, mustPG(w.memberA)).Scan(&dn)
	if dn != "New Name" {
		t.Fatalf("audit failure did not roll back: %q", dn)
	}

	list := teamJSON[gen.AccountSessionList](t, c1.do("GET", "/account/sessions", nil))
	cur := 0
	var otherID string
	for _, it := range list.Items {
		if it.Current {
			cur++
		} else if it.Channel == gen.ChannelWeb {
			otherID = it.Id
		}
	}
	if len(list.Items) != 2 || cur != 1 || otherID == "" {
		t.Fatalf("sessions: %+v", list)
	}
	// Another user's session id is a 404.
	cm := w.login("masterb")
	expect(t, cm.do("DELETE", "/account/sessions/"+otherID, nil), 404, "not_found")
	expect(t, cm.do("DELETE", "/account/sessions/not-a-session", nil), 404, "not_found")

	w.e.writer.fail.Store(true)
	expect(t, c1.do("DELETE", "/account/sessions/"+otherID, nil), 503, "audit_unavailable")
	expect(t, c1.do("DELETE", "/account/sessions", nil), 503, "audit_unavailable")
	w.e.writer.fail.Store(false)
	expect(t, c2.do("GET", "/auth/session", nil), 200, "")

	expect(t, c1.do("DELETE", "/account/sessions/"+otherID, nil), 204, "")
	if w.e.auditCount("auth.session.revoked", w.memberA) != 1 {
		t.Fatal("no session revoke audit")
	}
	expect(t, c2.do("GET", "/auth/session", nil), 401, "unauthenticated")
	c3 := w.login("membera")
	expect(t, c1.do("DELETE", "/account/sessions", nil), 204, "")
	expect(t, c3.do("GET", "/auth/session", nil), 401, "unauthenticated")
	expect(t, c1.do("GET", "/auth/session", nil), 200, "")
	if w.e.auditCount("auth.session.revoked", w.memberA) != 2 {
		t.Fatal("no revoke-others audit")
	}
}

func TestTeamProtocolsAndConnectionInfo(t *testing.T) {
	w := teamSeed(t)
	c := w.login("membera") // user: sftp, ftp. client: sftp, ftps. global default: ftp off.
	protos := func() []gen.Protocol {
		return teamJSON[gen.SessionInfo](t, c.do("GET", "/auth/session", nil)).Features.ProtocolsAvailable
	}
	if p := protos(); len(p) != 1 || p[0] != gen.ProtocolSftp {
		t.Fatalf("available: %v", p)
	}
	ci := teamJSON[gen.ConnectionInfo](t, c.do("GET", "/account/connection-info", nil))
	if ci.Username != "membera" || !ci.Sftp.Enabled || *ci.Sftp.Port != 2222 || ci.Ftps.Enabled || ci.Webdav.Enabled || ci.Ftp != nil {
		t.Fatalf("connection info: %+v", ci)
	}
	// Enabling plain FTP globally does not help while the client lacks it.
	if _, err := store.Queries(w.e.pool).InsertSettingsSection(context.Background(), sqlc.InsertSettingsSectionParams{
		Section: "protocols", Value: []byte(`{"ftp":{"enabled":true},"sftp":{"enabled":true,"port":2200},"webdav":{"enabled":false}}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.e.pool.Exec(context.Background(), `UPDATE app.clients SET allowed_protocols='{sftp,ftp}' WHERE id=$1`, w.clientA); err != nil {
		t.Fatal(err)
	}
	if p := protos(); len(p) != 2 || p[1] != gen.ProtocolFtp {
		t.Fatalf("available after settings: %v", p)
	}
	ci = teamJSON[gen.ConnectionInfo](t, c.do("GET", "/account/connection-info", nil))
	if *ci.Sftp.Port != 2200 || ci.Ftp == nil || !ci.Ftp.Enabled || ci.Webdav.Enabled {
		t.Fatalf("connection info 2: %+v", ci)
	}
}

func TestTeamInviteAndMemberLifecycle(t *testing.T) {
	w := teamSeed(t)
	m := w.login("mastera")

	// Projects with ceilings.
	tp := teamJSON[gen.TeamProjectList](t, m.do("GET", "/team/projects", nil))
	if len(tp.Items) != 2 {
		t.Fatalf("team projects: %+v", tp)
	}
	profiles := map[string]gen.Profile{}
	for _, it := range tp.Items {
		profiles[*it.Project.Code] = it.CeilingProfile
	}
	if profiles["a1"] != gen.ProfileContributor || profiles["a2"] != gen.ProfileReadOnly {
		t.Fatalf("ceilings: %v", profiles)
	}

	// Invite with defaults.
	rec := m.do("POST", "/team/members", gen.InviteMemberRequest{Email: "new.person@a.test", DisplayName: "New Person"})
	expect(t, rec, 201, "")
	mem := teamJSON[gen.TeamMember](t, rec)
	if mem.Status != gen.UserStatusInvited || mem.Username != "new.person" || mem.Invitation == nil || mem.Invitation.Expired ||
		mem.Access == nil || mem.Access.Mode != gen.AllClientProjects || len(mem.Access.Projects) != 2 || *mem.ClientRole != gen.Member {
		t.Fatalf("invited: %s", rec.Body)
	}
	if len(mem.AllowedProtocols) != 2 { // defaults to the client's protocols
		t.Fatalf("protocols: %v", mem.AllowedProtocols)
	}
	id := mem.Id.String()
	if w.e.auditCount("account.team.member.invited", id) != 1 || w.e.auditCount("account.invitation.sent", id) != 1 {
		t.Fatal("invite audits missing")
	}
	if n := w.e.count(`SELECT count(*) FROM app.email_outbox WHERE template='invitation_client' AND to_address='new.person@a.test'`); n != 1 {
		t.Fatalf("outbox rows: %d", n)
	}
	if n := w.e.count(`SELECT count(*) FROM app.one_time_tokens WHERE purpose='invite' AND user_id=$1`, mustPG(id)); n != 1 {
		t.Fatalf("tokens: %d", n)
	}
	expect(t, m.do("POST", "/team/members", gen.InviteMemberRequest{Email: "new.person@a.test", DisplayName: "Dup"}), 409, "email_taken")
	expect(t, m.do("POST", "/team/members", gen.InviteMemberRequest{Email: "bad", DisplayName: "X"}), 400, "validation_failed")
	expect(t, m.do("POST", "/team/members", gen.InviteMemberRequest{Email: "x@a.test", DisplayName: "X", AllowedProtocols: &[]gen.Protocol{gen.ProtocolWebdav}}), 400, "exceeds_ceiling")

	// Selected access: ceiling enforced, foreign project is 404.
	sel := func(p pgtype.UUID, prof gen.Profile) *gen.MemberAccessWrite {
		return &gen.MemberAccessWrite{Mode: gen.Selected, Projects: &[]struct {
			Permissions *[]gen.Permission `json:"permissions,omitempty"`
			Profile     gen.Profile       `json:"profile"`
			ProjectId   gen.Uuid          `json:"project_id"`
		}{{Profile: prof, ProjectId: p.Bytes}}}
	}
	expect(t, m.do("POST", "/team/members", gen.InviteMemberRequest{Email: "y@a.test", DisplayName: "Y", Access: sel(w.projA2, gen.ProfileFull)}), 400, "exceeds_ceiling")
	expect(t, m.do("POST", "/team/members", gen.InviteMemberRequest{Email: "y@a.test", DisplayName: "Y", Access: sel(w.projB, gen.ProfileReadOnly)}), 404, "not_found")
	rec = m.do("POST", "/team/members", gen.InviteMemberRequest{Email: "y@a.test", DisplayName: "Y", Access: sel(w.projA1, gen.ProfileReadOnly)})
	expect(t, rec, 201, "")
	y := teamJSON[gen.TeamMember](t, rec)
	if y.Access.Mode != gen.Selected || len(y.Access.Projects) != 1 || y.Access.Projects[0].Profile != gen.ProfileReadOnly {
		t.Fatalf("selected: %s", rec.Body)
	}

	// Audit failure rolls the invite back.
	before := w.e.count(`SELECT count(*) FROM app.users`)
	w.e.writer.fail.Store(true)
	expect(t, m.do("POST", "/team/members", gen.InviteMemberRequest{Email: "z@a.test", DisplayName: "Z"}), 503, "audit_unavailable")
	w.e.writer.fail.Store(false)
	if w.e.count(`SELECT count(*) FROM app.users`) != before || w.e.count(`SELECT count(*) FROM app.email_outbox WHERE to_address='z@a.test'`) != 0 {
		t.Fatal("invite not rolled back")
	}

	// List, search, get.
	lst := teamJSON[gen.TeamMemberPage](t, m.do("GET", "/team/members", nil))
	if len(lst.Items) != 4 {
		t.Fatalf("members: %d", len(lst.Items))
	}
	one := teamJSON[gen.TeamMemberPage](t, m.do("GET", "/team/members?limit=2", nil))
	if len(one.Items) != 2 || one.NextCursor == nil {
		t.Fatalf("page: %+v", one)
	}
	two := teamJSON[gen.TeamMemberPage](t, m.do("GET", "/team/members?limit=2&cursor="+*one.NextCursor, nil))
	if len(two.Items) != 2 || two.NextCursor != nil {
		t.Fatalf("page 2: %+v", two)
	}
	if q := teamJSON[gen.TeamMemberPage](t, m.do("GET", "/team/members?q=membera", nil)); len(q.Items) != 1 {
		t.Fatalf("search: %+v", q)
	}
	expect(t, m.do("GET", "/team/members/"+w.memberA, nil), 200, "")

	// Update, with rollback.
	expect(t, m.do("PATCH", "/team/members/"+w.memberA, gen.UpdateMemberRequest{DisplayName: ptr("Renamed"), Email: ptr("renamed@a.test")}), 200, "")
	if w.audits("account.team.member.updated") != 1 || !w.spy.has("changed:"+w.memberA) {
		t.Fatal("update audit or propagation missing")
	}
	w.e.writer.fail.Store(true)
	expect(t, m.do("PATCH", "/team/members/"+w.memberA, gen.UpdateMemberRequest{DisplayName: ptr("Nope")}), 503, "audit_unavailable")
	w.e.writer.fail.Store(false)
	expect(t, m.do("PATCH", "/team/members/"+w.memberA, gen.UpdateMemberRequest{Email: ptr("not an email")}), 400, "validation_failed")

	// Protocols: cannot exceed the client's.
	expect(t, m.do("PUT", "/team/members/"+w.memberA+"/protocols", gen.SetProtocolsRequest{AllowedProtocols: []gen.Protocol{gen.ProtocolFtp}}), 400, "exceeds_ceiling")
	expect(t, m.do("PUT", "/team/members/"+w.memberA+"/protocols", gen.SetProtocolsRequest{AllowedProtocols: []gen.Protocol{gen.ProtocolFtps, gen.ProtocolSftp, gen.ProtocolSftp}}), 200, "")
	if w.e.auditCount("account.user.protocols.changed", w.memberA) != 1 {
		t.Fatal("protocols audit missing")
	}
	w.e.writer.fail.Store(true)
	expect(t, m.do("PUT", "/team/members/"+w.memberA+"/protocols", gen.SetProtocolsRequest{AllowedProtocols: []gen.Protocol{}}), 503, "audit_unavailable")
	w.e.writer.fail.Store(false)

	// Access: narrow, ceiling, rollback.
	expect(t, m.do("PUT", "/team/members/"+w.memberA+"/access", sel(w.projA2, gen.ProfileContributor)), 400, "exceeds_ceiling")
	expect(t, m.do("PUT", "/team/members/"+w.memberA+"/access", sel(w.projB, gen.ProfileReadOnly)), 404, "not_found")
	w.e.writer.fail.Store(true)
	expect(t, m.do("PUT", "/team/members/"+w.memberA+"/access", sel(w.projA1, gen.ProfileReadOnly)), 503, "audit_unavailable")
	w.e.writer.fail.Store(false)
	if w.e.count(`SELECT count(*) FROM app.client_member_access WHERE user_id=$1`, mustPG(w.memberA)) != 0 {
		t.Fatal("access not rolled back")
	}
	rec = m.do("PUT", "/team/members/"+w.memberA+"/access", sel(w.projA1, gen.ProfileReadOnly))
	expect(t, rec, 200, "")
	if tm := teamJSON[gen.TeamMember](t, rec); tm.Access.Mode != gen.Selected || len(tm.Access.Projects) != 1 {
		t.Fatalf("access: %s", rec.Body)
	}
	if w.audits("account.team.access.changed") != 1 {
		t.Fatal("access audit missing")
	}
	expect(t, m.do("PUT", "/team/members/"+w.memberA+"/access", &gen.MemberAccessWrite{Mode: gen.AllClientProjects}), 200, "")
	if w.e.count(`SELECT count(*) FROM app.client_member_access WHERE user_id=$1 AND revoked_at IS NULL`, mustPG(w.memberA)) != 0 {
		t.Fatal("rows remain after switching to all")
	}

	// Suspend: sessions die, propagation, rollback, reactivate.
	mc := w.login("membera")
	w.e.writer.fail.Store(true)
	expect(t, m.do("POST", "/team/members/"+w.memberA+"/suspend", gen.SuspendRequest{}), 503, "audit_unavailable")
	w.e.writer.fail.Store(false)
	expect(t, mc.do("GET", "/auth/session", nil), 200, "")
	expect(t, m.do("POST", "/team/members/"+w.memberA+"/suspend", gen.SuspendRequest{Reason: ptr("left the company")}), 200, "")
	if w.status(w.memberA) != "suspended" || !w.spy.has("suspended:"+w.memberA) || w.audits("account.team.member.suspended") != 1 {
		t.Fatal("suspend effects missing")
	}
	expect(t, mc.do("GET", "/auth/session", nil), 401, "unauthenticated")
	expect(t, w.e.client().login("membera", strongPW), 401, "invalid_credentials")
	expect(t, m.do("POST", "/team/members/"+w.memberA+"/reactivate", nil), 200, "")
	if w.status(w.memberA) != "active" || w.audits("account.team.member.reactivated") != 1 {
		t.Fatal("reactivate effects missing")
	}

	// Password reset email and invitation resend.
	expect(t, m.do("POST", "/team/members/"+w.memberA+"/password-reset", nil), 202, "")
	if w.audits("auth.password.reset.requested") != 1 || w.e.count(`SELECT count(*) FROM app.email_outbox WHERE template='password_reset'`) != 1 {
		t.Fatal("reset effects missing")
	}
	expect(t, m.do("POST", "/team/members/"+w.memberA+"/invitation", nil), 409, "invalid_state")
	expect(t, m.do("POST", "/team/members/"+id+"/password-reset", nil), 409, "invalid_state")
	w.e.writer.fail.Store(true)
	expect(t, m.do("POST", "/team/members/"+id+"/invitation", nil), 503, "audit_unavailable")
	w.e.writer.fail.Store(false)
	expect(t, m.do("POST", "/team/members/"+id+"/invitation", nil), 202, "")
	if w.e.count(`SELECT count(*) FROM app.email_outbox WHERE template='invitation_client' AND to_address='new.person@a.test'`) != 2 ||
		w.e.count(`SELECT count(*) FROM app.one_time_tokens WHERE purpose='invite' AND user_id=$1 AND used_at IS NULL`, mustPG(id)) != 1 {
		t.Fatal("resend effects missing")
	}

	// The master cannot act on themself.
	expect(t, m.do("DELETE", "/team/members/"+w.masterA, nil), 409, "master_protected")
	expect(t, m.do("POST", "/team/members/"+w.masterA+"/suspend", gen.SuspendRequest{}), 409, "master_protected")

	// Remove: deactivated, hidden from the list, sessions revoked.
	w.e.writer.fail.Store(true)
	expect(t, m.do("DELETE", "/team/members/"+w.memberA, nil), 503, "audit_unavailable")
	w.e.writer.fail.Store(false)
	expect(t, m.do("DELETE", "/team/members/"+w.memberA, nil), 204, "")
	if w.status(w.memberA) != "deactivated" || w.audits("account.team.member.removed") != 1 {
		t.Fatal("remove effects missing")
	}
	expect(t, m.do("GET", "/team/members/"+w.memberA, nil), 404, "not_found")
}

func TestTeamMemberAndClientIsolation(t *testing.T) {
	w := teamSeed(t)
	mem := w.login("membera")
	mb := w.login("masterb")
	adm := w.e.createUser(userSpec{username: "root", password: strongPW})
	_ = adm
	root := w.e.client()
	expect(t, root.login("root", strongPW), 200, "")

	// A plain member has no team capabilities; neither does the admin.
	for _, c := range []*client{mem, root} {
		expect(t, c.do("GET", "/team/members", nil), 404, "not_found")
		expect(t, c.do("GET", "/team/projects", nil), 404, "not_found")
		expect(t, c.do("POST", "/team/members", gen.InviteMemberRequest{Email: "q@a.test", DisplayName: "Q"}), 404, "not_found")
		expect(t, c.do("POST", "/team/transfer-master", gen.TransferMasterRequest{TargetUserId: mustPG(w.memberA).Bytes, Password: strongPW}), 404, "not_found")
	}
	expect(t, root.do("GET", "/activity", nil), 404, "not_found")
	if w.e.count(`SELECT count(*) FROM audit.events WHERE event_type='security.access.denied'`) == 0 {
		t.Fatal("no denial audit")
	}

	// Client B's master can never touch client A's members.
	target := w.memberA
	expect(t, mb.do("GET", "/team/members/"+target, nil), 404, "not_found")
	expect(t, mb.do("PATCH", "/team/members/"+target, gen.UpdateMemberRequest{DisplayName: ptr("Hacked")}), 404, "not_found")
	expect(t, mb.do("DELETE", "/team/members/"+target, nil), 404, "not_found")
	expect(t, mb.do("POST", "/team/members/"+target+"/suspend", gen.SuspendRequest{}), 404, "not_found")
	expect(t, mb.do("POST", "/team/members/"+target+"/reactivate", nil), 404, "not_found")
	expect(t, mb.do("POST", "/team/members/"+target+"/password-reset", nil), 404, "not_found")
	expect(t, mb.do("POST", "/team/members/"+target+"/invitation", nil), 404, "not_found")
	expect(t, mb.do("PUT", "/team/members/"+target+"/protocols", gen.SetProtocolsRequest{AllowedProtocols: []gen.Protocol{}}), 404, "not_found")
	expect(t, mb.do("PUT", "/team/members/"+target+"/access", &gen.MemberAccessWrite{Mode: gen.AllClientProjects}), 404, "not_found")
	expect(t, mb.do("GET", "/team/members/"+ids.String(ids.NewUUID()), nil), 404, "not_found")
	lst := teamJSON[gen.TeamMemberPage](t, mb.do("GET", "/team/members", nil))
	for _, it := range lst.Items {
		if it.Client.Name != "Birch" {
			t.Fatalf("foreign member listed: %+v", it)
		}
	}
	// B cannot hand its master role to A's member, nor see A's projects.
	expect(t, mb.do("POST", "/auth/reauth", gen.ReauthenticateJSONRequestBody{Password: strongPW}), 200, "")
	expect(t, mb.do("POST", "/team/transfer-master", gen.TransferMasterRequest{TargetUserId: mustPG(target).Bytes, Password: strongPW}), 404, "not_found")
	tp := teamJSON[gen.TeamProjectList](t, mb.do("GET", "/team/projects", nil))
	if len(tp.Items) != 1 || *tp.Items[0].Project.Code != "b1" {
		t.Fatalf("B projects: %+v", tp)
	}
	if w.status(target) != "active" {
		t.Fatal("A's member was changed")
	}
	// Nothing leaked into A's data.
	if w.audits("account.team.member.suspended") != 0 || w.audits("account.team.member.removed") != 0 {
		t.Fatal("foreign mutation was audited as done")
	}
}

func TestTeamTransferMaster(t *testing.T) {
	w := teamSeed(t)
	m := w.login("mastera")
	body := gen.TransferMasterRequest{TargetUserId: mustPG(w.memberA).Bytes, Password: strongPW}
	// The body password is the step-up: no prior /auth/reauth is needed.
	expect(t, m.do("POST", "/team/transfer-master", gen.TransferMasterRequest{TargetUserId: mustPG(w.masterA).Bytes, Password: strongPW}), 400, "validation_failed")
	expect(t, m.do("POST", "/team/transfer-master", gen.TransferMasterRequest{TargetUserId: mustPG(w.mB1).Bytes, Password: strongPW}), 404, "not_found")
	expect(t, m.do("POST", "/team/transfer-master", gen.TransferMasterRequest{TargetUserId: mustPG(w.memberA).Bytes, Password: "wrong password here"}), 400, "validation_failed")
	w.e.writer.fail.Store(true)
	expect(t, m.do("POST", "/team/transfer-master", body), 503, "audit_unavailable")
	w.e.writer.fail.Store(false)
	roles := func() (string, string) {
		var a, b string
		_ = w.e.pool.QueryRow(context.Background(), `SELECT client_role FROM app.users WHERE id=$1`, mustPG(w.masterA)).Scan(&a)
		_ = w.e.pool.QueryRow(context.Background(), `SELECT client_role FROM app.users WHERE id=$1`, mustPG(w.memberA)).Scan(&b)
		return a, b
	}
	if a, b := roles(); a != "master" || b != "member" {
		t.Fatalf("not rolled back: %s %s", a, b)
	}
	expect(t, m.do("POST", "/team/transfer-master", body), 204, "")
	if a, b := roles(); a != "member" || b != "master" {
		t.Fatalf("roles: %s %s", a, b)
	}
	var protos []string
	_ = w.e.pool.QueryRow(context.Background(), `SELECT allowed_protocols FROM app.users WHERE id=$1`, mustPG(w.memberA)).Scan(&protos)
	slices.Sort(protos)
	if !slices.Equal(protos, []string{"ftps", "sftp"}) {
		t.Fatalf("new master protocols %v, want the client's set", protos)
	}
	if n := w.e.count(`SELECT count(*) FROM app.users WHERE client_id=$1 AND client_role='master' AND status<>'deactivated'`, w.clientA); n != 1 {
		t.Fatalf("masters: %d", n)
	}
	if w.audits("account.client.master.transferred") != 1 || !w.spy.has("changed:"+w.masterA) || !w.spy.has("changed:"+w.memberA) {
		t.Fatal("transfer audit or propagation missing")
	}
	// The old master lost the team capabilities at once; the new one has them.
	expect(t, m.do("GET", "/team/members", nil), 404, "not_found")
	nm := w.login("membera")
	expect(t, nm.do("GET", "/team/members", nil), 200, "")
}

func TestTeamActivity(t *testing.T) {
	w := teamSeed(t)
	m, mem, mb := w.login("mastera"), w.login("membera"), w.login("masterb")
	expect(t, m.do("POST", "/team/members", gen.InviteMemberRequest{Email: "act@a.test", DisplayName: "Act"}), 201, "")

	typesOf := func(rec *httptest.ResponseRecorder) map[string]int {
		expect(t, rec, 200, "")
		for _, bad := range []string{"source_ip", "user_agent", "\"ip\"", "192.0.2"} {
			if strings.Contains(rec.Body.String(), bad) {
				t.Fatalf("activity leaks %q: %s", bad, rec.Body)
			}
		}
		out := map[string]int{}
		for _, it := range teamJSON[gen.ActivityPage](t, rec).Items {
			out[it.EventType]++
		}
		return out
	}
	mt := typesOf(m.do("GET", "/activity", nil))
	if mt["auth.login.succeeded"] != 2 || mt["account.team.member.invited"] != 1 || mt["account.invitation.sent"] != 0 || len(mt) != 2 {
		t.Fatalf("master activity: %v", mt) // master and member of A, not B
	}
	memT := typesOf(mem.do("GET", "/activity", nil))
	if memT["auth.login.succeeded"] != 1 || len(memT) != 1 {
		t.Fatalf("member activity: %v", memT)
	}
	bt := typesOf(mb.do("GET", "/activity", nil))
	if bt["auth.login.succeeded"] != 1 || len(bt) != 1 {
		t.Fatalf("B activity: %v", bt)
	}
	// Filters, user_id honoured for the master only, paging.
	if x := typesOf(m.do("GET", "/activity?user_id="+w.memberA, nil)); x["auth.login.succeeded"] != 1 || len(x) != 1 {
		t.Fatalf("user filter: %v", x)
	}
	if x := typesOf(mem.do("GET", "/activity?user_id="+w.masterA, nil)); x["auth.login.succeeded"] != 1 || len(x) != 1 {
		t.Fatalf("member user filter: %v", x)
	}
	if x := typesOf(m.do("GET", "/activity?category=account", nil)); len(x) != 1 || x["account.team.member.invited"] != 1 {
		t.Fatalf("category: %v", x)
	}
	p1 := teamJSON[gen.ActivityPage](t, m.do("GET", "/activity?limit=2", nil))
	if len(p1.Items) != 2 || p1.NextCursor == nil {
		t.Fatalf("page 1: %+v", p1)
	}
	p2 := teamJSON[gen.ActivityPage](t, m.do("GET", "/activity?limit=2&cursor="+*p1.NextCursor, nil))
	if len(p2.Items) != 1 || p2.NextCursor != nil || p2.Items[0].Id == p1.Items[0].Id || p2.Items[0].Id == p1.Items[1].Id {
		t.Fatalf("page 2: %+v", p2)
	}
	expect(t, m.do("GET", "/activity?category=bogus", nil), 400, "")
	expect(t, m.do("GET", "/activity?cursor=@@", nil), 400, "validation_failed")
}

func TestTeamNotifications(t *testing.T) {
	w := teamSeed(t)
	c, mb := w.login("membera"), w.login("masterb")
	q := store.Queries(w.e.pool)
	mk := func(user string, typ string, payload string) pgtype.UUID {
		id := ids.NewUUID()
		if err := q.InsertNotification(context.Background(), sqlc.InsertNotificationParams{ID: id, UserID: mustPG(user), Type: typ, Payload: []byte(payload)}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	n1 := mk(w.memberA, "share.downloaded", `{"link":"/files"}`)
	n2 := mk(w.memberA, "custom.thing", `{"title":"Hello","body":"World"}`)
	other := mk(w.masterB, "quota.warning", `{}`)
	t.Cleanup(func() { _, _ = w.e.pool.Exec(context.Background(), `DELETE FROM app.notifications`) })

	page := teamJSON[gen.NotificationPage](t, c.do("GET", "/notifications", nil))
	if len(page.Items) != 2 || page.UnreadCount != 2 || page.Items[0].Id != gen.Uuid(n2.Bytes) || page.Items[0].Title != "Hello" || *page.Items[1].Link != "/files" {
		t.Fatalf("list: %+v", page)
	}
	one := teamJSON[gen.NotificationPage](t, c.do("GET", "/notifications?limit=1", nil))
	if len(one.Items) != 1 || one.NextCursor == nil {
		t.Fatalf("paging: %+v", one)
	}
	if nx := teamJSON[gen.NotificationPage](t, c.do("GET", "/notifications?limit=1&cursor="+*one.NextCursor, nil)); len(nx.Items) != 1 || nx.NextCursor != nil {
		t.Fatalf("paging 2: %+v", nx)
	}
	expect(t, c.do("POST", "/notifications/"+ids.String(other)+"/read", nil), 404, "not_found")
	expect(t, mb.do("POST", "/notifications/"+ids.String(n1)+"/read", nil), 404, "not_found")
	expect(t, c.do("POST", "/notifications/"+ids.String(n1)+"/read", nil), 204, "")
	if p := teamJSON[gen.NotificationPage](t, c.do("GET", "/notifications?unread_only=true", nil)); len(p.Items) != 1 || p.UnreadCount != 1 {
		t.Fatalf("unread: %+v", p)
	}
	expect(t, c.do("POST", "/notifications/read-all", gen.MarkAllReadRequest{}), 204, "")
	if p := teamJSON[gen.NotificationPage](t, c.do("GET", "/notifications", nil)); p.UnreadCount != 0 || p.Items[0].ReadAt == nil {
		t.Fatalf("after read-all: %+v", p)
	}
	if p := teamJSON[gen.NotificationPage](t, mb.do("GET", "/notifications", nil)); p.UnreadCount != 1 {
		t.Fatalf("other user's notification was marked: %+v", p)
	}

	// Preferences: locked-on items cannot be disabled; role relevance.
	prefs := teamJSON[gen.NotificationPreferences](t, c.do("GET", "/account/notification-preferences", nil))
	if !*prefs.EmailOnShareDownload || !*prefs.EmailOnNewIpLogin || prefs.EmailOnMalwareDetected != nil || prefs.EmailOnAuditMismatch != nil {
		t.Fatalf("prefs: %+v", prefs)
	}
	expect(t, c.do("PUT", "/account/notification-preferences", gen.NotificationPreferences{EmailOnNewIpLogin: ptr(false)}), 400, "validation_failed")
	expect(t, c.do("PUT", "/account/notification-preferences", gen.NotificationPreferences{EmailOnAuditMismatch: ptr(false)}), 400, "validation_failed")
	rec := c.do("PUT", "/account/notification-preferences", gen.NotificationPreferences{EmailOnShareDownload: ptr(false), EmailOnMalwareDetected: ptr(false)})
	expect(t, rec, 200, "")
	prefs = teamJSON[gen.NotificationPreferences](t, c.do("GET", "/account/notification-preferences", nil))
	if *prefs.EmailOnShareDownload || !*prefs.EmailOnUploadRequestReceived || !*prefs.EmailOnNewIpLogin {
		t.Fatalf("prefs after: %+v", prefs)
	}
	var mal bool
	_ = w.e.pool.QueryRow(context.Background(), `SELECT email_on_malware_detected FROM app.notification_preferences WHERE user_id=$1`, mustPG(w.memberA)).Scan(&mal)
	if !mal {
		t.Fatal("a member changed an administrator-only preference")
	}
}
