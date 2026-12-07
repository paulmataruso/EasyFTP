// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// clientsRec records the propagation calls.
type clientsRec struct {
	mu    sync.Mutex
	calls []string
}

func (r *clientsRec) add(s string) { r.mu.Lock(); r.calls = append(r.calls, s); r.mu.Unlock() }
func (r *clientsRec) has(s string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, c := range r.calls {
		if c == s {
			return true
		}
	}
	return false
}
func (r *clientsRec) UserChanged(id string)    { r.add("user:" + id) }
func (r *clientsRec) UserSuspended(id string)  { r.add("suspended:" + id) }
func (r *clientsRec) ClientChanged(id string)  { r.add("client:" + id) }
func (r *clientsRec) ProjectChanged(id string) { r.add("project:" + id) }
func (r *clientsRec) EnsureProjectFolder(_ context.Context, id string) error {
	r.add("ensure:" + id)
	return nil
}

type clientsEnv struct {
	*env
	rec   *clientsRec
	root  string
	admin *client
}

func clientsSetup(t *testing.T) *clientsEnv {
	t.Helper()
	rec := &clientsRec{}
	e := newEnv(t, "http", func(d *Deps, _ *Options) { d.Propagator = rec })
	// Runs before the storetest reset: file_nodes is not in its table list.
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), "DELETE FROM app.file_nodes") })
	root := t.TempDir()
	t.Setenv("EASYFTP_DATA_ROOT", root)
	e.createUser(userSpec{username: "admin", password: strongPW})
	c := e.client()
	expect(t, c.login("admin", strongPW), 200, "")
	return &clientsEnv{env: e, rec: rec, root: root, admin: c}
}

// clientsStaff creates an active staff user holding caps and returns a logged-in client.
func (e *clientsEnv) clientsStaff(username string, caps ...string) *client {
	e.t.Helper()
	id := e.createUser(userSpec{username: username, password: strongPW, kind: "staff"})
	if caps == nil {
		caps = []string{}
	}
	if _, err := e.pool.Exec(context.Background(),
		`UPDATE app.staff_roles SET capabilities=$1 WHERE id=(SELECT staff_role_id FROM app.users WHERE id=$2)`, caps, mustPG(id)); err != nil {
		e.t.Fatal(err)
	}
	c := e.client()
	expect(e.t, c.login(username, strongPW), 200, "")
	return c
}

func clientsJSON(t *testing.T, rec *httptest.ResponseRecorder, v any) {
	t.Helper()
	if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
		t.Fatalf("decode %s: %v", rec.Body, err)
	}
}

type clientsDoc struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Code   string `json:"code"`
	Status string `json:"status"`
	Master *struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	} `json:"master"`
	InvitationPending bool   `json:"invitation_pending"`
	PeopleCount       int    `json:"people_count"`
	ProjectCount      int    `json:"project_count"`
	NextCursor        string `json:"next_cursor"`
}

// clientsCreate creates a client through the API as admin.
func (e *clientsEnv) clientsCreate(name, email string) clientsDoc {
	e.t.Helper()
	rec := e.admin.do("POST", "/admin/clients", map[string]any{
		"name": name, "master": map[string]any{"email": email, "display_name": name + " Master"},
	})
	expect(e.t, rec, 201, "")
	var d clientsDoc
	clientsJSON(e.t, rec, &d)
	return d
}

// clientsActivate turns the invited master of a client into an active user with a password.
func (e *clientsEnv) clientsActivate(userID string) {
	e.t.Helper()
	h, err := e.hasher.Hash(context.Background(), strongPW)
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.pool.Exec(context.Background(), `UPDATE app.users SET status='active', password_hash=$1 WHERE id=$2`, h, mustPG(userID)); err != nil {
		e.t.Fatal(err)
	}
}

func (e *clientsEnv) clientsUsername(userID string) string {
	var u string
	if err := e.pool.QueryRow(context.Background(), `SELECT username FROM app.users WHERE id=$1`, mustPG(userID)).Scan(&u); err != nil {
		e.t.Fatal(err)
	}
	return u
}

// clientsLogin logs a (client) user in.
func (e *clientsEnv) clientsLogin(userID string) *client {
	e.t.Helper()
	c := e.client()
	expect(e.t, c.login(e.clientsUsername(userID), strongPW), 200, "")
	return c
}

