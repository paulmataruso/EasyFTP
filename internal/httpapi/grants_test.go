// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/audit/killswitch"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	sftpgoclient "github.com/paulmataruso/easyftp/internal/sftpgo/client"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// ---------------------------------------------------------------- fixtures

type grantsSpy struct {
	mu                  sync.Mutex
	projects, users     []string
	suspended, clientsC []string
}

func (p *grantsSpy) UserChanged(id string) { p.mu.Lock(); p.users = append(p.users, id); p.mu.Unlock() }
func (p *grantsSpy) UserSuspended(id string) {
	p.mu.Lock()
	p.suspended = append(p.suspended, id)
	p.mu.Unlock()
}
func (p *grantsSpy) ClientChanged(id string) {
	p.mu.Lock()
	p.clientsC = append(p.clientsC, id)
	p.mu.Unlock()
}
func (p *grantsSpy) ProjectChanged(id string) {
	p.mu.Lock()
	p.projects = append(p.projects, id)
	p.mu.Unlock()
}

func (p *grantsSpy) counts() (projects, users int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.projects), len(p.users)
}

type grantsFakeSFTPGo struct {
	mu     sync.Mutex
	conns  []sftpgoclient.Connection
	closed []string
	health error
	listEr error
}

func (f *grantsFakeSFTPGo) ListConnections(context.Context) ([]sftpgoclient.Connection, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sftpgoclient.Connection(nil), f.conns...), f.listEr
}
func (f *grantsFakeSFTPGo) CloseConnection(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = append(f.closed, id)
	return nil
}
func (f *grantsFakeSFTPGo) CloseUserConnections(context.Context, string) (int, error) { return 0, nil }
func (f *grantsFakeSFTPGo) Healthz(context.Context) error                             { return f.health }

type grantsWorld struct {
	e                *env
	spy              *grantsSpy
	adminID          string
	clientA, clientB string
	masterA, masterB string
	projA, projB     string
	staffID          string
}

type grantsOpt func(*Deps)

func grantsNewWorld(t *testing.T, opts ...grantsOpt) *grantsWorld {
	t.Helper()
	spy := &grantsSpy{}
	e := newEnv(t, "http", func(d *Deps, _ *Options) {
		d.Propagator = spy
		for _, o := range opts {
			o(d)
		}
	})
	w := &grantsWorld{e: e, spy: spy}
	w.adminID = e.createUser(userSpec{username: "admin", password: strongPW})
	w.staffID = e.createUser(userSpec{username: "staffer", password: strongPW, kind: "staff"})
	w.clientA, w.masterA = w.seedClient("Alpha Co", "alpha", "alphamaster")
	w.clientB, w.masterB = w.seedClient("Beta Co", "beta", "betamaster")
	w.projA = w.seedProject("2026-001", "Alpha Tower", w.clientA)
	w.projB = w.seedProject("2026-002", "Beta Bridge", w.clientB)
	return w
}

func (w *grantsWorld) seedClient(name, code, master string) (clientID, masterID string) {
	w.e.t.Helper()
	q := store.Queries(w.e.pool)
	cid := ids.NewUUID()
	if _, err := q.CreateClient(context.Background(), sqlc.CreateClientParams{ID: cid, Name: name, Code: code, AllowedProtocols: []string{}, SharingEnabled: true, UploadRequestsEnabled: true}); err != nil {
		w.e.t.Fatal(err)
	}
	return ids.String(cid), w.seedClientUser(ids.String(cid), master, "master", "")
}

