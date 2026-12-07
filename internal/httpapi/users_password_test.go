// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
)

const adminSetPW = "another long passphrase 77"

// problemFields returns the field names of a validation problem.
func problemFields(t *testing.T, body map[string]any) []string {
	t.Helper()
	var out []string
	errs, _ := body["errors"].([]any)
	for _, e := range errs {
		if m, ok := e.(map[string]any); ok {
			out = append(out, m["field"].(string))
		}
	}
	return out
}

func expectField(t *testing.T, u *usersEnvT, method, path string, body any, field string) {
	t.Helper()
	rec := u.admin.do(method, path, body)
	expect(t, rec, 400, "validation_failed")
	for _, f := range problemFields(t, problemOf(t, rec)) {
		if f == field {
			return
		}
	}
	t.Fatalf("no error on field %q: %s", field, rec.Body)
}

func (u *usersEnvT) auditMeta(event, objectID, key string) string {
	var v *string
	if err := u.pool.QueryRow(context.Background(),
		`SELECT metadata->>$3 FROM audit.events WHERE event_type=$1 AND object_id=$2 ORDER BY recorded_at DESC LIMIT 1`, event, mustPG(objectID), key).Scan(&v); err != nil {
		u.t.Fatal(err)
	}
	if v == nil {
		return ""
	}
	return *v
}

func TestCreateClientWithInitialPassword(t *testing.T) {
	u := usersSetup(t)
	rec := u.admin.do("POST", "/admin/clients", map[string]any{"name": "Pw Corp",
		"master": map[string]any{"display_name": "Pat", "username": "pat.master",
			"initial_password": map[string]any{"password": adminSetPW, "must_change_password": false}}})
	expect(t, rec, 201, "")
	d := usersDecode[gen.ClientDetail](t, rec)
	if d.Master == nil || d.Master.Status != gen.UserStatusActive || d.Master.Username != "pat.master" || (d.InvitationPending != nil && *d.InvitationPending) {
		t.Fatalf("%+v", d.Master)
	}
	mid := d.Master.Id.String()
	if u.count(`SELECT count(*) FROM app.email_outbox`) != 0 {
		t.Fatal("an email was queued")
	}
	if u.auditCount("account.invitation.sent", mid) != 0 || u.count(`SELECT count(*) FROM app.one_time_tokens WHERE user_id=$1`, mustPG(mid)) != 0 {
		t.Fatal("invitation artefacts exist")
	}
	if u.auditCount("account.user.created", mid) != 1 || u.auditMeta("account.user.created", mid, "onboarding") != "password" ||
		u.auditMeta("account.user.created", mid, "must_change_password") != "false" {
		t.Fatal("created audit metadata")
	}
	if !u.spy.has("changed:" + mid) {
		t.Fatal("no UserChanged")
	}
	c := u.env.client()
	c.ip = "192.0.2.77"
	lr := c.login("pat.master", adminSetPW)
	expect(t, lr, 200, "")
	if usersDecode[gen.SessionInfo](t, lr).User.MustChangePassword {
		t.Fatal("must_change_password should be false")
	}

	// default: must change at next sign-in; email-less needs a username; email given still works.
	rec = u.admin.do("POST", "/admin/clients", map[string]any{"name": "Pw Two",
		"master": map[string]any{"display_name": "Quinn", "email": "quinn@two.example", "initial_password": map[string]any{"password": adminSetPW}}})
	expect(t, rec, 201, "")
	d2 := usersDecode[gen.ClientDetail](t, rec)
	if d2.Master.Username != "quinn" || d2.Master.Status != gen.UserStatusActive {
		t.Fatalf("%+v", d2.Master)
	}
	c2 := u.env.client()
	c2.ip = "192.0.2.78"
	if !usersDecode[gen.SessionInfo](t, c2.login("quinn", adminSetPW)).User.MustChangePassword {
		t.Fatal("must_change_password should default to true")
	}
	if u.count(`SELECT count(*) FROM app.email_outbox`) != 0 {
		t.Fatal("an email was queued")
	}

	// validation
	expectField(t, u, "POST", "/admin/clients", map[string]any{"name": "NoUser",
		"master": map[string]any{"display_name": "X", "initial_password": map[string]any{"password": adminSetPW}}}, "master.username")
	expectField(t, u, "POST", "/admin/clients", map[string]any{"name": "Weak",
		"master": map[string]any{"display_name": "X", "username": "weak.user", "initial_password": map[string]any{"password": "tooshort"}}}, "master.initial_password.password")
	expectField(t, u, "POST", "/admin/clients", map[string]any{"name": "NoMail",
		"master": map[string]any{"display_name": "X"}}, "master.email")

	// invite path unchanged
	rec = u.admin.do("POST", "/admin/clients", map[string]any{"name": "Inv Corp",
		"master": map[string]any{"display_name": "Ivy", "email": "ivy@inv.example"}})
	expect(t, rec, 201, "")
	iid := usersDecode[gen.ClientDetail](t, rec).Master.Id.String()
	if u.outboxCount("invitation_client", "ivy@inv.example") != 1 || u.auditCount("account.invitation.sent", iid) != 1 ||
		u.auditMeta("account.user.created", iid, "onboarding") != "invitation" || u.status(iid) != "invited" {
		t.Fatal("invite path changed")
	}
}

