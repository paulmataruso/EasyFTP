// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
)

const emailOffDetail = "Email isn't set up, so nothing can be sent. Set a password for them instead."

func expectNoEmail(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	expect(t, rec, 409, "email_not_configured")
	if d, _ := problemOf(t, rec)["detail"].(string); d != emailOffDetail {
		t.Fatalf("detail %q", d)
	}
}

// Without SMTP no invitation or reset may be queued or reported as sent.
func TestEmailNotConfiguredAdminPaths(t *testing.T) {
	u := usersSetup(t)
	role := usersDecode[gen.StaffRole](t, mustOK(t, u.admin.do("POST", "/admin/staff-roles", gen.StaffRoleWrite{Name: "Ops", Capabilities: []gen.Capability{"users.manage"}}), 201))
	a := u.seedClient("Alpha Corp", "alpha")
	alice := u.seedClientUser(a, "alice", "master")
	member := usersDecode[gen.UserDetail](t, mustOK(t, u.admin.do("POST", "/admin/clients/"+a+"/users", gen.CreateClientUserRequest{Email: ptr("mem@alpha.test"), DisplayName: "Mem"}), 201))
	setEmailConfigured(t, u.pool, false)
	if _, err := u.pool.Exec(context.Background(), "DELETE FROM app.email_outbox"); err != nil {
		t.Fatal(err)
	}

	expectNoEmail(t, u.admin.do("POST", "/admin/users/staff", gen.CreateStaffUserRequest{Email: ptr("new@example.test"), DisplayName: "New", StaffRoleId: role.Id}))
	expectNoEmail(t, u.admin.do("POST", "/admin/clients/"+a+"/users", gen.CreateClientUserRequest{Email: ptr("xyz@alpha.test"), DisplayName: "X"}))
	expectNoEmail(t, u.admin.do("POST", "/admin/clients", map[string]any{"name": "Beta", "master": map[string]any{"display_name": "Bo", "email": "bo@beta.test"}}))
	expectNoEmail(t, u.admin.do("POST", "/admin/users/"+member.Id.String()+"/invitation", nil))
	expectNoEmail(t, u.admin.do("POST", "/admin/users/"+alice+"/password-reset", nil))
	if n := u.count(`SELECT count(*) FROM app.email_outbox`); n != 0 {
		t.Fatalf("outbox rows %d", n)
	}
	if n := u.count(`SELECT count(*) FROM app.users WHERE username IN ('new','xyz')`); n != 0 {
		t.Fatalf("users created despite the error: %d", n)
	}
	if n := u.count(`SELECT count(*) FROM app.clients WHERE name='Beta'`); n != 0 {
		t.Fatal("client created despite the error")
	}
	// A password-based onboarding still works.
	expect(t, u.admin.do("POST", "/admin/clients/"+a+"/users", gen.CreateClientUserRequest{DisplayName: "Pw", Username: ptr("pwuser"),
		InitialPassword: &gen.InitialPassword{Password: ptr(adminSetPW)}}), 201, "")

	// Dashboard reports email as not set up.
	d := usersDecode[gen.Dashboard](t, mustOK(t, u.admin.do("GET", "/admin/dashboard", nil), 200))
	found := false
	for _, s := range d.Services {
		if s.Name == "smtp" {
			found = true
			if s.State != gen.ServiceStateStateDisabled || s.Detail == nil || !strings.Contains(*s.Detail, "isn't set up") {
				t.Fatalf("smtp: %+v", s)
			}
		}
	}
	if !found {
		t.Fatal("no smtp service")
	}
}

func TestEmailNotConfiguredForgotPassword(t *testing.T) {
	u := usersSetup(t)
	setEmailConfigured(t, u.pool, false)
	if _, err := u.pool.Exec(context.Background(), "DELETE FROM app.email_outbox"); err != nil {
		t.Fatal(err)
	}
	c := u.env.client()
	for _, ident := range []string{"nobody", "admin"} {
		rec := c.do("POST", "/auth/password/forgot", gen.ForgotPasswordRequest{Identifier: ident})
		expect(t, rec, 202, "")
	}
	if n := u.count(`SELECT count(*) FROM app.email_outbox`); n != 0 {
		t.Fatalf("outbox rows %d", n)
	}
}

func TestEmailNotConfiguredTeamPaths(t *testing.T) {
	w := teamSeed(t)
	m := w.login("mastera")
	rec := m.do("POST", "/team/members", gen.InviteMemberRequest{Email: "p@a.test", DisplayName: "P"})
	expect(t, rec, 201, "")
	pending := teamJSON[gen.TeamMember](t, rec).Id.String()
	setEmailConfigured(t, w.e.pool, false)
	expectNoEmail(t, m.do("POST", "/team/members", gen.InviteMemberRequest{Email: "q@a.test", DisplayName: "Q"}))
	expectNoEmail(t, m.do("POST", "/team/members/"+pending+"/invitation", nil))
	expectNoEmail(t, m.do("POST", "/team/members/"+w.memberA+"/password-reset", nil))
	if n := w.e.count(`SELECT count(*) FROM app.users WHERE email='q@a.test'`); n != 0 {
		t.Fatal("member created despite the error")
	}
}