func (w *grantsWorld) seedClientUser(clientID, username, role, mode string) string {
	w.e.t.Helper()
	h, err := w.e.hasher.Hash(context.Background(), strongPW)
	if err != nil {
		w.e.t.Fatal(err)
	}
	id := ids.NewUUID()
	p := sqlc.CreateUserParams{ID: id, Kind: "client", Username: username, DisplayName: username, Status: "active", ClientID: ids.MustParse(clientID),
		PasswordHash: pgText(h), AllowedProtocols: []string{}, ClientRole: pgText(role), SecurityStamp: ids.NewUUID()}
	if mode != "" {
		p.MemberAccessMode = pgText(mode)
	}
	if _, err := store.Queries(w.e.pool).CreateUser(context.Background(), p); err != nil {
		w.e.t.Fatal(err)
	}
	return ids.String(id)
}

func (w *grantsWorld) seedProject(code, name, clientID string) string {
	w.e.t.Helper()
	id := ids.NewUUID()
	if _, err := store.Queries(w.e.pool).CreateProject(context.Background(), sqlc.CreateProjectParams{ID: id, Code: code, Name: name,
		PrimaryClientID: ids.MustParse(clientID), SharingEnabled: true, StorageKey: ids.NewUUID()}); err != nil {
		w.e.t.Fatal(err)
	}
	return ids.String(id)
}

// setStaffCaps gives the staff user's role capabilities.
func (w *grantsWorld) setStaffCaps(caps ...string) {
	w.e.t.Helper()
	if caps == nil {
		caps = []string{}
	}
	if _, err := w.e.pool.Exec(context.Background(), `UPDATE app.staff_roles SET capabilities = $1 WHERE id = (SELECT staff_role_id FROM app.users WHERE id = $2)`,
		caps, ids.MustParse(w.staffID)); err != nil {
		w.e.t.Fatal(err)
	}
}

func (w *grantsWorld) login(username string, reauth bool) *client2 {
	w.e.t.Helper()
	c := w.e.client()
	expect(w.e.t, c.login(username, strongPW), 200, "")
	if reauth {
		expect(w.e.t, c.do("POST", "/auth/reauth", gen.ReauthRequest{Password: strongPW}), 200, "")
	}
	return c
}

type client2 = client

func grantsJSON[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %T: %v: %s", v, err, rec.Body)
	}
	return v
}

func (w *grantsWorld) audits(eventType string, projectID string) int {
	if projectID == "" {
		// Audit rows survive between tests: scope to this world's admin.
		return w.e.count(`SELECT count(*) FROM audit.events WHERE event_type = $1 AND actor_user_id = $2`, eventType, ids.MustParse(w.adminID))
	}
	return w.e.count(`SELECT count(*) FROM audit.events WHERE event_type = $1 AND project_id = $2`, eventType, ids.MustParse(projectID))
}

func (w *grantsWorld) grantCount(projectID string) int {
	return w.e.count(`SELECT count(*) FROM app.project_grants WHERE project_id = $1 AND revoked_at IS NULL`, ids.MustParse(projectID))
}

var _ = pgtype.UUID{}
var _ = killswitch.Healthy

// ------------------------------------------------------------------- grants

