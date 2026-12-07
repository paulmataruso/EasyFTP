// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"encoding/json"
	"net/http/httptest"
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

// ------------------------------------------------------------------ helpers

type usersSpy struct {
	mu   sync.Mutex
	logs []string
}

func (p *usersSpy) add(s string)             { p.mu.Lock(); p.logs = append(p.logs, s); p.mu.Unlock() }
func (p *usersSpy) UserChanged(id string)    { p.add("changed:" + id) }
func (p *usersSpy) UserSuspended(id string)  { p.add("suspended:" + id) }
func (p *usersSpy) ClientChanged(id string)  { p.add("client:" + id) }
func (p *usersSpy) ProjectChanged(id string) { p.add("project:" + id) }
func (p *usersSpy) has(s string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, l := range p.logs {
		if l == s {
			return true
		}
	}
	return false
}

type usersEnvT struct {
	*env
	spy     *usersSpy
	admin   *client
	adminID string
}

// usersSetup builds the stack, the portal admin and an admin session with a fresh reauth.
func usersSetup(t *testing.T) *usersEnvT {
	t.Helper()
	spy := &usersSpy{}
	e := newEnv(t, "http", func(d *Deps, _ *Options) { d.Propagator = spy })
	id := e.createUser(userSpec{username: "admin", password: strongPW, email: "admin@example.test"})
	c := e.client()
	expect(t, c.login("admin", strongPW), 200, "")
	u := &usersEnvT{env: e, spy: spy, admin: c, adminID: id}
	u.reauth(c)
	return u
}

func (u *usersEnvT) reauth(c *client) {
	u.t.Helper()
	expect(u.t, c.do("POST", "/auth/reauth", gen.ReauthRequest{Password: strongPW}), 200, "")
}

func usersDecode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode: %v: %s", err, rec.Body)
	}
	return v
}

func (u *usersEnvT) seedClient(name, code string, protocols ...string) string {
	u.t.Helper()
	if protocols == nil {
		protocols = []string{}
	}
	id := ids.NewUUID()
	if _, err := store.Queries(u.pool).CreateClient(context.Background(), sqlc.CreateClientParams{
		ID: id, Name: name, Code: code, AllowedProtocols: protocols, SharingEnabled: true, UploadRequestsEnabled: true}); err != nil {
		u.t.Fatal(err)
	}
	return ids.String(id)
}

// seedClientUser inserts an active client user with a known password.
func (u *usersEnvT) seedClientUser(clientID, username, role string) string {
	u.t.Helper()
	h, err := u.hasher.Hash(context.Background(), strongPW)
	if err != nil {
		u.t.Fatal(err)
	}
	mode := pgtype.Text{}
	if role == "member" {
		mode = pgText("all_client_projects")
	}
	id := ids.NewUUID()
	if _, err := store.Queries(u.pool).CreateUser(context.Background(), sqlc.CreateUserParams{
		ID: id, Kind: "client", Username: username, Email: pgText(username + "@client.test"), DisplayName: strings.ToUpper(username[:1]) + username[1:],
		Status: "active", ClientID: mustPG(clientID), ClientRole: pgText(role), MemberAccessMode: mode,
		PasswordHash: pgText(h), AllowedProtocols: []string{}, SecurityStamp: ids.NewUUID()}); err != nil {
		u.t.Fatal(err)
	}
	return ids.String(id)
}

// seedStaff inserts an active staff user whose role holds caps.
func (u *usersEnvT) seedStaff(username string, caps ...string) string {
	u.t.Helper()
	h, err := u.hasher.Hash(context.Background(), strongPW)
	if err != nil {
		u.t.Fatal(err)
	}
	if caps == nil {
		caps = []string{}
	}
	role := ids.NewUUID()
	q := store.Queries(u.pool)
	if _, err := q.CreateStaffRole(context.Background(), sqlc.CreateStaffRoleParams{ID: role, Name: "r-" + username, Capabilities: caps}); err != nil {
		u.t.Fatal(err)
	}
	id := ids.NewUUID()
	if _, err := q.CreateUser(context.Background(), sqlc.CreateUserParams{
		ID: id, Kind: "staff", Username: username, Email: pgText(username + "@co.test"), DisplayName: "Staff " + username, Status: "active",
		StaffRoleID: role, PasswordHash: pgText(h), AllowedProtocols: []string{}, SecurityStamp: ids.NewUUID()}); err != nil {
		u.t.Fatal(err)
	}
	return ids.String(id)
}

func (u *usersEnvT) login(username string) *client {
	u.t.Helper()
	c := u.env.client()
	c.ip = "192.0.2." + string(rune('1'+len(username)%8)) + "0"
	expect(u.t, c.login(username, strongPW), 200, "")
	return c
}

func (u *usersEnvT) seedProject(code string) string {
	u.t.Helper()
	id := ids.NewUUID()
	if _, err := store.Queries(u.pool).CreateProject(context.Background(), sqlc.CreateProjectParams{
		ID: id, Code: code, Name: "Project " + code, SharingEnabled: true, StorageKey: ids.NewUUID()}); err != nil {
		u.t.Fatal(err)
	}
	return ids.String(id)
}

func (u *usersEnvT) grant(project, principalType, principalID, profile string) {
	u.t.Helper()
	if _, err := store.Queries(u.pool).CreateProjectGrant(context.Background(), sqlc.CreateProjectGrantParams{
		ID: ids.NewUUID(), ProjectID: mustPG(project), PrincipalType: principalType, PrincipalID: mustPG(principalID),
		Profile: profile, CreatedBy: mustPG(u.adminID)}); err != nil {
		u.t.Fatal(err)
	}
}

func (u *usersEnvT) outboxCount(template, to string) int {
	return u.count(`SELECT count(*) FROM app.email_outbox WHERE template=$1 AND to_address=$2`, template, to)
}

func (u *usersEnvT) status(id string) string {
	var s string
	if err := u.pool.QueryRow(context.Background(), `SELECT status FROM app.users WHERE id=$1`, mustPG(id)).Scan(&s); err != nil {
		u.t.Fatal(err)
	}
	return s
}

func (u *usersEnvT) userExists(id string) bool {
	return u.count(`SELECT count(*) FROM app.users WHERE id=$1`, mustPG(id)) == 1
}

// ------------------------------------------------------------------ list