func TestReplaceClientMasterWithInitialPassword(t *testing.T) {
	u := usersSetup(t)
	cid := u.seedClient("Repl", "repl")
	u.seedClientUser(cid, "oldmaster", "master")
	rec := u.admin.do("PUT", "/admin/clients/"+cid+"/master", map[string]any{"password": strongPW,
		"new_master": map[string]any{"display_name": "Newbie", "username": "newbie",
			"initial_password": map[string]any{"password": adminSetPW}}})
	expect(t, rec, 200, "")
	var st string
	if err := u.pool.QueryRow(context.Background(), `SELECT status FROM app.users WHERE username='newbie'`).Scan(&st); err != nil || st != "active" {
		t.Fatalf("status %q %v", st, err)
	}
	if u.count(`SELECT count(*) FROM app.email_outbox`) != 0 {
		t.Fatal("an email was queued")
	}
	expect(t, u.env.client().login("newbie", adminSetPW), 200, "")
}

func TestCreateUsersWithInitialPassword(t *testing.T) {
	u := usersSetup(t)
	cid := u.seedClient("Team Co", "teamco")
	u.seedClientUser(cid, "boss", "master")
	pw := map[string]any{"password": adminSetPW}

	// client member without email
	path := "/admin/clients/" + cid + "/users"
	rec := u.admin.do("POST", path, map[string]any{"display_name": "Mem", "username": "mem.one", "initial_password": pw})
	expect(t, rec, 201, "")
	mid := usersDecode[gen.UserDetail](t, rec).Id.String()
	if u.status(mid) != "active" || u.outboxCount("invitation_client", "") != 0 || u.count(`SELECT count(*) FROM app.email_outbox`) != 0 ||
		u.auditCount("account.invitation.sent", mid) != 0 || u.auditMeta("account.user.created", mid, "must_change_password") != "true" {
		t.Fatal("member not created as active/no-invite")
	}
	expect(t, u.env.client().login("mem.one", adminSetPW), 200, "")
	expectField(t, u, "POST", path, map[string]any{"display_name": "M", "initial_password": pw}, "username")
	expectField(t, u, "POST", path, map[string]any{"display_name": "M", "username": "mem.two", "initial_password": map[string]any{"password": "tooshort"}}, "initial_password.password")
	expectField(t, u, "POST", path, map[string]any{"display_name": "M"}, "email")

	// staff
	role := usersDecode[gen.StaffRole](t, mustOK(t, u.admin.do("POST", "/admin/staff-roles", gen.StaffRoleWrite{Name: "Ops", Capabilities: []gen.Capability{"users.manage"}}), 201))
	rec = u.admin.do("POST", "/admin/users/staff", map[string]any{"display_name": "Stf", "username": "stf.one", "staff_role_id": role.Id.String(),
		"initial_password": map[string]any{"password": adminSetPW, "must_change_password": false}})
	expect(t, rec, 201, "")
	sid := usersDecode[gen.UserDetail](t, rec).Id.String()
	if u.status(sid) != "active" || u.count(`SELECT count(*) FROM app.email_outbox`) != 0 {
		t.Fatal("staff not active/no-mail")
	}
	lr := u.env.client().login("stf.one", adminSetPW)
	expect(t, lr, 200, "")
	if usersDecode[gen.SessionInfo](t, lr).User.MustChangePassword {
		t.Fatal("must_change flag ignored")
	}
	expectField(t, u, "POST", "/admin/users/staff", map[string]any{"display_name": "S", "staff_role_id": role.Id.String(), "initial_password": pw}, "username")
	expectField(t, u, "POST", "/admin/users/staff", map[string]any{"display_name": "S", "username": "stf.two", "staff_role_id": role.Id.String(),
		"initial_password": map[string]any{"password": "tooshort"}}, "initial_password.password")
	expectField(t, u, "POST", "/admin/users/staff", map[string]any{"display_name": "S", "staff_role_id": role.Id.String()}, "email")
}