func TestGrantsClientGrantLifecycle(t *testing.T) {
	w := grantsNewWorld(t)
	c := w.login("admin", true)
	base := "/admin/projects/" + w.projA + "/grants"

	rec := c.do("POST", base, gen.GrantCreate{PrincipalType: gen.GrantCreatePrincipalTypeClient, PrincipalId: grantsUUID(w.clientA), Profile: gen.ProfileFull})
	expect(t, rec, 201, "")
	g := grantsJSON[gen.ProjectGrant](t, rec)
	if g.Holder.Name != "Alpha Co" || g.Profile != gen.ProfileFull || !g.CanShare || g.AffectedUsers == nil || *g.AffectedUsers != 1 {
		t.Fatalf("grant: %+v", g)
	}
	if g.Permissions == nil || len(*g.Permissions) != 8 {
		t.Fatalf("permissions: %v", g.Permissions)
	}
	if w.audits("project.grant.added", w.projA) != 1 || w.e.count(`SELECT count(*) FROM audit.events WHERE event_type='project.grant.added' AND object_id = $1`, ids.MustParse(ids.String(grantsPG(g.Id)))) != 1 {
		t.Fatal("project.grant.added not audited with the grant as object")
	}
	if p, u := w.spy.counts(); p != 1 || u != 0 {
		t.Fatalf("propagation after create: projects %d users %d", p, u)
	}

	// Duplicate for the same principal.
	expect(t, c.do("POST", base, gen.GrantCreate{PrincipalType: gen.GrantCreatePrincipalTypeClient, PrincipalId: grantsUUID(w.clientA), Profile: gen.ProfileReadOnly}), 409, "grant_exists")

	// List.
	list := grantsJSON[gen.ProjectGrantList](t, c.do("GET", base, nil))
	if len(list.Items) != 1 || list.Items[0].Id != g.Id {
		t.Fatalf("list: %+v", list)
	}

	// Narrow it.
	rec = c.do("PATCH", base+"/"+openUUID(g.Id), gen.GrantUpdate{Profile: grantsProfile(gen.ProfileReadOnly), CanShare: ptr(false)})
	expect(t, rec, 200, "")
	g2 := grantsJSON[gen.ProjectGrant](t, rec)
	if g2.Profile != gen.ProfileReadOnly || g2.CanShare || len(*g2.Permissions) != 2 {
		t.Fatalf("updated: %+v", g2)
	}
	if w.audits("project.grant.changed", w.projA) != 1 {
		t.Fatal("project.grant.changed not audited")
	}
	var prev, next string
	if err := w.e.pool.QueryRow(context.Background(), `SELECT previous_value::text, new_value::text FROM audit.events WHERE event_type='project.grant.changed' AND project_id = $1`, ids.MustParse(w.projA)).Scan(&prev, &next); err != nil || prev == "" || next == "" {
		t.Fatalf("previous/new values: %v %q %q", err, prev, next)
	}
	// Custom needs permissions; unknown permission names are rejected.
	expect(t, c.do("PATCH", base+"/"+openUUID(g.Id), gen.GrantUpdate{Profile: grantsProfile(gen.ProfileCustom)}), 400, "validation_failed")
	expect(t, c.do("PATCH", base+"/"+openUUID(g.Id), gen.GrantUpdate{Profile: grantsProfile(gen.ProfileCustom), Permissions: &[]gen.Permission{"fly"}}), 400, "validation_failed")
	expect(t, c.do("PATCH", base+"/"+openUUID(g.Id), gen.GrantUpdate{Permissions: &[]gen.Permission{"list"}}), 400, "validation_failed")

	// Revoke.
	expect(t, c.do("DELETE", base+"/"+openUUID(g.Id), nil), 204, "")
	if w.audits("project.grant.revoked", w.projA) != 1 || w.grantCount(w.projA) != 0 {
		t.Fatal("revoke not recorded")
	}
	expect(t, c.do("DELETE", base+"/"+openUUID(g.Id), nil), 404, "not_found")
	expect(t, c.do("PATCH", base+"/"+openUUID(g.Id), gen.GrantUpdate{CanShare: ptr(true)}), 404, "not_found")
	if p, _ := w.spy.counts(); p != 3 {
		t.Fatalf("ProjectChanged calls %d, want 3", p)
	}
	// A revoked grant can be granted again.
	expect(t, c.do("POST", base, gen.GrantCreate{PrincipalType: gen.GrantCreatePrincipalTypeClient, PrincipalId: grantsUUID(w.clientA), Profile: gen.ProfileFull}), 201, "")
}