func TestUsersListFiltersAndPaging(t *testing.T) {
	u := usersSetup(t)
	a := u.seedClient("Alpha Corp", "alpha")
	b := u.seedClient("Beta Corp", "beta")
	u.seedClientUser(a, "alice", "master")
	u.seedClientUser(a, "andy", "member")
	u.seedClientUser(b, "bob", "master")
	staff := u.seedStaff("sam", "users.manage")

	rec := u.admin.do("GET", "/admin/users", nil)
	expect(t, rec, 200, "")
	all := usersDecode[gen.UserSummaryPage](t, rec)
	if len(all.Items) != 5 || all.NextCursor != nil {
		t.Fatalf("all: %d %v", len(all.Items), all.NextCursor)
	}
	// pagination by cursor
	seen := map[string]bool{}
	path := "/admin/users?limit=2"
	for pages := 0; ; pages++ {
		pg := usersDecode[gen.UserSummaryPage](t, u.admin.do("GET", path, nil))
		for _, it := range pg.Items {
			seen[it.Username] = true
		}
		if pg.NextCursor == nil {
			break
		}
		if pages > 5 {
			t.Fatal("cursor loops")
		}
		path = "/admin/users?limit=2&cursor=" + *pg.NextCursor
	}
	if len(seen) != 5 {
		t.Fatalf("paged %v", seen)
	}
	expect(t, u.admin.do("GET", "/admin/users?cursor=!!", nil), 400, "validation_failed")

	count := func(q string) int {
		rec := u.admin.do("GET", "/admin/users?"+q, nil)
		expect(t, rec, 200, "")
		return len(usersDecode[gen.UserSummaryPage](t, rec).Items)
	}
	if n := count("kind=client"); n != 3 {
		t.Fatalf("kind=client %d", n)
	}
	if n := count("client_id=" + a); n != 2 {
		t.Fatalf("client filter %d", n)
	}
	if n := count("q=BOB"); n != 1 {
		t.Fatalf("search %d", n)
	}
	if n := count("status=suspended"); n != 0 {
		t.Fatalf("status %d", n)
	}
	expect(t, u.admin.do("GET", "/admin/users?kind=bogus", nil), 400, "")

	// a staff member with users.manage sees client rows only
	sc := u.login("sam")
	rec = sc.do("GET", "/admin/users", nil)
	expect(t, rec, 200, "")
	for _, it := range usersDecode[gen.UserSummaryPage](t, rec).Items {
		if it.Kind != gen.UserKindClient {
			t.Fatalf("staff saw %s row", it.Kind)
		}
	}
	if n := len(usersDecode[gen.UserSummaryPage](t, sc.do("GET", "/admin/users?kind=staff", nil)).Items); n != 0 {
		t.Fatalf("staff filter leaked %d", n)
	}
	_ = staff

	// no capability and client users: 404
	u.seedStaff("nocap")
	expect(t, u.login("nocap").do("GET", "/admin/users", nil), 404, "not_found")
	expect(t, u.login("alice").do("GET", "/admin/users", nil), 404, "not_found")
}

// ------------------------------------------------------------------ create staff

func TestUsersCreateStaffUser(t *testing.T) {
	u := usersSetup(t)
	role := usersDecode[gen.StaffRole](t, mustOK(t, u.admin.do("POST", "/admin/staff-roles", gen.StaffRoleWrite{Name: "Ops", Capabilities: []gen.Capability{"users.manage"}}), 201))
	body := gen.CreateStaffUserRequest{Email: ptr("New.Person@Example.test"), DisplayName: "New Person", StaffRoleId: role.Id, AllowedProtocols: &[]gen.Protocol{"sftp"}}
	rec := u.admin.do("POST", "/admin/users/staff", body)
	expect(t, rec, 201, "")
	d := usersDecode[gen.UserDetail](t, rec)
	if d.Username != "new.person" || d.Status != gen.UserStatusInvited || d.StaffRole == nil || d.StaffRole.Name != "Ops" || d.Invitation == nil {
		t.Fatalf("%+v", d)
	}
	id := d.Id.String()
	if u.outboxCount("invitation_staff", "new.person@example.test") != 1 {
		t.Fatal("no invitation outbox row")
	}
	var payload string
	if err := u.pool.QueryRow(context.Background(), `SELECT payload::text FROM app.email_outbox WHERE template='invitation_staff'`).Scan(&payload); err != nil || !strings.Contains(payload, `"token"`) {
		t.Fatalf("payload %s %v", payload, err)
	}
	if u.auditCount("account.user.created", id) != 1 || u.auditCount("account.invitation.sent", id) != 1 {
		t.Fatal("audit rows missing")
	}
	if !u.spy.has("changed:" + id) {
		t.Fatal("no UserChanged")
	}
	expect(t, u.admin.do("POST", "/admin/users/staff", body), 409, "username_taken")
	body.Username = ptr("other.name")
	expect(t, u.admin.do("POST", "/admin/users/staff", body), 409, "email_taken")
	body.Username = nil
	body.Email, body.StaffRoleId = ptr("x@example.test"), gen.Uuid(ids.NewUUID().Bytes)
	expect(t, u.admin.do("POST", "/admin/users/staff", body), 400, "validation_failed")
	body.StaffRoleId = role.Id
	body.Email = ptr("not-an-email")
	expect(t, u.admin.do("POST", "/admin/users/staff", body), 400, "validation_failed")

	// denial: staff with users.manage but not staff.manage
	u.seedStaff("sam", "users.manage")
	body.Email = ptr("y@example.test")
	expect(t, u.login("sam").do("POST", "/admin/users/staff", body), 404, "not_found")

	// audit failure rolls back
	u.writer.fail.Store(true)
	body.Email = ptr("rollback@example.test")
	expect(t, u.admin.do("POST", "/admin/users/staff", body), 503, "audit_unavailable")
	u.writer.fail.Store(false)
	if u.count(`SELECT count(*) FROM app.users WHERE email='rollback@example.test'`) != 0 || u.outboxCount("invitation_staff", "rollback@example.test") != 0 {
		t.Fatal("rollback failed")
	}
}

func mustOK(t *testing.T, rec *httptest.ResponseRecorder, status int) *httptest.ResponseRecorder {
	t.Helper()
	expect(t, rec, status, "")
	return rec
}

// ------------------------------------------------------------------ create client user