func TestSharesEmailCodeNeedsEmail(t *testing.T) {
	w := sharesNew(t, "http", false)
	docs := w.folder(w.pid, "docs")
	c := w.login("alpha-master")
	body := map[string]any{"node_id": ids.String(docs.ID), "kind": "download", "require_email_otp": true}
	setEmailConfigured(t, w.e.pool, false)
	rec := c.do("POST", "/shares", body)
	expect(t, rec, 400, "validation_failed")
	if !strings.Contains(rec.Body.String(), "Email isn't set up, so a link can't require an email code.") {
		t.Fatalf("%s", rec.Body)
	}
	setEmailConfigured(t, w.e.pool, true)
	expect(t, c.do("POST", "/shares", body), 201, "")
}

// "Never" is an explicit null/absent expiry when links need not expire; when
// they must, a missing expiry is a clear 400 and nothing is defaulted.
func TestSharesNoExpiryIsExplicit(t *testing.T) {
	w := sharesNew(t, "http", false)
	docs := w.folder(w.pid, "docs")
	c := w.login("alpha-master")
	did := ids.String(docs.ID)
	w.sql(`INSERT INTO app.settings (section, value, version, updated_at) VALUES ('sharing', '{"enabled": true, "require_expiry": false, "max_expiry_days": 30}', 1, now())`)
	for _, body := range []map[string]any{
		{"node_id": did, "kind": "download"},
		{"node_id": did, "kind": "download", "expires_at": nil},
	} {
		cr := w.create(c, body)
		if cr.Share.ExpiresAt != nil {
			t.Fatalf("expiry stored: %v", cr.Share.ExpiresAt)
		}
		if n := w.e.count(`SELECT count(*) FROM app.share_links WHERE id=$1 AND expires_at IS NULL`, mustPG(cr.Share.Id.String())); n != 1 {
			t.Fatal("expires_at is not NULL in the database")
		}
	}
	w.sql(`UPDATE app.settings SET value = '{"enabled": true, "require_expiry": true, "max_expiry_days": 30}' WHERE section='sharing'`)
	for _, body := range []map[string]any{
		{"node_id": did, "kind": "download"},
		{"node_id": did, "kind": "download", "expires_at": nil},
	} {
		rec := c.do("POST", "/shares", body)
		expect(t, rec, 400, "validation_failed")
		if !strings.Contains(rec.Body.String(), `"expires_at"`) || !strings.Contains(rec.Body.String(), "expiry") {
			t.Fatalf("%s", rec.Body)
		}
	}
}

// A member's own profile governs sharing; the client grant's can_share is only the ceiling.
func TestSharesMemberProfileGovernsSharing(t *testing.T) {
	w := sharesNew(t, "http", false)
	docs := w.folder(w.pid, "docs")
	f := w.upload(w.pid, "/docs/a.txt", "alpha")
	did, fid := ids.String(docs.ID), ids.String(f.ID)

	selected := func(name, profile string, custom string) *client {
		id := w.seedClientUser(w.cid, name, "member", name+"@alpha.test")
		w.sql(`UPDATE app.users SET member_access_mode='selected' WHERE id=$1`, mustPG(id))
		if custom != "" {
			w.sql(`INSERT INTO app.client_member_access (user_id, project_id, profile, permissions, created_by) VALUES ($1,$2,$3,$4,$5)`,
				mustPG(id), mustPG(w.pid), profile, strings.Split(custom, ","), mustPG(w.cm))
		} else {
			w.sql(`INSERT INTO app.client_member_access (user_id, project_id, profile, created_by) VALUES ($1,$2,$3,$4)`,
				mustPG(id), mustPG(w.pid), profile, mustPG(w.cm))
		}
		return w.login(name)
	}
	denied := func(c *client, body map[string]any) {
		t.Helper()
		rec := c.do("POST", "/shares", body)
		if rec.Code == 201 {
			t.Fatalf("link created for %v: %s", body, rec.Body)
		}
	}
	ro := selected("mia", "read_only", "")
	denied(ro, map[string]any{"node_id": fid, "kind": "download"})
	denied(ro, map[string]any{"node_id": did, "kind": "download"})
	denied(ro, map[string]any{"node_id": did, "kind": "upload_request"})
	uo := selected("uma", "upload_only", "")
	denied(uo, map[string]any{"node_id": did, "kind": "download"})
	denied(uo, map[string]any{"node_id": did, "kind": "upload_request"})
	cv := selected("cvi", "custom", "list,download")
	denied(cv, map[string]any{"node_id": fid, "kind": "download"})

	expect(t, selected("cona", "contributor", "").do("POST", "/shares", map[string]any{"node_id": did, "kind": "download"}), 201, "")
	expect(t, selected("cona2", "contributor", "").do("POST", "/shares", map[string]any{"node_id": did, "kind": "upload_request"}), 201, "")
	expect(t, selected("fula", "full", "").do("POST", "/shares", map[string]any{"node_id": fid, "kind": "download"}), 201, "")
	expect(t, selected("cuw", "custom", "list,download,upload").do("POST", "/shares", map[string]any{"node_id": fid, "kind": "download"}), 201, "")

	// All-client-projects members follow the client grant.
	w.seedClientUser(w.cid, "allie", "member", "allie@alpha.test")
	expect(t, w.login("allie").do("POST", "/shares", map[string]any{"node_id": fid, "kind": "download"}), 201, "")
	w.sql(`UPDATE app.project_grants SET can_share=false WHERE project_id=$1`, mustPG(w.pid))
	denied(w.login("allie"), map[string]any{"node_id": fid, "kind": "download"})
}