func TestGrantsDirectUserGrant(t *testing.T) {
	w := grantsNewWorld(t)
	c := w.login("admin", true)
	base := "/admin/projects/" + w.projA + "/grants"
	exp := grantsFuture()
	rec := c.do("POST", base, gen.GrantCreate{PrincipalType: gen.GrantCreatePrincipalTypeUser, PrincipalId: grantsUUID(w.staffID), Profile: gen.ProfileCustom,
		Permissions: &[]gen.Permission{"list", "download", "share"}, ExpiresAt: &exp, CanShare: ptr(false)})
	expect(t, rec, 201, "")
	g := grantsJSON[gen.ProjectGrant](t, rec)
	if g.Holder.PrincipalType != gen.GrantHolderPrincipalTypeUser || g.ExpiresAt == nil || g.CanShare || g.AffectedUsers != nil {
		t.Fatalf("direct grant: %+v", g)
	}
	if len(*g.Permissions) != 2 { // share is derived, never stored
		t.Fatalf("permissions: %v", *g.Permissions)
	}
	if p, u := w.spy.counts(); p != 1 || u != 1 || w.spy.users[0] != w.staffID {
		t.Fatalf("propagation: %d %d %v", p, u, w.spy.users)
	}
	// Client users and the portal admin cannot get direct grants; neither can unknown principals.
	expect(t, c.do("POST", base, gen.GrantCreate{PrincipalType: gen.GrantCreatePrincipalTypeUser, PrincipalId: grantsUUID(w.masterA), Profile: gen.ProfileFull}), 400, "validation_failed")
	expect(t, c.do("POST", base, gen.GrantCreate{PrincipalType: gen.GrantCreatePrincipalTypeUser, PrincipalId: grantsUUID(w.adminID), Profile: gen.ProfileFull}), 400, "validation_failed")
	expect(t, c.do("POST", base, gen.GrantCreate{PrincipalType: gen.GrantCreatePrincipalTypeUser, PrincipalId: grantsUUID(ids.String(ids.NewUUID())), Profile: gen.ProfileFull}), 400, "validation_failed")
	expect(t, c.do("POST", base, gen.GrantCreate{PrincipalType: gen.GrantCreatePrincipalTypeClient, PrincipalId: grantsUUID(w.clientB), Profile: gen.ProfileFull, ExpiresAt: grantsPast()}), 400, "validation_failed")
	// Revoking it refreshes the user too.
	expect(t, c.do("DELETE", base+"/"+openUUID(g.Id), nil), 204, "")
	if _, u := w.spy.counts(); u != 2 {
		t.Fatalf("UserChanged calls %d", u)
	}
}

func TestGrantsStepUpAndAuditRollback(t *testing.T) {
	w := grantsNewWorld(t)
	c := w.login("admin", false)
	base := "/admin/projects/" + w.projA + "/grants"
	body := gen.GrantCreate{PrincipalType: gen.GrantCreatePrincipalTypeClient, PrincipalId: grantsUUID(w.clientA), Profile: gen.ProfileFull}
	expect(t, c.do("POST", base, body), 403, "reauth_required")
	expect(t, c.do("POST", "/auth/reauth", gen.ReauthRequest{Password: strongPW}), 200, "")

	w.e.writer.fail.Store(true)
	expect(t, c.do("POST", base, body), 503, "audit_unavailable")
	w.e.writer.fail.Store(false)
	if w.grantCount(w.projA) != 0 {
		t.Fatal("create not rolled back")
	}
	if p, _ := w.spy.counts(); p != 0 {
		t.Fatal("propagated despite rollback")
	}
	rec := c.do("POST", base, body)
	expect(t, rec, 201, "")
	g := grantsJSON[gen.ProjectGrant](t, rec)

	w.e.writer.fail.Store(true)
	expect(t, c.do("PATCH", base+"/"+openUUID(g.Id), gen.GrantUpdate{Profile: grantsProfile(gen.ProfileReadOnly)}), 503, "audit_unavailable")
	expect(t, c.do("DELETE", base+"/"+openUUID(g.Id), nil), 503, "audit_unavailable")
	w.e.writer.fail.Store(false)
	if w.grantCount(w.projA) != 1 {
		t.Fatal("revoke not rolled back")
	}
	var prof string
	if err := w.e.pool.QueryRow(context.Background(), `SELECT profile FROM app.project_grants WHERE id=$1`, ids.MustParse(openUUID(g.Id))).Scan(&prof); err != nil || prof != "full" {
		t.Fatalf("update not rolled back: %v %s", err, prof)
	}
}