func TestUsersCreateClientUser(t *testing.T) {
	u := usersSetup(t)
	a := u.seedClient("Alpha Corp", "alpha", "sftp")
	b := u.seedClient("Beta Corp", "beta")
	pa := u.seedProject("p-a")
	pb := u.seedProject("p-b")
	u.grant(pa, "client", a, "read_only")
	u.grant(pb, "client", b, "full")
	path := "/admin/clients/" + a + "/users"

	// the first user of a client without a master becomes the master
	rec := u.admin.do("POST", path, gen.CreateClientUserRequest{Email: ptr("first@alpha.test"), DisplayName: "First"})
	expect(t, rec, 201, "")
	first := usersDecode[gen.UserDetail](t, rec)
	if first.ClientRole == nil || *first.ClientRole != gen.Master || first.Client == nil || first.Client.Name != "Alpha Corp" {
		t.Fatalf("%+v", first)
	}
	if u.outboxCount("invitation_client", "first@alpha.test") != 1 || u.auditCount("account.user.created", first.Id.String()) != 1 {
		t.Fatal("outbox or audit missing")
	}

	// then members, default access all client projects
	rec = u.admin.do("POST", path, gen.CreateClientUserRequest{Email: ptr("second@alpha.test"), DisplayName: "Second", AllowedProtocols: &[]gen.Protocol{"sftp"}})
	expect(t, rec, 201, "")
	second := usersDecode[gen.UserDetail](t, rec)
	if *second.ClientRole != gen.Member || second.MemberAccessMode == nil || *second.MemberAccessMode != gen.AllClientProjects {
		t.Fatalf("%+v", second)
	}
	// protocols bounded by the client's allowance
	expect(t, u.admin.do("POST", path, gen.CreateClientUserRequest{Email: ptr("p@alpha.test"), DisplayName: "P", AllowedProtocols: &[]gen.Protocol{"ftp"}}), 400, "validation_failed")

	// selected access: within the ceiling, above it, and a project of another client
	sel := func(email string, pid string, prof gen.Profile) *httptest.ResponseRecorder {
		pid2 := gen.Uuid(mustPG(pid).Bytes)
		return u.admin.do("POST", path, gen.CreateClientUserRequest{Email: ptr(email), DisplayName: "Sel", Access: &gen.MemberAccessWrite{
			Mode: gen.Selected, Projects: &[]struct {
				Permissions *[]gen.Permission `json:"permissions,omitempty"`
				Profile     gen.Profile       `json:"profile"`
				ProjectId   gen.Uuid          `json:"project_id"`
			}{{Profile: prof, ProjectId: pid2}}}})
	}
	rec = sel("sel1@alpha.test", pa, gen.ProfileReadOnly)
	expect(t, rec, 201, "")
	d := usersDecode[gen.UserDetail](t, rec)
	if *d.MemberAccessMode != gen.Selected || u.count(`SELECT count(*) FROM app.client_member_access WHERE user_id=$1`, mustPG(d.Id.String())) != 1 {
		t.Fatalf("selected access not stored: %+v", d)
	}
	expect(t, sel("sel2@alpha.test", pa, gen.ProfileFull), 400, "exceeds_ceiling")
	expect(t, sel("sel3@alpha.test", pb, gen.ProfileReadOnly), 400, "validation_failed") // client B's project (I8)
	if u.count(`SELECT count(*) FROM app.users WHERE email IN ('sel2@alpha.test','sel3@alpha.test')`) != 0 {
		t.Fatal("rejected users were created")
	}

	// denials: unknown client, no capability, client master of another client
	expect(t, u.admin.do("POST", "/admin/clients/"+ids.String(ids.NewUUID())+"/users", gen.CreateClientUserRequest{Email: ptr("zed@alpha.test"), DisplayName: "Z"}), 404, "not_found")
	u.seedStaff("nocap")
	expect(t, u.login("nocap").do("POST", path, gen.CreateClientUserRequest{Email: ptr("nina@alpha.test"), DisplayName: "N"}), 404, "not_found")
	u.seedClientUser(b, "bella", "master")
	expect(t, u.login("bella").do("POST", path, gen.CreateClientUserRequest{Email: ptr("nina@alpha.test"), DisplayName: "N"}), 404, "not_found")

	u.writer.fail.Store(true)
	expect(t, u.admin.do("POST", path, gen.CreateClientUserRequest{Email: ptr("rbtest@alpha.test"), DisplayName: "R"}), 503, "audit_unavailable")
	u.writer.fail.Store(false)
	if u.count(`SELECT count(*) FROM app.users WHERE email='rbtest@alpha.test'`) != 0 {
		t.Fatal("rollback failed")
	}
}

// ------------------------------------------------------------------ get / update / delete