func TestSetUserPassword(t *testing.T) {
	u := usersSetup(t)
	cid := u.seedClient("Setpw", "setpw")
	u.seedClientUser(cid, "boss", "master")
	rec := u.admin.do("POST", "/admin/clients/"+cid+"/users", gen.CreateClientUserRequest{Email: ptr("inv@setpw.test"), DisplayName: "Inv"})
	expect(t, rec, 201, "")
	id := usersDecode[gen.UserDetail](t, rec).Id.String()
	if u.status(id) != "invited" {
		t.Fatal("not invited")
	}
	path := "/admin/users/" + id + "/password"

	expectField(t, u, "PUT", path, map[string]any{"password": "tooshort"}, "password")
	expect(t, u.admin.do("PUT", path, map[string]any{"password": adminSetPW}), 204, "")
	if u.status(id) != "active" {
		t.Fatal("not activated")
	}
	if u.auditCount("account.user.password.set_by_admin", id) != 1 ||
		u.auditMeta("account.user.password.set_by_admin", id, "activated") != "true" ||
		u.auditMeta("account.user.password.set_by_admin", id, "must_change_password") != "true" {
		t.Fatal("audit")
	}
	if u.count(`SELECT count(*) FROM app.one_time_tokens WHERE user_id=$1 AND purpose='invite' AND used_at IS NULL`, mustPG(id)) != 0 {
		t.Fatal("invitation token still open")
	}
	if !u.spy.has("changed:" + id) {
		t.Fatal("no UserChanged")
	}
	c := u.env.client()
	c.ip = "192.0.2.91"
	lr := c.login("inv@setpw.test", adminSetPW)
	if lr.Code != 200 {
		lr = c.login(strings.Split("inv@setpw.test", "@")[0], adminSetPW)
	}
	expect(t, lr, 200, "")
	if !usersDecode[gen.SessionInfo](t, lr).User.MustChangePassword {
		t.Fatal("must change expected")
	}

	// a second set ends the existing session and clears must-change when asked
	expect(t, c.do("GET", "/auth/session", nil), 200, "")
	expect(t, u.admin.do("PUT", path, map[string]any{"password": adminSetPW + "x", "must_change_password": false}), 204, "")
	expect(t, c.do("GET", "/auth/session", nil), 401, "")
	if u.auditMeta("account.user.password.set_by_admin", id, "activated") != "false" {
		t.Fatal("activated should be false the second time")
	}
	c2 := u.env.client()
	c2.ip = "192.0.2.92"
	if usersDecode[gen.SessionInfo](t, c2.login("inv", adminSetPW+"x")).User.MustChangePassword {
		t.Fatal("must_change should be false")
	}

	// suspended stays suspended
	susp := u.seedClientUser(cid, "susp", "member")
	expect(t, u.admin.do("POST", "/admin/users/"+susp+"/suspend", gen.SuspendRequest{}), 200, "")
	expect(t, u.admin.do("PUT", "/admin/users/"+susp+"/password", map[string]any{"password": adminSetPW}), 204, "")
	if u.status(susp) != "suspended" {
		t.Fatal("status changed")
	}

	// 404: unknown, admin target, self
	expect(t, u.admin.do("PUT", "/admin/users/"+ids.String(ids.NewUUID())+"/password", map[string]any{"password": adminSetPW}), 404, "not_found")
	expect(t, u.admin.do("PUT", "/admin/users/"+u.adminID+"/password", map[string]any{"password": adminSetPW}), 404, "not_found")
	staff := u.seedStaff("selfmgr", "staff.manage", "users.manage")
	sc := u.login("selfmgr")
	expect(t, sc.do("PUT", "/admin/users/"+staff+"/password", map[string]any{"password": adminSetPW}), 404, "not_found")
	expect(t, sc.do("PUT", "/admin/users/"+u.adminID+"/password", map[string]any{"password": adminSetPW}), 404, "not_found")

	// authz: capability by kind
	u.seedStaff("onlyusers", "users.manage")
	ou := u.login("onlyusers")
	expect(t, ou.do("PUT", "/admin/users/"+staff+"/password", map[string]any{"password": adminSetPW}), 404, "not_found")
	expect(t, ou.do("PUT", "/admin/users/"+id+"/password", map[string]any{"password": adminSetPW}), 204, "")
	u.seedStaff("nocap2")
	expect(t, u.login("nocap2").do("PUT", "/admin/users/"+id+"/password", map[string]any{"password": adminSetPW}), 404, "not_found")
}