func TestGrantsDenialsAndIsolation(t *testing.T) {
	w := grantsNewWorld(t)
	admin := w.login("admin", true)
	rec := admin.do("POST", "/admin/projects/"+w.projB+"/grants", gen.GrantCreate{PrincipalType: gen.GrantCreatePrincipalTypeClient, PrincipalId: grantsUUID(w.clientB), Profile: gen.ProfileFull})
	expect(t, rec, 201, "")
	g := grantsJSON[gen.ProjectGrant](t, rec)
	rrec := admin.do("POST", "/admin/projects/"+w.projB+"/folder-rules", gen.FolderRuleWrite{Path: "/x", Audience: gen.Clients, Allowed: []gen.Permission{}})
	expect(t, rrec, 201, "")
	rule := grantsJSON[gen.FolderRule](t, rrec)

	probe := func(who string, c *client2) {
		t.Helper()
		pb := "/admin/projects/" + w.projB
		for _, r := range []*httptest.ResponseRecorder{
			c.do("GET", pb+"/grants", nil),
			c.do("POST", pb+"/grants", gen.GrantCreate{PrincipalType: gen.GrantCreatePrincipalTypeClient, PrincipalId: grantsUUID(w.clientA), Profile: gen.ProfileFull}),
			c.do("PATCH", pb+"/grants/"+openUUID(g.Id), gen.GrantUpdate{CanShare: ptr(false)}),
			c.do("DELETE", pb+"/grants/"+openUUID(g.Id), nil),
			c.do("GET", pb+"/folder-rules", nil),
			c.do("POST", pb+"/folder-rules", gen.FolderRuleWrite{Path: "/y", Audience: gen.Clients, Allowed: []gen.Permission{}}),
			c.do("PUT", pb+"/folder-rules/"+openUUID(rule.Id), gen.FolderRuleWrite{Path: "/y", Audience: gen.Clients, Allowed: []gen.Permission{}}),
			c.do("DELETE", pb+"/folder-rules/"+openUUID(rule.Id), nil),
			c.do("GET", pb+"/effective-access?user_id="+w.masterB, nil),
		} {
			if r.Code != 404 {
				t.Fatalf("%s: status %d: %s", who, r.Code, r.Body)
			}
		}
	}
	// Client A's master (client user) and B's master on A's side; staff without capabilities.
	probe("master A", w.login("alphamaster", true))
	w.setStaffCaps()
	probe("staff without caps", w.login("staffer", true))
	if w.grantCount(w.projB) != 1 {
		t.Fatal("project B grants changed by an unauthorised caller")
	}
	// Staff with only view_all may read but not change.
	w.setStaffCaps("projects.view_all")
	st := w.login("staffer", true)
	expect(t, st.do("GET", "/admin/projects/"+w.projB+"/grants", nil), 200, "")
	expect(t, st.do("GET", "/admin/projects/"+w.projB+"/folder-rules", nil), 200, "")
	expect(t, st.do("POST", "/admin/projects/"+w.projB+"/grants", gen.GrantCreate{PrincipalType: gen.GrantCreatePrincipalTypeClient, PrincipalId: grantsUUID(w.clientA), Profile: gen.ProfileFull}), 404, "not_found")
	// With grants.manage the same staff can.
	w.setStaffCaps("projects.grants.manage")
	st = w.login("staffer", true)
	expect(t, st.do("POST", "/admin/projects/"+w.projB+"/grants", gen.GrantCreate{PrincipalType: gen.GrantCreatePrincipalTypeClient, PrincipalId: grantsUUID(w.clientA), Profile: gen.ProfileFull}), 201, "")
	// Unknown project.
	expect(t, admin.do("GET", "/admin/projects/"+ids.String(ids.NewUUID())+"/grants", nil), 404, "not_found")
	// An audit row for a denial of the master.
	if w.e.count(`SELECT count(*) FROM audit.events WHERE event_type='security.access.denied'`) == 0 {
		t.Fatal("denials not audited")
	}
}