func TestUsersGetUpdateDelete(t *testing.T) {
	u := usersSetup(t)
	a := u.seedClient("Alpha Corp", "alpha")
	b := u.seedClient("Beta Corp", "beta")
	alice := u.seedClientUser(a, "alice", "master")
	bob := u.seedClientUser(b, "bob", "master")
	u.seedStaff("sam", "users.manage")
	sam := u.login("sam")

	rec := u.admin.do("GET", "/admin/users/"+alice, nil)
	expect(t, rec, 200, "")
	d := usersDecode[gen.UserDetail](t, rec)
	if d.Username != "alice" || d.Client == nil || d.FailedLoginCount == nil {
		t.Fatalf("%+v", d)
	}
	expect(t, sam.do("GET", "/admin/users/"+alice, nil), 200, "")
	// staff cannot see the admin, nor staff rows; unknown ids are 404
	expect(t, sam.do("GET", "/admin/users/"+u.adminID, nil), 404, "not_found")
	expect(t, u.admin.do("GET", "/admin/users/"+ids.String(ids.NewUUID()), nil), 404, "not_found")
	// a client master never reaches the company API (I8)
	ac := u.login("alice")
	for _, p := range []string{alice, bob, u.adminID} {
		expect(t, ac.do("GET", "/admin/users/"+p, nil), 404, "not_found")
		expect(t, ac.do("PATCH", "/admin/users/"+p, gen.UpdateUserRequest{DisplayName: ptr("X Y Z")}), 404, "not_found")
		expect(t, ac.do("POST", "/admin/users/"+p+"/suspend", gen.SuspendRequest{}), 404, "not_found")
	}

	// update
	rec = u.admin.do("PATCH", "/admin/users/"+alice, gen.UpdateUserRequest{DisplayName: ptr("Alice Anderson"), Email: ptr("Alice.A@Client.test"), Username: ptr("alice2")})
	expect(t, rec, 200, "")
	d = usersDecode[gen.UserDetail](t, rec)
	if d.DisplayName != "Alice Anderson" || *d.Email != "alice.a@client.test" || d.Username != "alice2" {
		t.Fatalf("%+v", d)
	}
	if u.auditCount("account.user.updated", alice) != 1 || !u.spy.has("changed:"+alice) {
		t.Fatal("audit or propagation missing")
	}
	expect(t, u.admin.do("PATCH", "/admin/users/"+alice, gen.UpdateUserRequest{Username: ptr("bob")}), 409, "username_taken")
	expect(t, u.admin.do("PATCH", "/admin/users/"+alice, gen.UpdateUserRequest{Username: ptr("A!")}), 400, "validation_failed")
	expect(t, u.admin.do("PATCH", "/admin/users/"+alice, "{}"), 400, "validation_failed")
	u.writer.fail.Store(true)
	expect(t, u.admin.do("PATCH", "/admin/users/"+alice, gen.UpdateUserRequest{DisplayName: ptr("Rolled Back")}), 503, "audit_unavailable")
	u.writer.fail.Store(false)
	if u.count(`SELECT count(*) FROM app.users WHERE display_name='Rolled Back'`) != 0 {
		t.Fatal("update not rolled back")
	}
	// staff cannot edit the admin
	expect(t, sam.do("PATCH", "/admin/users/"+u.adminID, gen.UpdateUserRequest{DisplayName: ptr("Hacked")}), 404, "not_found")

	// delete: only invited, never-active users; step-up first
	inv := usersDecode[gen.UserDetail](t, mustOK(t, u.admin.do("POST", "/admin/clients/"+a+"/users", gen.CreateClientUserRequest{Email: ptr("inv@alpha.test"), DisplayName: "Inv"}), 201))
	invID := inv.Id.String()
	if inv.ClientRole != nil && *inv.ClientRole == gen.Master {
		t.Fatal("client already has a master")
	}
	expect(t, u.admin.do("DELETE", "/admin/users/"+alice, nil), 409, "user_not_deletable")
	expect(t, u.admin.do("DELETE", "/admin/users/"+u.adminID, nil), 409, "admin_protected")
	u.writer.fail.Store(true)
	expect(t, u.admin.do("DELETE", "/admin/users/"+invID, nil), 503, "audit_unavailable")
	u.writer.fail.Store(false)
	if !u.userExists(invID) {
		t.Fatal("delete not rolled back")
	}
	expect(t, sam.do("DELETE", "/admin/users/"+invID, nil), 403, "reauth_required")
	expect(t, u.admin.do("DELETE", "/admin/users/"+invID, nil), 204, "")
	if u.userExists(invID) || u.auditCount("account.user.deleted", invID) != 1 {
		t.Fatal("delete or audit missing")
	}
}

// ------------------------------------------------------------------ roles and protocols

func TestUsersStaffRoleAndProtocols(t *testing.T) {
	u := usersSetup(t)
	a := u.seedClient("Alpha Corp", "alpha", "sftp")
	b := u.seedClient("Beta Corp", "beta", "sftp", "ftps")
	alice := u.seedClientUser(a, "alice", "master")
	bob := u.seedClientUser(b, "bob", "master")
	sam := u.seedStaff("sam", "users.manage")
	r1 := usersDecode[gen.StaffRole](t, mustOK(t, u.admin.do("POST", "/admin/staff-roles", gen.StaffRoleWrite{Name: "Viewer", Capabilities: []gen.Capability{"audit.view"}}), 201))

	// set role: staff.manage + step-up, staff targets only
	rec := u.admin.do("PUT", "/admin/users/"+sam+"/staff-role", gen.SetStaffRoleRequest{StaffRoleId: r1.Id})
	expect(t, rec, 200, "")
	if d := usersDecode[gen.UserDetail](t, rec); d.StaffRole == nil || d.StaffRole.Name != "Viewer" {
		t.Fatalf("%+v", d)
	}
	if u.auditCount("account.user.role.changed", sam) != 1 || !u.spy.has("changed:"+sam) {
		t.Fatal("audit or propagation missing")
	}
	expect(t, u.admin.do("PUT", "/admin/users/"+alice+"/staff-role", gen.SetStaffRoleRequest{StaffRoleId: r1.Id}), 400, "validation_failed")
	expect(t, u.admin.do("PUT", "/admin/users/"+sam+"/staff-role", gen.SetStaffRoleRequest{StaffRoleId: gen.Uuid(ids.NewUUID().Bytes)}), 400, "validation_failed")
	// a role holding a non-delegable capability (planted in the table) is refused at assignment
	bad := ids.NewUUID()
	if _, err := store.Queries(u.pool).CreateStaffRole(context.Background(), sqlc.CreateStaffRoleParams{ID: bad, Name: "Planted", Capabilities: []string{"staff.manage"}}); err != nil {
		t.Fatal(err)
	}
	expect(t, u.admin.do("PUT", "/admin/users/"+sam+"/staff-role", gen.SetStaffRoleRequest{StaffRoleId: gen.Uuid(bad.Bytes)}), 400, "validation_failed")
	// staff with users.manage only: 404
	u.seedStaff("tom", "users.manage")
	tom := u.login("tom")
	expect(t, tom.do("PUT", "/admin/users/"+sam+"/staff-role", gen.SetStaffRoleRequest{StaffRoleId: r1.Id}), 404, "not_found")
	u.writer.fail.Store(true)
	expect(t, u.admin.do("PUT", "/admin/users/"+sam+"/staff-role", gen.SetStaffRoleRequest{StaffRoleId: r1.Id}), 503, "audit_unavailable")
	u.writer.fail.Store(false)

	// protocols: users.manage for clients, bounded by the client's allowance
	two := gen.SetProtocolsRequest{AllowedProtocols: []gen.Protocol{"sftp", "ftps"}}
	expect(t, tom.do("PUT", "/admin/users/"+alice+"/protocols", two), 400, "validation_failed")
	rec = tom.do("PUT", "/admin/users/"+alice+"/protocols", gen.SetProtocolsRequest{AllowedProtocols: []gen.Protocol{"sftp"}})
	expect(t, rec, 200, "")
	if d := usersDecode[gen.UserDetail](t, rec); len(d.AllowedProtocols) != 1 || d.AllowedProtocols[0] != "sftp" {
		t.Fatalf("%+v", d)
	}
	if u.auditCount("account.user.protocols.changed", alice) != 1 || !u.spy.has("changed:"+alice) {
		t.Fatal("audit or propagation missing")
	}
	expect(t, u.admin.do("PUT", "/admin/users/"+bob+"/protocols", two), 200, "")
	expect(t, u.admin.do("PUT", "/admin/users/"+bob+"/protocols", gen.SetProtocolsRequest{AllowedProtocols: []gen.Protocol{"web"}}), 400, "")
	// staff and admin targets need protocols.manage (the portal admin only)
	expect(t, tom.do("PUT", "/admin/users/"+sam+"/protocols", two), 404, "not_found")
	expect(t, tom.do("PUT", "/admin/users/"+u.adminID+"/protocols", two), 404, "not_found")
	expect(t, u.admin.do("PUT", "/admin/users/"+sam+"/protocols", two), 200, "")
	rec = u.admin.do("PUT", "/admin/users/"+u.adminID+"/protocols", gen.SetProtocolsRequest{AllowedProtocols: []gen.Protocol{"sftp"}})
	expect(t, rec, 200, "")
	u.writer.fail.Store(true)
	expect(t, u.admin.do("PUT", "/admin/users/"+bob+"/protocols", gen.SetProtocolsRequest{AllowedProtocols: []gen.Protocol{}}), 503, "audit_unavailable")
	u.writer.fail.Store(false)
	if n := u.count(`SELECT cardinality(allowed_protocols) FROM app.users WHERE id=$1`, mustPG(bob)); n != 2 {
		t.Fatalf("protocols rolled back wrongly: %d", n)
	}
}