func TestSessionFeaturesEmailConfigured(t *testing.T) {
	u := usersSetup(t)
	setEmailConfigured(t, u.pool, false)
	cid := u.seedClient("Feat", "feat")
	u.seedClientUser(cid, "boss", "master")
	u.seedStaff("fstaff", "users.manage")

	features := func(username string) gen.SessionInfo {
		c := u.env.client()
		c.ip = "192.0.2.150"
		return usersDecode[gen.SessionInfo](t, mustOK(t, c.login(username, strongPW), 200))
	}
	if f := features("fstaff").Features.EmailConfigured; f == nil || *f {
		t.Fatalf("staff, unconfigured: %v", f)
	}
	if f := features("boss").Features.EmailConfigured; f == nil || *f {
		t.Fatalf("client, unconfigured: %v", f)
	}
	if d := features("boss").Features.TrashRetentionDays; d == nil || *d != 30 {
		t.Fatalf("client trash_retention_days default: %v", d)
	}
	if rec := u.env.client().do("GET", "/meta", nil); usersDecode[gen.Meta](t, mustOK(t, rec, 200)).PasswordResetAvailable == nil || *usersDecode[gen.Meta](t, rec).PasswordResetAvailable {
		t.Fatal("meta password_reset_available must be false without email")
	}
	if pe := features("boss").Features.ProtocolsEnabled; pe != nil {
		t.Fatalf("client must not get protocols_enabled: %v", *pe)
	}
	if pe := features("fstaff").Features.ProtocolsEnabled; pe == nil || !slices.Equal(*pe, []gen.Protocol{"sftp", "ftps", "webdav"}) {
		t.Fatalf("staff protocols_enabled (defaults): %v", pe)
	}
	if pe := features("admin").Features.ProtocolsEnabled; pe == nil || len(*pe) != 3 {
		t.Fatalf("admin protocols_enabled: %v", pe)
	}
	setEmailConfigured(t, u.pool, true)
	if f := features("fstaff").Features.EmailConfigured; f == nil || !*f {
		t.Fatalf("staff, configured: %v", f)
	}
	if f := features("admin").Features.EmailConfigured; f == nil || !*f {
		t.Fatalf("admin, configured: %v", f)
	}
	if f := features("boss").Features.EmailConfigured; f == nil || !*f {
		t.Fatalf("client, configured: %v", f)
	}
	if _, err := u.pool.Exec(context.Background(), `INSERT INTO app.settings (section, value, version, updated_at)
VALUES ('retention', '{"trash_days":14}', 1, now())`); err != nil {
		t.Fatal(err)
	}
	if d := features("boss").Features.TrashRetentionDays; d == nil || *d != 14 {
		t.Fatalf("client trash_retention_days: %v", d)
	}
	if rec := u.env.client().do("GET", "/meta", nil); usersDecode[gen.Meta](t, mustOK(t, rec, 200)).PasswordResetAvailable == nil || !*usersDecode[gen.Meta](t, rec).PasswordResetAvailable {
		t.Fatal("meta password_reset_available must be true with email")
	}
}