// ------------------------------------------------------------------ rules

func TestGrantsFolderRules(t *testing.T) {
	w := grantsNewWorld(t)
	c := w.login("admin", false) // folder rules need no step-up
	base := "/admin/projects/" + w.projA + "/folder-rules"

	rec := c.do("POST", base, gen.FolderRuleWrite{Path: "/02 Drawings//Superseded/./", Audience: gen.Clients, Allowed: []gen.Permission{"list", "download"}})
	expect(t, rec, 201, "")
	r1 := grantsJSON[gen.FolderRule](t, rec)
	if r1.Path != "/02 Drawings/Superseded" || r1.Effect != gen.FolderRuleEffectReadOnly || r1.Principal != nil || r1.CreatedBy == nil {
		t.Fatalf("rule: %+v", r1)
	}
	if p, _ := w.spy.counts(); p != 1 {
		t.Fatalf("ProjectChanged %d", p)
	}
	rec = c.do("POST", base, gen.FolderRuleWrite{Path: "/Private", Audience: gen.Principal, PrincipalType: ptr(gen.FolderRuleWritePrincipalTypeClient), PrincipalId: grantsUUIDp(w.clientA), Allowed: []gen.Permission{}})
	expect(t, rec, 201, "")
	r2 := grantsJSON[gen.FolderRule](t, rec)
	if r2.Effect != gen.FolderRuleEffectHidden || r2.Principal == nil || r2.Principal.Name != "Alpha Co" {
		t.Fatalf("principal rule: %+v", r2)
	}
	rec = c.do("POST", base, gen.FolderRuleWrite{Path: "/Members", Audience: gen.ClientMembers, Allowed: []gen.Permission{"list", "upload"}})
	expect(t, rec, 201, "")
	if grantsJSON[gen.FolderRule](t, rec).Effect != gen.FolderRuleEffectCustom {
		t.Fatal("effect custom")
	}
	// Validation.
	for name, b := range map[string]gen.FolderRuleWrite{
		"dotdot":          {Path: "/a/../b", Audience: gen.Clients, Allowed: []gen.Permission{}},
		"backslash":       {Path: `/a\b`, Audience: gen.Clients, Allowed: []gen.Permission{}},
		"bad audience":    {Path: "/a", Audience: "everyone", Allowed: []gen.Permission{}},
		"no principal":    {Path: "/a", Audience: gen.Principal, Allowed: []gen.Permission{}},
		"stray principal": {Path: "/a", Audience: gen.Clients, PrincipalType: ptr(gen.FolderRuleWritePrincipalTypeUser), PrincipalId: grantsUUIDp(w.staffID), Allowed: []gen.Permission{}},
		"bad perm":        {Path: "/a", Audience: gen.Clients, Allowed: []gen.Permission{"fly"}},
		"unknown user":    {Path: "/a", Audience: gen.Principal, PrincipalType: ptr(gen.FolderRuleWritePrincipalTypeUser), PrincipalId: grantsUUIDp(ids.String(ids.NewUUID())), Allowed: []gen.Permission{}},
	} {
		if r := c.do("POST", base, b); r.Code != 400 {
			t.Fatalf("%s: status %d: %s", name, r.Code, r.Body)
		}
	}
	// Duplicate (case-insensitive path).
	expect(t, c.do("POST", base, gen.FolderRuleWrite{Path: "/02 drawings/superseded", Audience: gen.Clients, Allowed: []gen.Permission{}}), 409, "rule_exists")

	list := grantsJSON[gen.FolderRuleList](t, c.do("GET", base, nil))
	if len(list.Items) != 3 {
		t.Fatalf("list: %d", len(list.Items))
	}

	// Replace and delete.
	rec = c.do("PUT", base+"/"+openUUID(r1.Id), gen.FolderRuleWrite{Path: "/02 Drawings", Audience: gen.NonAdmins, Allowed: []gen.Permission{"list"}})
	expect(t, rec, 200, "")
	if u := grantsJSON[gen.FolderRule](t, rec); u.Path != "/02 Drawings" || u.Audience != gen.NonAdmins {
		t.Fatalf("updated: %+v", u)
	}
	expect(t, c.do("PUT", base+"/"+openUUID(r1.Id), gen.FolderRuleWrite{Path: "/Private", Audience: gen.Principal, PrincipalType: ptr(gen.FolderRuleWritePrincipalTypeClient), PrincipalId: grantsUUIDp(w.clientA), Allowed: []gen.Permission{}}), 409, "rule_exists")
	expect(t, c.do("DELETE", base+"/"+openUUID(r2.Id), nil), 204, "")
	expect(t, c.do("DELETE", base+"/"+openUUID(r2.Id), nil), 404, "not_found")
	if n := w.audits("folder.permissions.changed", w.projA); n != 5 {
		t.Fatalf("folder.permissions.changed events: %d", n)
	}
	var path, prev string
	if err := w.e.pool.QueryRow(context.Background(), `SELECT object_path, COALESCE(previous_value::text,'') FROM audit.events WHERE event_type='folder.permissions.changed' AND project_id = $1 ORDER BY recorded_at DESC LIMIT 1`, ids.MustParse(w.projA)).Scan(&path, &prev); err != nil || path != "/Private" || prev == "" {
		t.Fatalf("delete event: %v %q %q", err, path, prev)
	}

	// Rollback on audit failure.
	w.e.writer.fail.Store(true)
	expect(t, c.do("POST", base, gen.FolderRuleWrite{Path: "/zzz", Audience: gen.Clients, Allowed: []gen.Permission{}}), 503, "audit_unavailable")
	expect(t, c.do("PUT", base+"/"+openUUID(r1.Id), gen.FolderRuleWrite{Path: "/zzz", Audience: gen.Clients, Allowed: []gen.Permission{}}), 503, "audit_unavailable")
	expect(t, c.do("DELETE", base+"/"+openUUID(r1.Id), nil), 503, "audit_unavailable")
	w.e.writer.fail.Store(false)
	if n := w.e.count(`SELECT count(*) FROM app.folder_rules WHERE project_id=$1`, ids.MustParse(w.projA)); n != 2 {
		t.Fatalf("rules after rollback: %d", n)
	}
	var cur string
	if err := w.e.pool.QueryRow(context.Background(), `SELECT path FROM app.folder_rules WHERE id=$1`, ids.MustParse(openUUID(r1.Id))).Scan(&cur); err != nil || cur != "/02 Drawings" {
		t.Fatalf("rule changed by failed update: %v %s", err, cur)
	}
}