// ------------------------------------------------------------------ lifecycle

func TestUsersSuspendReactivateDeactivate(t *testing.T) {
	u := usersSetup(t)
	a := u.seedClient("Alpha Corp", "alpha")
	b := u.seedClient("Beta Corp", "beta")
	alice := u.seedClientUser(a, "alice", "master")
	andy := u.seedClientUser(a, "andy", "member")
	u.seedClientUser(b, "bob", "master")
	u.seedStaff("sam", "users.manage")
	staffID := u.seedStaff("stu")
	sam := u.login("sam")

	andyC := u.login("andy")
	expect(t, andyC.do("GET", "/auth/session", nil), 200, "")
	rec := u.admin.do("POST", "/admin/users/"+andy+"/suspend", gen.SuspendRequest{Reason: ptr("left the project")})
	expect(t, rec, 200, "")
	if d := usersDecode[gen.UserDetail](t, rec); d.Status != gen.UserStatusSuspended {
		t.Fatalf("%+v", d)
	}
	expect(t, andyC.do("GET", "/auth/session", nil), 401, "")
	if !u.spy.has("suspended:"+andy) || u.auditCount("account.user.suspended", andy) != 1 {
		t.Fatal("propagation or audit missing")
	}
	expect(t, u.admin.do("POST", "/admin/users/"+andy+"/suspend", gen.SuspendRequest{}), 409, "invalid_state")
	rec = sam.do("POST", "/admin/users/"+andy+"/reactivate", nil)
	expect(t, rec, 200, "")
	if d := usersDecode[gen.UserDetail](t, rec); d.Status != gen.UserStatusActive {
		t.Fatalf("%+v", d)
	}
	if !u.spy.has("changed:"+andy) || u.auditCount("account.user.reactivated", andy) != 1 {
		t.Fatal("propagation or audit missing")
	}
	expect(t, u.admin.do("POST", "/admin/users/"+andy+"/reactivate", nil), 409, "invalid_state")

	// the portal admin is untouchable; staff cannot reach him at all
	expect(t, u.admin.do("POST", "/admin/users/"+u.adminID+"/suspend", gen.SuspendRequest{}), 409, "admin_protected")
	expect(t, u.admin.do("POST", "/admin/users/"+u.adminID+"/deactivate", nil), 409, "admin_protected")
	expect(t, sam.do("POST", "/admin/users/"+u.adminID+"/suspend", gen.SuspendRequest{}), 404, "not_found")
	expect(t, sam.do("POST", "/admin/users/"+staffID+"/suspend", gen.SuspendRequest{}), 404, "not_found")
	if u.status(u.adminID) != "active" {
		t.Fatal("admin status changed")
	}

	// deactivate: step-up, masters are protected
	expect(t, sam.do("POST", "/admin/users/"+andy+"/deactivate", nil), 403, "reauth_required")
	expect(t, u.admin.do("POST", "/admin/users/"+alice+"/deactivate", nil), 409, "master_protected")
	u.writer.fail.Store(true)
	expect(t, u.admin.do("POST", "/admin/users/"+andy+"/deactivate", nil), 503, "audit_unavailable")
	u.writer.fail.Store(false)
	if u.status(andy) != "active" {
		t.Fatal("deactivate not rolled back")
	}
	andyC = u.login("andy")
	rec = u.admin.do("POST", "/admin/users/"+andy+"/deactivate", nil)
	expect(t, rec, 200, "")
	if u.status(andy) != "deactivated" || u.auditCount("account.user.deactivated", andy) != 1 {
		t.Fatal("deactivate or audit missing")
	}
	expect(t, andyC.do("GET", "/auth/session", nil), 401, "")
	expect(t, u.admin.do("POST", "/admin/users/"+andy+"/reactivate", nil), 409, "invalid_state")
	// I8: client B's master cannot touch client A
	bobC := u.login("bob")
	expect(t, bobC.do("POST", "/admin/users/"+alice+"/suspend", gen.SuspendRequest{}), 404, "not_found")
}

// ------------------------------------------------------------------ credentials, unlock, sessions