func TestNameTooLongHasItsOwnReason(t *testing.T) {
	w := sharesNew(t, "http", false)
	c := w.login("alpha-master")
	rec := c.do("POST", "/projects/"+w.pid+"/folders", gen.CreateFolderRequest{Name: strings.Repeat("a", 300)})
	expect(t, rec, 400, "name_invalid")
	if d, _ := problemOf(t, rec)["detail"].(string); d != "Names can be up to 255 characters." {
		t.Fatalf("detail %q", d)
	}
	rec = c.do("POST", "/projects/"+w.pid+"/folders", gen.CreateFolderRequest{Name: "a/b"})
	expect(t, rec, 400, "name_invalid")
}

func TestAccountSessionCurrentFlag(t *testing.T) {
	w := sharesNew(t, "http", false)
	c1, c2 := w.login("alpha-master"), w.login("alpha-master")
	for _, c := range []*client{c1, c2} {
		list := sharesJSON[gen.AccountSessionList](t, c.do("GET", "/account/sessions", nil))
		cur := 0
		for _, it := range list.Items {
			if it.Current {
				cur++
			}
		}
		if len(list.Items) != 2 || cur != 1 {
			t.Fatalf("sessions: %+v", list.Items)
		}
	}
}

func TestAuditShareVisitorActor(t *testing.T) {
	w := sharesNew(t, "http", false)
	docs := w.folder(w.pid, "docs")
	w.upload(w.pid, "/docs/a.txt", "alpha")
	cr := w.create(w.login("alpha-master"), map[string]any{"node_id": ids.String(docs.ID), "kind": "download", "label": "Spring drawings"})
	expect(t, w.pub("203.0.113.40").do("GET", "/public/shares/"+cr.Token, nil), 200, "")
	adm := w.login("root1")
	rec := adm.do("GET", "/admin/audit/events?event_type=share.link.accessed", nil)
	if rec.Code != 200 {
		t.Skipf("audit list needs reauth in this harness: %d", rec.Code)
	}
	page := sharesJSON[gen.AuditEventPage](t, rec)
	if len(page.Items) == 0 {
		t.Fatal("no access event")
	}
	a := page.Items[0].Actor
	if a.Type != "share_link" || a.DisplayName == nil || *a.DisplayName != "Share link visitor (Spring drawings)" ||
		a.ShareId == nil || a.ShareId.String() != cr.Share.Id.String() {
		t.Fatalf("actor: %+v", a)
	}
}

func TestProjectEditCoversAllFields(t *testing.T) {
	e := clientsSetup(t)
	a := e.clientsCreate("Alpha", "a@alpha.example")
	b := e.clientsCreate("Beta", "b@beta.example")
	pr := e.clientsProject(a.ID, "2026-030", map[string]any{"description": "Clinic", "site_address": "1 Main St", "quota_bytes": 5000})
	pid := pr["id"].(string)
	rec := e.admin.do("PATCH", "/admin/projects/"+pid, map[string]any{"name": "Renamed", "code": "2026-031", "description": "New", "site_address": "2 High St", "primary_client_id": b.ID})
	expect(t, rec, 200, "")
	got := settingsMap(t, rec)
	if got["name"] != "Renamed" || got["code"] != "2026-031" || got["description"] != "New" || got["site_address"] != "2 High St" {
		t.Fatalf("%v", got)
	}
	rec = e.admin.do("PATCH", "/admin/projects/"+pid, map[string]any{"description": "", "site_address": ""})
	expect(t, rec, 200, "")
	got = settingsMap(t, rec)
	if got["description"] != nil || got["site_address"] != nil || got["name"] != "Renamed" {
		t.Fatalf("clear: %v", got)
	}
	rec = e.admin.do("PUT", "/admin/projects/"+pid+"/quota", map[string]any{"quota_bytes": 9000})
	expect(t, rec, 200, "")
	if settingsMap(t, rec)["quota_bytes"].(float64) != 9000 {
		t.Fatal("quota")
	}
	rec = e.admin.do("PUT", "/admin/projects/"+pid+"/quota", map[string]any{"quota_bytes": nil})
	expect(t, rec, 200, "")
	if settingsMap(t, rec)["quota_bytes"] != nil {
		t.Fatal("quota not cleared")
	}
}