// ---------------------------------------------------------- effective access

func TestGrantsEffectiveAccess(t *testing.T) {
	w := grantsNewWorld(t)
	c := w.login("admin", true)
	pa := "/admin/projects/" + w.projA
	member := w.seedClientUser(w.clientA, "alphamember", "member", "all_client_projects")
	expect(t, c.do("POST", pa+"/grants", gen.GrantCreate{PrincipalType: gen.GrantCreatePrincipalTypeClient, PrincipalId: grantsUUID(w.clientA), Profile: gen.ProfileContributor}), 201, "")
	expect(t, c.do("POST", pa+"/folder-rules", gen.FolderRuleWrite{Path: "/Contracts", Audience: gen.ClientMembers, Allowed: []gen.Permission{"list", "download"}}), 201, "")
	expect(t, c.do("POST", pa+"/folder-rules", gen.FolderRuleWrite{Path: "/Secret", Audience: gen.ClientMembers, Allowed: []gen.Permission{}}), 201, "")

	get := func(user, path string) gen.EffectiveAccess {
		t.Helper()
		q := "?user_id=" + user
		if path != "" {
			q += "&path=" + grantsQuery(path)
		}
		rec := c.do("GET", pa+"/effective-access"+q, nil)
		expect(t, rec, 200, "")
		return grantsJSON[gen.EffectiveAccess](t, rec)
	}
	has := func(a gen.EffectiveAccess, p gen.Permission) bool {
		for _, x := range a.Permissions {
			if x == p {
				return true
			}
		}
		return false
	}
	res := func(a gen.EffectiveAccess, p gen.Permission) (bool, string, string) {
		for _, r := range a.Results {
			if r.Permission == p {
				code := ""
				if r.ReasonCode != nil {
					code = *r.ReasonCode
				}
				return r.Allowed, r.Reason, code
			}
		}
		t.Fatalf("no result for %s", p)
		return false, "", ""
	}

	root := get(member, "")
	if root.Path != "/" || !has(root, "upload") || has(root, "delete") || root.Profile == nil || *root.Profile != gen.ProfileContributor || len(root.Results) != 9 {
		t.Fatalf("root: %+v", root)
	}
	if ok, _, code := res(root, "delete"); ok || code != "no_active_grant" {
		t.Fatalf("delete reason: %v %q", ok, code)
	}
	if len(root.Sources) < 2 {
		t.Fatalf("sources: %+v", root.Sources)
	}
	if root.HiddenPaths == nil || len(*root.HiddenPaths) != 1 || (*root.HiddenPaths)[0] != "/Secret" {
		t.Fatalf("hidden paths: %v", root.HiddenPaths)
	}
	ro := get(member, "/Contracts/2026")
	if has(ro, "upload") || !has(ro, "download") {
		t.Fatalf("read-only path: %+v", ro.Permissions)
	}
	if ok, reason, code := res(ro, "upload"); ok || code != "folder_rule" || reason == "" {
		t.Fatalf("upload reason: %v %q %q", ok, reason, code)
	}
	hid := get(member, "/Secret")
	if len(hid.Permissions) != 0 {
		t.Fatalf("hidden: %+v", hid.Permissions)
	}
	// The master is not a member: rules for members do not apply.
	if m := get(w.masterA, "/Secret"); !has(m, "list") {
		t.Fatalf("master: %+v", m.Permissions)
	}
	// Client B has nothing here: a denied decision is still a 200 with reasons.
	none := get(w.masterB, "")
	if len(none.Permissions) != 0 || len(none.Results) != 9 {
		t.Fatalf("no access: %+v", none)
	}
	if ok, _, code := res(none, "list"); ok || code != "no_active_grant" {
		t.Fatalf("no access reason: %q", code)
	}
	// The portal admin has everything.
	if a := get(w.adminID, ""); !has(a, "delete") || a.Sources[0].Type != gen.EffectiveAccessSourcesTypeFilesAccessAll {
		t.Fatalf("admin: %+v", a)
	}
	// Errors.
	expect(t, c.do("GET", pa+"/effective-access", nil), 400, "validation_failed")
	expect(t, c.do("GET", pa+"/effective-access?user_id="+member+"&path=/a/../b", nil), 400, "validation_failed")
	expect(t, c.do("GET", pa+"/effective-access?user_id="+ids.String(ids.NewUUID()), nil), 404, "not_found")
	// Client users may not use it at all.
	m := w.login("alphamember", false)
	expect(t, m.do("GET", pa+"/effective-access?user_id="+member, nil), 404, "not_found")
}

// ---------------------------------------------------------------- helpers

func grantsUUID(s string) gen.Uuid { return gen.Uuid(mustUUID(s)) }
func grantsUUIDp(s string) *gen.Uuid {
	u := grantsUUID(s)
	return &u
}
func openUUID(u gen.Uuid) string               { return fmt.Sprint(u) }
func grantsProfile(p gen.Profile) *gen.Profile { return &p }