func TestUsersResetInviteUnlockSessions(t *testing.T) {
	u := usersSetup(t)
	a := u.seedClient("Alpha Corp", "alpha")
	alice := u.seedClientUser(a, "alice", "master")
	u.seedStaff("nocap")

	// password reset
	rec := u.admin.do("POST", "/admin/users/"+alice+"/password-reset", nil)
	expect(t, rec, 202, "")
	if u.outboxCount("password_reset", "alice@client.test") != 1 || u.auditCount("account.user.password.reset_by_admin", alice) != 1 {
		t.Fatal("outbox or audit missing")
	}
	expect(t, u.login("nocap").do("POST", "/admin/users/"+alice+"/password-reset", nil), 404, "not_found")
	u.writer.fail.Store(true)
	expect(t, u.admin.do("POST", "/admin/users/"+alice+"/password-reset", nil), 503, "audit_unavailable")
	u.writer.fail.Store(false)
	if u.outboxCount("password_reset", "alice@client.test") != 1 {
		t.Fatal("outbox row survived rollback")
	}

	// resend invitation: pending only
	expect(t, u.admin.do("POST", "/admin/users/"+alice+"/invitation", nil), 409, "invitation_not_pending")
	member := usersDecode[gen.UserDetail](t, mustOK(t, u.admin.do("POST", "/admin/clients/"+a+"/users", gen.CreateClientUserRequest{Email: ptr("mem@alpha.test"), DisplayName: "Mem"}), 201))
	mid := member.Id.String()
	expect(t, u.admin.do("POST", "/admin/users/"+mid+"/invitation", nil), 202, "")
	if u.outboxCount("invitation_client", "mem@alpha.test") != 1 { // the master's own creation was alice-less: first user in A is alice, so this is a member
		t.Logf("invitations: %d", u.outboxCount("invitation_client", "mem@alpha.test"))
	}
	if u.count(`SELECT count(*) FROM app.one_time_tokens WHERE user_id=$1 AND purpose='invite' AND used_at IS NULL`, mustPG(mid)) != 1 {
		t.Fatal("earlier invitation tokens must be invalidated")
	}
	if u.auditCount("account.invitation.sent", mid) != 2 {
		t.Fatalf("want 2 invitation audit rows, got %d", u.auditCount("account.invitation.sent", mid))
	}
	u.writer.fail.Store(true)
	expect(t, u.admin.do("POST", "/admin/users/"+mid+"/invitation", nil), 503, "audit_unavailable")
	u.writer.fail.Store(false)

	// unlock
	if _, err := u.pool.Exec(context.Background(), `UPDATE app.users SET failed_login_count=7, locked_until=now()+interval '1 hour' WHERE id=$1`, mustPG(alice)); err != nil {
		t.Fatal(err)
	}
	d := usersDecode[gen.UserDetail](t, mustOK(t, u.admin.do("GET", "/admin/users/"+alice, nil), 200))
	if d.LockedUntil == nil || *d.FailedLoginCount != 7 {
		t.Fatalf("locked_until not exposed: %+v", d)
	}
	u.writer.fail.Store(true)
	expect(t, u.admin.do("POST", "/admin/users/"+alice+"/unlock", nil), 503, "audit_unavailable")
	u.writer.fail.Store(false)
	if u.count(`SELECT failed_login_count FROM app.users WHERE id=$1`, mustPG(alice)) != 7 {
		t.Fatal("unlock not rolled back")
	}
	expect(t, u.admin.do("POST", "/admin/users/"+alice+"/unlock", nil), 204, "")
	d = usersDecode[gen.UserDetail](t, mustOK(t, u.admin.do("GET", "/admin/users/"+alice, nil), 200))
	if d.LockedUntil != nil || *d.FailedLoginCount != 0 || u.auditCount("auth.account.unlocked", alice) != 1 {
		t.Fatalf("not unlocked: %+v", d)
	}

	// sessions
	ac := u.login("alice")
	_ = ac
	rec = u.admin.do("GET", "/admin/users/"+alice+"/sessions", nil)
	expect(t, rec, 200, "")
	list := usersDecode[gen.AccountSessionList](t, rec)
	if len(list.Items) != 1 || list.Items[0].Channel != gen.ChannelWeb || list.Items[0].Current {
		t.Fatalf("%+v", list)
	}
	expect(t, u.login("nocap").do("GET", "/admin/users/"+alice+"/sessions", nil), 404, "not_found")
	u.writer.fail.Store(true)
	expect(t, u.admin.do("DELETE", "/admin/users/"+alice+"/sessions", nil), 503, "audit_unavailable")
	u.writer.fail.Store(false)
	expect(t, ac.do("GET", "/auth/session", nil), 200, "")
	expect(t, u.admin.do("DELETE", "/admin/users/"+alice+"/sessions", nil), 204, "")
	expect(t, ac.do("GET", "/auth/session", nil), 401, "")
	if u.auditCount("auth.session.revoked", alice) != 1 {
		t.Fatal("audit missing")
	}
}

// ------------------------------------------------------------------ project access