// clientsMember adds an active member user to a client.
func (e *clientsEnv) clientsMember(clientID, username, mode string) string {
	e.t.Helper()
	h, _ := e.hasher.Hash(context.Background(), strongPW)
	id := ids.NewUUID()
	_, err := store.Queries(e.pool).CreateUser(context.Background(), sqlc.CreateUserParams{
		ID: id, Kind: "client", Username: username, Email: cpPGText(username + "@example.com"), DisplayName: username, Status: "active",
		ClientID: mustPG(clientID), ClientRole: cpPGText("member"), MemberAccessMode: cpPGText(mode), PasswordHash: cpPGText(h),
		AllowedProtocols: []string{}, SecurityStamp: ids.NewUUID(),
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return ids.String(id)
}

// clientsProject creates a project through the API.
func (e *clientsEnv) clientsProject(clientID, code string, extra map[string]any) map[string]any {
	e.t.Helper()
	body := map[string]any{"code": code, "name": "Project " + code, "primary_client_id": clientID}
	for k, v := range extra {
		body[k] = v
	}
	rec := e.admin.do("POST", "/admin/projects", body)
	expect(e.t, rec, 201, "")
	var m map[string]any
	clientsJSON(e.t, rec, &m)
	return m
}

func (e *clientsEnv) clientsGrant(projectID, clientID, profile string) {
	e.t.Helper()
	_, err := store.Queries(e.pool).CreateProjectGrant(context.Background(), sqlc.CreateProjectGrantParams{
		ID: ids.NewUUID(), ProjectID: mustPG(projectID), PrincipalType: "client", PrincipalID: mustPG(clientID),
		Profile: profile, CanShare: true, CreatedBy: ids.NewUUID(),
	})
	if err != nil {
		e.t.Fatal(err)
	}
}

// ------------------------------------------------------------------ clients

func TestClientsCreateListGetUpdate(t *testing.T) {
	e := clientsSetup(t)
	d := e.clientsCreate("Harbor Health Group", "Anna@Harbor.example")
	if d.Code != "harbor-health-group" || d.Status != "active" || d.Master == nil || d.Master.Status != "invited" || !d.InvitationPending || d.PeopleCount != 1 {
		t.Fatalf("created: %+v", d)
	}
	if n := e.count(`SELECT count(*) FROM app.email_outbox WHERE template='invitation_client' AND to_address='anna@harbor.example'`); n != 1 {
		t.Fatalf("outbox rows %d", n)
	}
	if n := e.count(`SELECT count(*) FROM app.email_outbox WHERE template='invitation_client' AND to_address='anna@harbor.example' AND payload->>'link' LIKE '%/invite/%' AND payload->>'username' <> ''`); n != 1 {
		t.Fatalf("master invitation payload lacks link/username")
	}
	for _, ev := range []string{"account.client.created", "account.user.created", "account.invitation.sent"} {
		if n := e.count(`SELECT count(*) FROM audit.events WHERE event_type=$1 AND client_id=$2`, ev, mustPG(d.ID)); n != 1 {
			t.Fatalf("audit %s: %d", ev, n)
		}
	}
	if !e.rec.has("client:" + d.ID) {
		t.Fatal("ClientChanged not called")
	}

	// conflicts and validation
	expect(t, e.admin.do("POST", "/admin/clients", map[string]any{"name": "Other", "code": "harbor-health-group",
		"master": map[string]any{"email": "o@x.example", "display_name": "O"}}), 409, "code_taken")
	expect(t, e.admin.do("POST", "/admin/clients", map[string]any{"name": "Other",
		"master": map[string]any{"email": "anna@harbor.example", "display_name": "O"}}), 409, "email_taken")
	expect(t, e.admin.do("POST", "/admin/clients", map[string]any{"name": "Other",
		"master": map[string]any{"email": "not-an-email", "display_name": "O"}}), 400, "validation_failed")
	expect(t, e.admin.do("POST", "/admin/clients", map[string]any{"name": " ",
		"master": map[string]any{"email": "o@x.example", "display_name": "O"}}), 400, "validation_failed")
	if n := e.count(`SELECT count(*) FROM app.clients`); n != 1 {
		t.Fatalf("failed creates left %d clients", n)
	}

	// list: search, status filter (invited), counts
	e.clientsCreate("Riverside Clinic", "r@riverside.example")
	var page struct {
		Items []clientsDoc `json:"items"`
	}
	rec := e.admin.do("GET", "/admin/clients?q=river", nil)
	expect(t, rec, 200, "")
	clientsJSON(t, rec, &page)
	if len(page.Items) != 1 || page.Items[0].Name != "Riverside Clinic" {
		t.Fatalf("search: %s", rec.Body)
	}
	rec = e.admin.do("GET", "/admin/clients?status=invited", nil)
	clientsJSON(t, rec, &page)
	if len(page.Items) != 2 {
		t.Fatalf("invited: %s", rec.Body)
	}
	e.clientsActivate(d.Master.ID)
	rec = e.admin.do("GET", "/admin/clients?status=invited", nil)
	clientsJSON(t, rec, &page)
	if len(page.Items) != 1 || page.Items[0].Name != "Riverside Clinic" {
		t.Fatalf("invited after accept: %s", rec.Body)
	}
	expect(t, e.admin.do("GET", "/admin/clients?status=bogus", nil), 400, "")

	// get + update (protocols, switches)
	expect(t, e.admin.do("GET", "/admin/clients/"+ids.String(ids.NewUUID()), nil), 404, "not_found")
	rec = e.admin.do("PATCH", "/admin/clients/"+d.ID, map[string]any{
		"name": "Harbor Health", "allowed_protocols": []string{"sftp", "webdav"},
		"sharing": map[string]any{"links_enabled": false}, "contact_email": "ops@harbor.example",
	})
	expect(t, rec, 200, "")
	var det gen.ClientDetail
	clientsJSON(t, rec, &det)
	if det.Name != "Harbor Health" || len(*det.AllowedProtocols) != 2 || *det.Sharing.LinksEnabled || !*det.Sharing.UploadRequestsEnabled ||
		det.ContactEmail == nil || *det.ContactEmail != "ops@harbor.example" {
		t.Fatalf("updated: %s", rec.Body)
	}
	if n := e.count(`SELECT count(*) FROM audit.events WHERE event_type='account.client.updated' AND client_id=$1`, mustPG(d.ID)); n != 1 {
		t.Fatalf("update audit %d", n)
	}
	// narrowing intersects the users' own protocols
	if _, err := e.pool.Exec(context.Background(), `UPDATE app.users SET allowed_protocols='{sftp,webdav}' WHERE client_id=$1`, mustPG(d.ID)); err != nil {
		t.Fatal(err)
	}
	expect(t, e.admin.do("PATCH", "/admin/clients/"+d.ID, map[string]any{"allowed_protocols": []string{"sftp"}}), 200, "")
	if n := e.count(`SELECT count(*) FROM app.users WHERE client_id=$1 AND allowed_protocols='{sftp}'`, mustPG(d.ID)); n != 1 {
		t.Fatal("user protocols not narrowed")
	}
	expect(t, e.admin.do("PATCH", "/admin/clients/"+d.ID, map[string]any{"code": "riverside-clinic-2", "name": ""}), 400, "validation_failed")
}

func TestClientsListPagination(t *testing.T) {
	e := clientsSetup(t)
	for _, n := range []string{"Aa", "Bb", "Cc"} {
		e.clientsCreate(n+" Corp", strings.ToLower(n)+"@corp.example")
	}
	var p1, p2 struct {
		Items      []clientsDoc `json:"items"`
		NextCursor string       `json:"next_cursor"`
	}
	rec := e.admin.do("GET", "/admin/clients?limit=2", nil)
	clientsJSON(t, rec, &p1)
	if len(p1.Items) != 2 || p1.NextCursor == "" {
		t.Fatalf("page1: %s", rec.Body)
	}
	rec = e.admin.do("GET", "/admin/clients?limit=2&cursor="+p1.NextCursor, nil)
	clientsJSON(t, rec, &p2)
	if len(p2.Items) != 1 || p2.NextCursor != "" || p2.Items[0].ID == p1.Items[0].ID || p2.Items[0].ID == p1.Items[1].ID {
		t.Fatalf("page2: %s", rec.Body)
	}
	expect(t, e.admin.do("GET", "/admin/clients?cursor=bad", nil), 400, "validation_failed")
}

func TestClientsDenialsAndIsolation(t *testing.T) {
	e := clientsSetup(t)
	a := e.clientsCreate("Alpha", "a@alpha.example")
	b := e.clientsCreate("Beta", "b@beta.example")
	e.clientsActivate(a.Master.ID)
	e.clientsActivate(b.Master.ID)

	none := e.clientsStaff("nocaps")
	view := e.clientsStaff("viewer", "clients.view")
	masterA := e.clientsLogin(a.Master.ID)

	for _, c := range []*client{none, masterA} {
		expect(t, c.do("GET", "/admin/clients", nil), 404, "not_found")
		expect(t, c.do("GET", "/admin/clients/"+b.ID, nil), 404, "not_found")
		expect(t, c.do("PATCH", "/admin/clients/"+b.ID, map[string]any{"name": "x"}), 404, "not_found")
		expect(t, c.do("POST", "/admin/clients/"+b.ID+"/suspend", map[string]any{}), 404, "not_found")
		expect(t, c.do("POST", "/admin/clients/"+b.ID+"/reactivate", nil), 404, "not_found")
		expect(t, c.do("POST", "/admin/clients/"+b.ID+"/archive", nil), 404, "not_found")
		expect(t, c.do("GET", "/admin/clients/"+b.ID+"/grants", nil), 404, "not_found")
		expect(t, c.do("PUT", "/admin/clients/"+b.ID+"/master", map[string]any{"password": strongPW, "existing_user_id": ids.String(ids.NewUUID())}), 404, "not_found")
		expect(t, c.do("POST", "/admin/clients", map[string]any{"name": "Z", "master": map[string]any{"email": "z@z.example", "display_name": "Z"}}), 404, "not_found")
	}
	// view-only staff reads but cannot write; grants also need projects.view_all
	expect(t, view.do("GET", "/admin/clients/"+b.ID, nil), 200, "")
	expect(t, view.do("PATCH", "/admin/clients/"+b.ID, map[string]any{"name": "x"}), 404, "not_found")
	expect(t, view.do("GET", "/admin/clients/"+b.ID+"/grants", nil), 404, "not_found")
	expect(t, view.do("POST", "/admin/clients/"+b.ID+"/suspend", map[string]any{}), 404, "not_found")
	if n := e.count(`SELECT count(*) FROM app.clients WHERE name='Beta' AND status='active'`); n != 1 {
		t.Fatal("beta changed")
	}
	// client grants in createClient need projects.grants.manage
	mgr := e.clientsStaff("mgr", "clients.manage")
	expect(t, mgr.do("POST", "/admin/clients", map[string]any{"name": "Z", "master": map[string]any{"email": "z@z.example", "display_name": "Z"},
		"initial_grants": []map[string]any{{"principal_type": "client", "principal_id": ids.String(ids.NewUUID()), "profile": "full"}}}), 404, "not_found")
	expect(t, mgr.do("POST", "/admin/clients", map[string]any{"name": "Z", "master": map[string]any{"email": "z@z.example", "display_name": "Z"}}), 201, "")
}

func TestClientsStatusLifecycle(t *testing.T) {
	e := clientsSetup(t)
	a := e.clientsCreate("Alpha", "a@alpha.example")
	e.clientsActivate(a.Master.ID)
	m := e.clientsLogin(a.Master.ID)
	memberID := e.clientsMember(a.ID, "memberone", "all_client_projects")
	mem := e.clientsLogin(memberID)
	expect(t, m.do("GET", "/auth/session", nil), 200, "")

	rec := e.admin.do("POST", "/admin/clients/"+a.ID+"/suspend", map[string]any{"reason": "unpaid"})
	expect(t, rec, 200, "")
	var d clientsDoc
	clientsJSON(t, rec, &d)
	if d.Status != "suspended" {
		t.Fatal(rec.Body)
	}
	expect(t, m.do("GET", "/auth/session", nil), 401, "")
	expect(t, mem.do("GET", "/auth/session", nil), 401, "")
	expect(t, e.client().login(e.clientsUsername(a.Master.ID), strongPW), 401, "")
	for _, u := range []string{a.Master.ID, memberID} {
		if !e.rec.has("suspended:" + u) {
			t.Fatalf("UserSuspended(%s) not called", u)
		}
	}
	if !e.rec.has("client:" + a.ID) {
		t.Fatal("ClientChanged not called")
	}
	if n := e.count(`SELECT count(*) FROM audit.events WHERE event_type='account.client.suspended' AND client_id=$1`, mustPG(a.ID)); n != 1 {
		t.Fatal("no suspend audit")
	}
	expect(t, e.admin.do("POST", "/admin/clients/"+a.ID+"/suspend", map[string]any{}), 200, "") // idempotent
	if n := e.count(`SELECT count(*) FROM audit.events WHERE event_type='account.client.suspended' AND client_id=$1`, mustPG(a.ID)); n != 1 {
		t.Fatal("idempotent suspend audited twice")
	}

	expect(t, e.admin.do("POST", "/admin/clients/"+a.ID+"/reactivate", nil), 200, "")
	expect(t, e.client().login(e.clientsUsername(a.Master.ID), strongPW), 200, "")
	if n := e.count(`SELECT count(*) FROM audit.events WHERE event_type='account.client.reactivated' AND client_id=$1`, mustPG(a.ID)); n != 1 {
		t.Fatal("no reactivate audit")
	}
	expect(t, e.admin.do("POST", "/admin/clients/"+a.ID+"/reactivate", nil), 200, "") // already active

	expect(t, e.admin.do("POST", "/admin/clients/"+a.ID+"/archive", nil), 200, "")
	expect(t, e.admin.do("POST", "/admin/clients/"+a.ID+"/reactivate", nil), 409, "invalid_state")
	expect(t, e.admin.do("POST", "/admin/clients/"+a.ID+"/suspend", map[string]any{}), 409, "invalid_state")
	if n := e.count(`SELECT count(*) FROM audit.events WHERE event_type='account.client.archived' AND client_id=$1`, mustPG(a.ID)); n != 1 {
		t.Fatal("no archive audit")
	}

	// delete: step-up, archived only, no live users
	expect(t, e.admin.do("DELETE", "/admin/clients/"+a.ID, nil), 403, "reauth_required")
	expect(t, e.admin.do("POST", "/auth/reauth", gen.ReauthRequest{Password: strongPW}), 200, "")
	expect(t, e.admin.do("DELETE", "/admin/clients/"+a.ID, nil), 409, "client_not_deletable")
	empty := ids.NewUUID()
	if _, err := store.Queries(e.pool).CreateClient(context.Background(), sqlc.CreateClientParams{ID: empty, Name: "Empty", Code: "empty", AllowedProtocols: []string{}}); err != nil {
		t.Fatal(err)
	}
	expect(t, e.admin.do("DELETE", "/admin/clients/"+ids.String(empty), nil), 409, "client_not_deletable") // not archived
	if _, err := e.pool.Exec(context.Background(), `UPDATE app.clients SET status='archived' WHERE id=$1`, empty); err != nil {
		t.Fatal(err)
	}
	expect(t, e.admin.do("DELETE", "/admin/clients/"+ids.String(empty), nil), 204, "")
	if n := e.count(`SELECT count(*) FROM audit.events WHERE event_type='account.client.deleted' AND client_id=$1`, empty); n != 1 {
		t.Fatal("no delete audit")
	}
	expect(t, e.admin.do("GET", "/admin/clients/"+ids.String(empty), nil), 404, "not_found")
}

func TestClientsReplaceMaster(t *testing.T) {
	e := clientsSetup(t)
	a := e.clientsCreate("Alpha", "a@alpha.example")
	b := e.clientsCreate("Beta", "b@beta.example")
	e.clientsActivate(a.Master.ID)
	e.clientsActivate(b.Master.ID)
	member := e.clientsMember(a.ID, "alphamember", "selected")
	foreign := e.clientsMember(b.ID, "betamember", "selected")
	path := "/admin/clients/" + a.ID + "/master"

	expect(t, e.admin.do("PUT", path, map[string]any{"existing_user_id": member, "password": "wrong wrong wrong"}), 400, "validation_failed")
	expect(t, e.admin.do("PUT", path, map[string]any{"password": strongPW}), 400, "validation_failed")
	expect(t, e.admin.do("PUT", path, map[string]any{"existing_user_id": foreign, "password": strongPW}), 404, "not_found")
	expect(t, e.admin.do("PUT", path, map[string]any{"existing_user_id": a.Master.ID, "password": strongPW}), 409, "already_master")

	rec := e.admin.do("PUT", path, map[string]any{"existing_user_id": member, "password": strongPW})
	expect(t, rec, 200, "")
	var d clientsDoc
	clientsJSON(t, rec, &d)
	if d.Master == nil || d.Master.ID != member {
		t.Fatalf("master: %s", rec.Body)
	}
	if n := e.count(`SELECT count(*) FROM app.users WHERE client_id=$1 AND client_role='master' AND status<>'deactivated'`, mustPG(a.ID)); n != 1 {
		t.Fatalf("masters: %d", n)
	}
	if n := e.count(`SELECT count(*) FROM app.users WHERE id=$1 AND client_role='member' AND member_access_mode='selected'`, mustPG(a.Master.ID)); n != 1 {
		t.Fatal("former master not demoted")
	}
	if n := e.count(`SELECT count(*) FROM audit.events WHERE event_type='account.client.master.transferred' AND client_id=$1`, mustPG(a.ID)); n != 1 {
		t.Fatal("no transfer audit")
	}
	if !e.rec.has("user:"+member) || !e.rec.has("user:"+a.Master.ID) {
		t.Fatal("UserChanged not called for both")
	}

	// invite a brand new master
	rec = e.admin.do("PUT", path, map[string]any{"password": strongPW, "new_master": map[string]any{"email": "new@alpha.example", "display_name": "New One"}})
	expect(t, rec, 200, "")
	clientsJSON(t, rec, &d)
	if d.Master == nil || d.Master.Status != "invited" || d.Master.ID == member {
		t.Fatalf("new master: %s", rec.Body)
	}
	if n := e.count(`SELECT count(*) FROM app.email_outbox WHERE to_address='new@alpha.example'`); n != 1 {
		t.Fatal("no invitation email")
	}
	if n := e.count(`SELECT count(*) FROM app.users WHERE client_id=$1 AND client_role='master' AND status<>'deactivated'`, mustPG(a.ID)); n != 1 {
		t.Fatal("two masters")
	}
	// I8: a client master cannot do it, not even for their own client
	mb := e.clientsLogin(b.Master.ID)
	expect(t, mb.do("PUT", path, map[string]any{"existing_user_id": member, "password": strongPW}), 404, "not_found")
}

func TestClientsGrantsListHasProjectName(t *testing.T) {
	e := clientsSetup(t)
	a := e.clientsCreate("Alpha", "a@alpha.example")
	p := e.clientsProject(a.ID, "2026-001", nil)
	e.clientsGrant(p["id"].(string), a.ID, "contributor")
	rec := e.admin.do("GET", "/admin/clients/"+a.ID+"/grants", nil)
	expect(t, rec, 200, "")
	var out struct {
		Items []struct {
			ProjectID   string `json:"project_id"`
			ProjectName string `json:"project_name"`
			Profile     string `json:"profile"`
			Holder      struct {
				Name string `json:"name"`
			} `json:"holder"`
		} `json:"items"`
	}
	clientsJSON(t, rec, &out)
	if len(out.Items) != 1 || out.Items[0].ProjectName != "Project 2026-001" || out.Items[0].Profile != "contributor" || out.Items[0].Holder.Name != "Alpha" {
		t.Fatalf("grants: %s", rec.Body)
	}
	expect(t, e.admin.do("GET", "/admin/clients/"+ids.String(ids.NewUUID())+"/grants", nil), 404, "not_found")
}

func TestClientsCreateWithInitialGrant(t *testing.T) {
	e := clientsSetup(t)
	seed := e.clientsCreate("Seed", "s@seed.example")
	p := e.clientsProject(seed.ID, "2026-010", nil)
	rec := e.admin.do("POST", "/admin/clients", map[string]any{"name": "Gamma", "master": map[string]any{"email": "g@gamma.example", "display_name": "G"},
		"initial_grants": []map[string]any{{"principal_type": "client", "principal_id": p["id"], "profile": "read_only"}}})
	expect(t, rec, 201, "")
	var d clientsDoc
	clientsJSON(t, rec, &d)
	if n := e.count(`SELECT count(*) FROM app.project_grants WHERE principal_id=$1 AND profile='read_only'`, mustPG(d.ID)); n != 1 {
		t.Fatal("grant missing")
	}
	if n := e.count(`SELECT count(*) FROM audit.events WHERE event_type='project.grant.added' AND client_id=$1`, mustPG(d.ID)); n != 1 {
		t.Fatal("grant audit missing")
	}
	if !e.rec.has("project:" + p["id"].(string)) {
		t.Fatal("ProjectChanged not called")
	}
	// bad grants roll the whole creation back
	rec = e.admin.do("POST", "/admin/clients", map[string]any{"name": "Delta", "master": map[string]any{"email": "d@delta.example", "display_name": "D"},
		"initial_grants": []map[string]any{{"principal_type": "client", "principal_id": ids.String(ids.NewUUID()), "profile": "full"}}})
	expect(t, rec, 404, "not_found")
	if n := e.count(`SELECT count(*) FROM app.clients WHERE name='Delta'`); n != 0 {
		t.Fatal("client created despite failing grant")
	}
	expect(t, e.admin.do("POST", "/admin/clients", map[string]any{"name": "Delta", "master": map[string]any{"email": "d@delta.example", "display_name": "D"},
		"initial_grants": []map[string]any{{"principal_type": "client", "principal_id": p["id"], "profile": "custom"}}}), 400, "validation_failed")
}

// ------------------------------------------------------------------ audit rollback

func TestClientsAuditFailureRollsBack(t *testing.T) {
	e := clientsSetup(t)
	a := e.clientsCreate("Alpha", "a@alpha.example")
	b := e.clientsCreate("Beta", "b@beta.example")
	e.clientsActivate(a.Master.ID)
	pr := e.clientsProject(a.ID, "2026-020", nil)
	pid := pr["id"].(string)
	member := e.clientsMember(a.ID, "alphamember", "selected")
	expect(t, e.admin.do("POST", "/auth/reauth", gen.ReauthRequest{Password: strongPW}), 200, "")
	master := e.clientsLogin(a.Master.ID)
	_ = master

	e.writer.fail.Store(true)
	cases := []struct {
		name, method, path string
		body               any
	}{
		{"createClient", "POST", "/admin/clients", map[string]any{"name": "Zed", "master": map[string]any{"email": "z@z.example", "display_name": "Z"}}},
		{"updateClient", "PATCH", "/admin/clients/" + a.ID, map[string]any{"name": "Changed"}},
		{"suspendClient", "POST", "/admin/clients/" + a.ID + "/suspend", map[string]any{}},
		{"archiveClient", "POST", "/admin/clients/" + b.ID + "/archive", nil},
		{"replaceClientMaster", "PUT", "/admin/clients/" + a.ID + "/master", map[string]any{"existing_user_id": member, "password": strongPW}},
		{"createProject", "POST", "/admin/projects", map[string]any{"code": "2026-021", "name": "N", "primary_client_id": a.ID, "initial_folders": []string{"01 X"}}},
		{"updateProject", "PATCH", "/admin/projects/" + pid, map[string]any{"name": "Changed"}},
		{"setProjectQuota", "PUT", "/admin/projects/" + pid + "/quota", map[string]any{"quota_bytes": 1000}},
		{"setProjectSharing", "PUT", "/admin/projects/" + pid + "/sharing", map[string]any{"enabled": false}},
		{"archiveProject", "POST", "/admin/projects/" + pid + "/archive", map[string]any{}},
		{"deleteProject", "DELETE", "/admin/projects/" + pid, nil},
	}
	for _, tc := range cases {
		rec := e.admin.do(tc.method, tc.path, tc.body)
		if rec.Code != 503 {
			t.Fatalf("%s: status %d: %s", tc.name, rec.Code, rec.Body)
		}
		if p := problemOf(t, rec); p["code"] != "audit_unavailable" {
			t.Fatalf("%s: %v", tc.name, p)
		}
	}
	e.writer.fail.Store(false)

	if n := e.count(`SELECT count(*) FROM app.clients WHERE name IN ('Zed','Changed')`); n != 0 {
		t.Fatal("client changes survived")
	}
	if n := e.count(`SELECT count(*) FROM app.clients WHERE status<>'active'`); n != 0 {
		t.Fatal("client status changed")
	}
	if n := e.count(`SELECT count(*) FROM app.users WHERE status='suspended' OR (id=$1 AND client_role='master')`, mustPG(member)); n != 0 {
		t.Fatal("user changes survived")
	}
	if n := e.count(`SELECT count(*) FROM app.projects WHERE code='2026-021'`); n != 0 {
		t.Fatal("project survived")
	}
	if n := e.count(`SELECT count(*) FROM app.projects WHERE id=$1 AND name='Project 2026-020' AND quota_bytes IS NULL AND sharing_enabled AND status='active'`, mustPG(pid)); n != 1 {
		t.Fatal("project changes survived")
	}
	// the master's session was not revoked by the rolled-back suspension
	expect(t, master.do("GET", "/auth/session", nil), 200, "")
}

// ------------------------------------------------------------------ projects

func TestProjectsCreateAndLifecycle(t *testing.T) {
	e := clientsSetup(t)
	a := e.clientsCreate("Alpha", "a@alpha.example")
	pr := e.clientsProject(a.ID, "2026-014", map[string]any{
		"description": "Clinic", "quota_bytes": 5000, "initial_folders": []string{"01 Contracts", "02 Drawings", "01 contracts"},
	})
	pid := pr["id"].(string)
	if pr["status"] != "active" || pr["quota_bytes"].(float64) != 5000 || pr["sharing_enabled"] != true {
		t.Fatalf("project: %v", pr)
	}
	key := ""
	if err := e.pool.QueryRow(context.Background(), `SELECT storage_key::text FROM app.projects WHERE id=$1`, mustPG(pid)).Scan(&key); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"", "01 Contracts", "02 Drawings"} {
		if st, err := os.Stat(filepath.Join(e.root, "projects", key, "files", d)); err != nil || !st.IsDir() {
			t.Fatalf("missing dir %q: %v", d, err)
		}
	}
	if n := e.count(`SELECT count(*) FROM app.file_nodes WHERE project_id=$1 AND kind='dir'`, mustPG(pid)); n != 2 {
		t.Fatalf("nodes %d", n)
	}
	if n := e.count(`SELECT count(*) FROM audit.events WHERE event_type='folder.created' AND project_id=$1`, mustPG(pid)); n != 2 {
		t.Fatalf("folder audit %d", n)
	}
	if n := e.count(`SELECT count(*) FROM audit.events WHERE event_type='project.created' AND project_id=$1`, mustPG(pid)); n != 1 {
		t.Fatal("project audit")
	}
	if !e.rec.has("ensure:"+pid) || !e.rec.has("project:"+pid) {
		t.Fatalf("propagation: %v", e.rec.calls)
	}

	// validation and conflicts
	expect(t, e.admin.do("POST", "/admin/projects", map[string]any{"code": "2026-014", "name": "Dup", "primary_client_id": a.ID}), 409, "code_taken")
	expect(t, e.admin.do("POST", "/admin/projects", map[string]any{"code": "2026-015", "name": "N", "primary_client_id": a.ID, "initial_folders": []string{"bad/name"}}), 400, "validation_failed")
	expect(t, e.admin.do("POST", "/admin/projects", map[string]any{"code": "2026-015", "name": "N", "primary_client_id": ids.String(ids.NewUUID())}), 400, "validation_failed")
	expect(t, e.admin.do("POST", "/admin/projects", map[string]any{"code": "2026-015", "name": "N"}), 400, "validation_failed")
	expect(t, e.admin.do("POST", "/admin/projects", map[string]any{"code": "2026-015", "name": "N", "primary_client_id": a.ID, "quota_bytes": 0}), 400, "validation_failed")
	if n := e.count(`SELECT count(*) FROM app.projects`); n != 1 {
		t.Fatal("failed creates left rows")
	}

	// list / get / filter
	e.clientsProject(a.ID, "2026-016", nil)
	var page struct {
		Items []struct {
			ID     string           `json:"id"`
			Access []map[string]any `json:"access"`
		} `json:"items"`
		NextCursor string `json:"next_cursor"`
	}
	e.clientsGrant(pid, a.ID, "full")
	rec := e.admin.do("GET", "/admin/projects?q=2026-014&client_id="+a.ID, nil)
	expect(t, rec, 200, "")
	clientsJSON(t, rec, &page)
	if len(page.Items) != 1 || len(page.Items[0].Access) != 1 || page.Items[0].Access[0]["name"] != "Alpha" {
		t.Fatalf("list: %s", rec.Body)
	}
	rec = e.admin.do("GET", "/admin/projects?limit=1", nil)
	clientsJSON(t, rec, &page)
	if len(page.Items) != 1 || page.NextCursor == "" {
		t.Fatalf("page: %s", rec.Body)
	}
	expect(t, e.admin.do("GET", "/admin/projects/"+pid, nil), 200, "")
	expect(t, e.admin.do("GET", "/admin/projects?status=nope", nil), 400, "")

	// update, quota, sharing
	rec = e.admin.do("PATCH", "/admin/projects/"+pid, map[string]any{"name": "Clinic Expansion", "site_address": "1 Main St"})
	expect(t, rec, 200, "")
	var det gen.ProjectDetail
	clientsJSON(t, rec, &det)
	if det.Name != "Clinic Expansion" || *det.SiteAddress != "1 Main St" || *det.Description != "Clinic" {
		t.Fatalf("update: %s", rec.Body)
	}
	expect(t, e.admin.do("PATCH", "/admin/projects/"+pid, map[string]any{"code": "2026-016"}), 409, "code_taken")
	rec = e.admin.do("PUT", "/admin/projects/"+pid+"/quota", map[string]any{"quota_bytes": nil})
	expect(t, rec, 200, "")
	clientsJSON(t, rec, &det)
	if det.QuotaBytes != nil || det.Usage.QuotaPercent != nil {
		t.Fatalf("quota clear: %s", rec.Body)
	}
	expect(t, e.admin.do("PUT", "/admin/projects/"+pid+"/quota", map[string]any{"quota_bytes": 0}), 400, "validation_failed")
	expect(t, e.admin.do("PUT", "/admin/projects/"+pid+"/quota", map[string]any{"quota_bytes": 2048}), 200, "")
	rec = e.admin.do("PUT", "/admin/projects/"+pid+"/sharing", map[string]any{"enabled": false})
	expect(t, rec, 200, "")
	clientsJSON(t, rec, &det)
	if det.SharingEnabled {
		t.Fatal("sharing still on")
	}
	for _, ev := range []string{"project.updated", "project.quota.changed", "project.sharing.changed"} {
		if n := e.count(`SELECT count(*) FROM audit.events WHERE event_type=$1 AND project_id=$2`, ev, mustPG(pid)); n < 1 {
			t.Fatalf("no %s audit", ev)
		}
	}

	// archive / unarchive
	rec = e.admin.do("POST", "/admin/projects/"+pid+"/archive", map[string]any{"mode": "hidden"})
	expect(t, rec, 200, "")
	clientsJSON(t, rec, &det)
	if det.Status != gen.ProjectStatusArchived || det.ArchivedMode != gen.ArchivedModeHidden || det.ArchivedAt == nil {
		t.Fatalf("archive: %s", rec.Body)
	}
	expect(t, e.admin.do("POST", "/admin/projects/"+pid+"/archive", map[string]any{}), 409, "invalid_state")
	expect(t, e.admin.do("POST", "/admin/projects/"+pid+"/archive", map[string]any{"mode": "bogus"}), 400, "")
	expect(t, e.admin.do("POST", "/admin/projects/"+pid+"/unarchive", nil), 200, "")
	expect(t, e.admin.do("POST", "/admin/projects/"+pid+"/unarchive", nil), 409, "invalid_state")
	for _, ev := range []string{"project.archived", "project.unarchived"} {
		if n := e.count(`SELECT count(*) FROM audit.events WHERE event_type=$1 AND project_id=$2`, ev, mustPG(pid)); n != 1 {
			t.Fatalf("no %s audit", ev)
		}
	}

	// soft delete needs step-up; afterwards invisible; purge stays 501
	expect(t, e.admin.do("DELETE", "/admin/projects/"+pid, nil), 403, "reauth_required")
	expect(t, e.admin.do("POST", "/auth/reauth", gen.ReauthRequest{Password: strongPW}), 200, "")
	expect(t, e.admin.do("DELETE", "/admin/projects/"+pid, nil), 204, "")
	expect(t, e.admin.do("GET", "/admin/projects/"+pid, nil), 404, "not_found")
	expect(t, e.admin.do("DELETE", "/admin/projects/"+pid, nil), 404, "not_found")
	expect(t, e.admin.do("PATCH", "/admin/projects/"+pid, map[string]any{"name": "x"}), 404, "not_found")
	rec = e.admin.do("GET", "/admin/projects", nil)
	clientsJSON(t, rec, &page)
	for _, it := range page.Items {
		if it.ID == pid {
			t.Fatal("deleted project listed")
		}
	}
	if n := e.count(`SELECT count(*) FROM app.projects WHERE id=$1 AND status='deleted' AND deleted_at IS NOT NULL`, mustPG(pid)); n != 1 {
		t.Fatal("not soft deleted")
	}
	// purgeProject needs the storage service, which this harness does not wire.
	expect(t, e.admin.do("POST", "/admin/projects/"+pid+"/purge", map[string]any{"confirm": "x"}), 503, "unavailable")
}

func TestProjectsDenialsAndIsolation(t *testing.T) {
	e := clientsSetup(t)
	a := e.clientsCreate("Alpha", "a@alpha.example")
	b := e.clientsCreate("Beta", "b@beta.example")
	e.clientsActivate(a.Master.ID)
	pr := e.clientsProject(b.ID, "2026-030", nil)
	pid := pr["id"].(string)
	masterA := e.clientsLogin(a.Master.ID)
	none := e.clientsStaff("nocaps")
	viewer := e.clientsStaff("viewer", "projects.view_all")

	for _, c := range []*client{masterA, none} {
		expect(t, c.do("GET", "/admin/projects", nil), 404, "not_found")
		expect(t, c.do("GET", "/admin/projects/"+pid, nil), 404, "not_found")
		expect(t, c.do("POST", "/admin/projects", map[string]any{"code": "x1", "name": "N", "primary_client_id": a.ID}), 404, "not_found")
		expect(t, c.do("PATCH", "/admin/projects/"+pid, map[string]any{"name": "x"}), 404, "not_found")
		expect(t, c.do("DELETE", "/admin/projects/"+pid, nil), 404, "not_found")
		expect(t, c.do("POST", "/admin/projects/"+pid+"/archive", map[string]any{}), 404, "not_found")
		expect(t, c.do("POST", "/admin/projects/"+pid+"/unarchive", nil), 404, "not_found")
		expect(t, c.do("PUT", "/admin/projects/"+pid+"/quota", map[string]any{"quota_bytes": 5}), 404, "not_found")
		expect(t, c.do("PUT", "/admin/projects/"+pid+"/sharing", map[string]any{"enabled": false}), 404, "not_found")
	}
	expect(t, viewer.do("GET", "/admin/projects/"+pid, nil), 200, "")
	expect(t, viewer.do("PATCH", "/admin/projects/"+pid, map[string]any{"name": "x"}), 404, "not_found")
	// my-project endpoints: no grant, no access (I8)
	for _, c := range []*client{masterA, none} {
		expect(t, c.do("GET", "/projects/"+pid, nil), 404, "not_found")
		expect(t, c.do("PUT", "/projects/"+pid+"/pin", nil), 404, "not_found")
		expect(t, c.do("DELETE", "/projects/"+pid+"/pin", nil), 404, "not_found")
	}
	var mine struct {
		Items []map[string]any `json:"items"`
	}
	rec := masterA.do("GET", "/projects", nil)
	expect(t, rec, 200, "")
	clientsJSON(t, rec, &mine)
	if len(mine.Items) != 0 {
		t.Fatalf("leak: %s", rec.Body)
	}
	expect(t, masterA.do("GET", "/projects?scope=all", nil), 404, "not_found")
	if n := e.count(`SELECT count(*) FROM app.projects WHERE id=$1 AND name='Project 2026-030' AND status='active'`, mustPG(pid)); n != 1 {
		t.Fatal("project changed")
	}
}

func TestProjectsMineGetPin(t *testing.T) {
	e := clientsSetup(t)
	a := e.clientsCreate("Alpha", "a@alpha.example")
	b := e.clientsCreate("Beta", "b@beta.example")
	e.clientsActivate(a.Master.ID)
	e.clientsActivate(b.Master.ID)
	selected := e.clientsMember(a.ID, "selmember", "selected")
	allMem := e.clientsMember(a.ID, "allmember", "all_client_projects")

	var pids []string
	for i := 0; i < 9; i++ {
		p := e.clientsProject(a.ID, "2026-1"+cpItoa(i), nil)
		pids = append(pids, p["id"].(string))
		e.clientsGrant(p["id"].(string), a.ID, "contributor")
	}
	other := e.clientsProject(b.ID, "2026-200", nil)
	e.clientsGrant(other["id"].(string), b.ID, "full")

	master := e.clientsLogin(a.Master.ID)
	var mine struct {
		Items []struct {
			ID               string   `json:"id"`
			Permissions      []string `json:"permissions"`
			EffectiveProfile *string  `json:"effective_profile"`
			CanShare         bool     `json:"can_share"`
			Pinned           bool     `json:"pinned"`
		} `json:"items"`
		NextCursor string `json:"next_cursor"`
	}
	rec := master.do("GET", "/projects", nil)
	expect(t, rec, 200, "")
	clientsJSON(t, rec, &mine)
	if len(mine.Items) != 9 {
		t.Fatalf("master sees %d: %s", len(mine.Items), rec.Body)
	}
	if it := mine.Items[0]; it.EffectiveProfile == nil || *it.EffectiveProfile != "contributor" || !it.CanShare || len(it.Permissions) < 7 {
		t.Fatalf("item: %s", rec.Body)
	}
	// members: selected sees none until given access, all_client_projects sees all
	sel := e.clientsLogin(selected)
	rec = sel.do("GET", "/projects", nil)
	clientsJSON(t, rec, &mine)
	if len(mine.Items) != 0 {
		t.Fatalf("selected member sees %d", len(mine.Items))
	}
	expect(t, sel.do("GET", "/projects/"+pids[0], nil), 404, "not_found")
	am := e.clientsLogin(allMem)
	rec = am.do("GET", "/projects", nil)
	clientsJSON(t, rec, &mine)
	if len(mine.Items) != 9 {
		t.Fatalf("all member sees %d", len(mine.Items))
	}

	// get one
	rec = master.do("GET", "/projects/"+pids[0], nil)
	expect(t, rec, 200, "")
	var one struct {
		Name        string   `json:"name"`
		Permissions []string `json:"permissions"`
		Usage       struct {
			TotalBytes int64 `json:"total_bytes"`
		} `json:"usage"`
		Pinned bool `json:"pinned"`
	}
	clientsJSON(t, rec, &one)
	if one.Name != "Project 2026-10" || len(one.Permissions) == 0 {
		t.Fatalf("get: %s", rec.Body)
	}
	expect(t, master.do("GET", "/projects/"+other["id"].(string), nil), 404, "not_found") // I8

	// pin: idempotent, max 8, pinned first
	for i := 0; i < 8; i++ {
		expect(t, master.do("PUT", "/projects/"+pids[i]+"/pin", nil), 204, "")
	}
	expect(t, master.do("PUT", "/projects/"+pids[0]+"/pin", nil), 204, "")
	expect(t, master.do("PUT", "/projects/"+pids[8]+"/pin", nil), 409, "pin_limit")
	if n := e.count(`SELECT count(*) FROM app.pinned_projects`); n != 8 {
		t.Fatalf("pins %d", n)
	}
	expect(t, master.do("DELETE", "/projects/"+pids[7]+"/pin", nil), 204, "")
	expect(t, master.do("DELETE", "/projects/"+pids[7]+"/pin", nil), 204, "")
	expect(t, master.do("PUT", "/projects/"+pids[8]+"/pin", nil), 204, "")
	rec = master.do("GET", "/projects/"+pids[8], nil)
	clientsJSON(t, rec, &one)
	if !one.Pinned {
		t.Fatal("not pinned")
	}
	// pinned come first, across pages
	rec = master.do("GET", "/projects?limit=4", nil)
	clientsJSON(t, rec, &mine)
	if len(mine.Items) != 4 || mine.NextCursor == "" || !mine.Items[0].Pinned || !mine.Items[3].Pinned {
		t.Fatalf("page1: %s", rec.Body)
	}
	seen := map[string]bool{}
	pinnedDone := false
	for guard := 0; guard < 5; guard++ {
		for _, it := range mine.Items {
			if seen[it.ID] {
				t.Fatalf("duplicate %s", it.ID)
			}
			seen[it.ID] = true
			if it.Pinned && pinnedDone {
				t.Fatal("pinned after unpinned")
			}
			pinnedDone = pinnedDone || !it.Pinned
		}
		if mine.NextCursor == "" {
			break
		}
		rec = master.do("GET", "/projects?limit=4&cursor="+mine.NextCursor, nil)
		expect(t, rec, 200, "")
		mine.Items, mine.NextCursor = nil, ""
		clientsJSON(t, rec, &mine)
	}
	if len(seen) != 9 {
		t.Fatalf("paged %d projects", len(seen))
	}
	rec = master.do("GET", "/projects?q=2026-13", nil)
	clientsJSON(t, rec, &mine)
	if len(mine.Items) != 1 {
		t.Fatalf("search: %s", rec.Body)
	}
	expect(t, master.do("GET", "/projects?cursor=zz", nil), 400, "validation_failed")

	// admin: scope=all lists every project, own grants none
	rec = e.admin.do("GET", "/projects?scope=all&limit=200", nil)
	expect(t, rec, 200, "")
	clientsJSON(t, rec, &mine)
	if len(mine.Items) != 10 {
		t.Fatalf("admin scope=all sees %d", len(mine.Items))
	}
	rec = e.admin.do("GET", "/projects", nil)
	clientsJSON(t, rec, &mine)
	if len(mine.Items) != 0 {
		t.Fatalf("admin scope=mine sees %d", len(mine.Items))
	}
	rec = e.admin.do("GET", "/projects/"+pids[0], nil)
	expect(t, rec, 200, "")
	clientsJSON(t, rec, &one)
	if len(one.Permissions) != 9 {
		t.Fatalf("admin permissions: %v", one.Permissions)
	}
}