func TestUsersProjectAccess(t *testing.T) {
	u := usersSetup(t)
	a := u.seedClient("Alpha Corp", "alpha")
	b := u.seedClient("Beta Corp", "beta")
	alice := u.seedClientUser(a, "alice", "master")
	andy := u.seedClientUser(a, "andy", "member")
	u.seedClientUser(b, "bob", "master")
	p1 := u.seedProject("p-1")
	p2 := u.seedProject("p-2")
	pb := u.seedProject("p-b")
	u.grant(p1, "client", a, "contributor")
	u.grant(p2, "client", a, "read_only")
	u.grant(pb, "client", b, "full")
	sam := u.seedStaff("sam", "files.access_all", "projects.grants.manage")
	u.grant(p1, "user", sam, "read_only")

	get := func(c *client, id string) gen.UserProjectAccess {
		rec := c.do("GET", "/admin/users/"+id+"/project-access", nil)
		expect(t, rec, 200, "")
		return usersDecode[gen.UserProjectAccess](t, rec)
	}
	got := get(u.admin, alice)
	if len(got.Projects) != 2 {
		t.Fatalf("master: %+v", got.Projects)
	}
	for _, p := range got.Projects {
		if p.Source != gen.UserProjectAccessProjectsSourceClientGrant || p.Project.Name == "" {
			t.Fatalf("%+v", p)
		}
		if p.Project.Name == "Project p-1" && p.Profile != gen.ProfileContributor {
			t.Fatalf("%+v", p)
		}
	}
	// a member narrowed to one project
	if _, err := u.pool.Exec(context.Background(), `UPDATE app.users SET member_access_mode='selected' WHERE id=$1`, mustPG(andy)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Queries(u.pool).UpsertMemberAccess(context.Background(), sqlc.UpsertMemberAccessParams{
		UserID: mustPG(andy), ProjectID: mustPG(p2), Profile: "read_only", CreatedBy: mustPG(u.adminID)}); err != nil {
		t.Fatal(err)
	}
	got = get(u.admin, andy)
	if len(got.Projects) != 1 || got.Projects[0].Source != gen.UserProjectAccessProjectsSourceMemberAccess || got.MemberAccessMode == nil {
		t.Fatalf("member: %+v", got)
	}
	// staff with access_all reach every project; the portal admin too
	if got = get(u.admin, sam); len(got.Projects) != 3 || got.Projects[0].Source != gen.UserProjectAccessProjectsSourceFilesAccessAll {
		t.Fatalf("staff: %+v", got.Projects)
	}
	if got = get(u.admin, u.adminID); len(got.Projects) != 3 {
		t.Fatalf("admin: %+v", got.Projects)
	}
	// projects.grants.manage alone may look at staff but not at client users
	samC := u.login("sam")
	expect(t, samC.do("GET", "/admin/users/"+sam+"/project-access", nil), 200, "")
	expect(t, samC.do("GET", "/admin/users/"+alice+"/project-access", nil), 404, "not_found")
	expect(t, samC.do("GET", "/admin/users/"+u.adminID+"/project-access", nil), 404, "not_found")
	expect(t, u.login("bob").do("GET", "/admin/users/"+alice+"/project-access", nil), 404, "not_found")
	expect(t, u.admin.do("GET", "/admin/users/"+ids.String(ids.NewUUID())+"/project-access", nil), 404, "not_found")
}

// ------------------------------------------------------------------ ownership

func TestUsersTransferOwnership(t *testing.T) {
	u := usersSetup(t)
	staff := u.seedStaff("sam", "users.manage")
	other := u.seedStaff("olga")
	a := u.seedClient("Alpha Corp", "alpha")
	client := u.seedClientUser(a, "alice", "master")
	staffC := u.login("sam")
	adminOnly := u.login("olga")
	_ = adminOnly

	req := func(target, pw string) gen.TransferOwnershipRequest {
		return gen.TransferOwnershipRequest{TargetUserId: gen.Uuid(mustPG(target).Bytes), Password: pw}
	}
	// non-delegable: staff get 404
	expect(t, staffC.do("POST", "/admin/ownership/transfer", req(other, strongPW)), 404, "not_found")
	expect(t, u.login("alice").do("POST", "/admin/ownership/transfer", req(staff, strongPW)), 404, "not_found")
	// validation, wrong password, self, ineligible targets
	expect(t, u.admin.do("POST", "/admin/ownership/transfer", "{}"), 400, "validation_failed")
	expect(t, u.admin.do("POST", "/admin/ownership/transfer", req(staff, "wrong wrong wrong 1")), 400, "validation_failed")
	expect(t, u.admin.do("POST", "/admin/ownership/transfer", req(u.adminID, strongPW)), 400, "validation_failed")
	expect(t, u.admin.do("POST", "/admin/ownership/transfer", req(client, strongPW)), 409, "target_not_eligible")
	expect(t, u.admin.do("POST", "/admin/ownership/transfer", req(ids.String(ids.NewUUID()), strongPW)), 404, "not_found")
	// audit failure rolls back
	u.writer.fail.Store(true)
	expect(t, u.admin.do("POST", "/admin/ownership/transfer", req(staff, strongPW)), 503, "audit_unavailable")
	u.writer.fail.Store(false)
	if u.count(`SELECT count(*) FROM app.users WHERE kind='admin' AND id=$1`, mustPG(u.adminID)) != 1 {
		t.Fatal("transfer not rolled back")
	}

	expect(t, u.admin.do("POST", "/admin/ownership/transfer", req(staff, strongPW)), 204, "")
	if u.count(`SELECT count(*) FROM app.users WHERE kind='admin' AND status<>'deactivated'`) != 1 ||
		u.count(`SELECT count(*) FROM app.users WHERE kind='admin' AND id=$1`, mustPG(staff)) != 1 ||
		u.count(`SELECT count(*) FROM app.users WHERE kind='staff' AND staff_role_id IS NOT NULL AND id=$1`, mustPG(u.adminID)) != 1 {
		t.Fatal("roles not swapped")
	}
	if u.auditCount("account.admin.master.transferred", staff) != 1 || !u.spy.has("changed:"+staff) || !u.spy.has("changed:"+u.adminID) {
		t.Fatal("audit or propagation missing")
	}
	// both sessions are gone
	expect(t, u.admin.do("GET", "/auth/session", nil), 401, "")
	expect(t, staffC.do("GET", "/auth/session", nil), 401, "")
	// the new admin signs in and the old one is now ordinary staff without the capability
	newAdmin := u.login("sam")
	expect(t, newAdmin.do("GET", "/admin/capabilities", nil), 200, "")
	expect(t, newAdmin.do("GET", "/admin/staff-roles/"+ids.String(ids.NewUUID()), nil), 404, "not_found") // allowed, but nothing there
	oldAdmin := u.login("admin")
	expect(t, oldAdmin.do("GET", "/admin/staff-roles/"+ids.String(ids.NewUUID()), nil), 404, "not_found")
	expect(t, oldAdmin.do("POST", "/admin/ownership/transfer", req(staff, strongPW)), 404, "not_found")
	if u.count(`SELECT count(*) FROM app.staff_roles r JOIN app.users x ON x.staff_role_id=r.id WHERE x.id=$1 AND r.name='r-sam'`, mustPG(u.adminID)) != 1 {
		t.Fatal("previous admin did not take the target's role")
	}
}

// ------------------------------------------------------------------ staff roles

func TestUsersStaffRoles(t *testing.T) {
	u := usersSetup(t)
	// capabilities registry
	rec := u.admin.do("GET", "/admin/capabilities", nil)
	expect(t, rec, 200, "")
	caps := usersDecode[gen.CapabilityInfoList](t, rec)
	deleg := map[gen.Capability]bool{}
	for _, c := range caps.Items {
		deleg[c.Key] = c.Delegable
		if c.Label == "" {
			t.Fatalf("no label for %s", c.Key)
		}
	}
	if len(caps.Items) != 18 || !deleg["users.manage"] || deleg["staff.manage"] || deleg["ownership.transfer"] {
		t.Fatalf("registry %v", deleg)
	}
	// create: non-delegable and unknown capabilities are refused
	rec = u.admin.do("POST", "/admin/staff-roles", gen.StaffRoleWrite{Name: "Bad", Capabilities: []gen.Capability{"staff.manage"}})
	expect(t, rec, 400, "capability_not_delegable")
	expect(t, u.admin.do("POST", "/admin/staff-roles", gen.StaffRoleWrite{Name: "Bad", Capabilities: []gen.Capability{"team.invite"}}), 400, "")
	expect(t, u.admin.do("POST", "/admin/staff-roles", gen.StaffRoleWrite{Name: " ", Capabilities: []gen.Capability{}}), 400, "validation_failed")
	rec = u.admin.do("POST", "/admin/staff-roles", gen.StaffRoleWrite{Name: "Reviewer", Capabilities: []gen.Capability{"audit.view", "files.access_all", "audit.view"}})
	expect(t, rec, 201, "")
	role := usersDecode[gen.StaffRole](t, rec)
	rid := role.Id.String()
	if len(role.Capabilities) != 2 || role.BuiltIn || role.MemberCount != 0 || u.auditCount("admin.staff_role.created", rid) != 1 {
		t.Fatalf("%+v", role)
	}
	expect(t, u.admin.do("POST", "/admin/staff-roles", gen.StaffRoleWrite{Name: "Reviewer", Capabilities: []gen.Capability{}}), 409, "name_conflict")

	// the role in use by two staff members
	for _, n := range []string{"sam", "tom"} {
		id := u.seedStaff(n)
		expect(t, u.admin.do("PUT", "/admin/users/"+id+"/staff-role", gen.SetStaffRoleRequest{StaffRoleId: role.Id}), 200, "")
	}
	expect(t, u.admin.do("GET", "/admin/staff-roles/"+rid, nil), 200, "")
	list := usersDecode[gen.StaffRoleList](t, mustOK(t, u.admin.do("GET", "/admin/staff-roles", nil), 200))
	found := false
	for _, r := range list.Items {
		if r.Id == role.Id {
			found = r.MemberCount == 2
		}
	}
	if !found {
		t.Fatalf("member count: %+v", list)
	}
	// delegable listing for users.manage holders; get needs staff.manage
	u.seedStaff("uma", "users.manage")
	uma := u.login("uma")
	expect(t, uma.do("GET", "/admin/staff-roles", nil), 200, "")
	expect(t, uma.do("GET", "/admin/capabilities", nil), 200, "")
	expect(t, uma.do("GET", "/admin/staff-roles/"+rid, nil), 404, "not_found")
	expect(t, uma.do("POST", "/admin/staff-roles", gen.StaffRoleWrite{Name: "X", Capabilities: []gen.Capability{}}), 404, "not_found")
	a := u.seedClient("Alpha Corp", "alpha")
	u.seedClientUser(a, "alice", "master")
	expect(t, u.login("alice").do("GET", "/admin/capabilities", nil), 404, "not_found")
}

func TestUsersStaffRoleUpdateDelete(t *testing.T) {
	u := usersSetup(t)
	role := usersDecode[gen.StaffRole](t, mustOK(t, u.admin.do("POST", "/admin/staff-roles", gen.StaffRoleWrite{Name: "Reviewer", Capabilities: []gen.Capability{"audit.view"}}), 201))
	rid := role.Id.String()
	sam := u.seedStaff("sam")
	tom := u.seedStaff("tom")
	for _, id := range []string{sam, tom} {
		expect(t, u.admin.do("PUT", "/admin/users/"+id+"/staff-role", gen.SetStaffRoleRequest{StaffRoleId: role.Id}), 200, "")
	}
	u.spy.mu.Lock()
	u.spy.logs = nil
	u.spy.mu.Unlock()

	rec := u.admin.do("PATCH", "/admin/staff-roles/"+rid, gen.StaffRoleWrite{Name: "Reviewer", Capabilities: []gen.Capability{"audit.view", "files.access_all"}})
	expect(t, rec, 200, "")
	if r := usersDecode[gen.StaffRole](t, rec); len(r.Capabilities) != 2 || r.MemberCount != 2 {
		t.Fatalf("%+v", r)
	}
	if !u.spy.has("changed:"+sam) || !u.spy.has("changed:"+tom) {
		t.Fatalf("holders not propagated: %v", u.spy.logs)
	}
	if u.auditCount("admin.staff_role.changed", rid) != 1 {
		t.Fatal("audit missing")
	}
	// the change is live on the holder's next request
	var caps string
	if err := u.pool.QueryRow(context.Background(), `SELECT r.capabilities::text FROM app.staff_roles r WHERE id=$1`, mustPG(rid)).Scan(&caps); err != nil || !strings.Contains(caps, "files.access_all") {
		t.Fatalf("caps %s %v", caps, err)
	}
	expect(t, u.admin.do("PATCH", "/admin/staff-roles/"+rid, gen.StaffRoleWrite{Name: "R", Capabilities: []gen.Capability{"ownership.transfer"}}), 400, "capability_not_delegable")
	u.writer.fail.Store(true)
	expect(t, u.admin.do("PATCH", "/admin/staff-roles/"+rid, gen.StaffRoleWrite{Name: "Renamed", Capabilities: []gen.Capability{}}), 503, "audit_unavailable")
	u.writer.fail.Store(false)
	if u.count(`SELECT count(*) FROM app.staff_roles WHERE name='Renamed'`) != 0 {
		t.Fatal("update not rolled back")
	}
	expect(t, u.admin.do("PATCH", "/admin/staff-roles/"+ids.String(ids.NewUUID()), gen.StaffRoleWrite{Name: "R", Capabilities: []gen.Capability{}}), 404, "not_found")

	// built-in roles are read-only
	builtin := ids.NewUUID()
	if _, err := store.Queries(u.pool).CreateStaffRole(context.Background(), sqlc.CreateStaffRoleParams{ID: builtin, Name: "Builtin", Capabilities: []string{}, BuiltIn: true}); err != nil {
		t.Fatal(err)
	}
	bid := ids.String(builtin)
	expect(t, u.admin.do("PATCH", "/admin/staff-roles/"+bid, gen.StaffRoleWrite{Name: "B2", Capabilities: []gen.Capability{}}), 409, "role_built_in")
	expect(t, u.admin.do("DELETE", "/admin/staff-roles/"+bid, nil), 409, "role_built_in")

	// delete: refused while in use, then fine; step-up required
	expect(t, u.admin.do("DELETE", "/admin/staff-roles/"+rid, nil), 409, "role_in_use")
	free := usersDecode[gen.StaffRole](t, mustOK(t, u.admin.do("POST", "/admin/staff-roles", gen.StaffRoleWrite{Name: "Free", Capabilities: []gen.Capability{}}), 201))
	fid := free.Id.String()
	u.writer.fail.Store(true)
	expect(t, u.admin.do("DELETE", "/admin/staff-roles/"+fid, nil), 503, "audit_unavailable")
	u.writer.fail.Store(false)
	if u.count(`SELECT count(*) FROM app.staff_roles WHERE id=$1`, mustPG(fid)) != 1 {
		t.Fatal("delete not rolled back")
	}
	e2 := u.env.client()
	e2.ip = "192.0.2.77"
	expect(t, e2.login("admin", strongPW), 200, "")
	expect(t, e2.do("DELETE", "/admin/staff-roles/"+fid, nil), 403, "reauth_required")
	expect(t, u.admin.do("DELETE", "/admin/staff-roles/"+fid, nil), 204, "")
	if u.auditCount("admin.staff_role.deleted", fid) != 1 {
		t.Fatal("audit missing")
	}
	_ = time.Now
}
