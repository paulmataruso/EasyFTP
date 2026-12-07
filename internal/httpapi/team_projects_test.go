// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func (e *clientsEnv) tpSetting(value string) {
	e.t.Helper()
	if _, err := e.pool.Exec(context.Background(),
		`INSERT INTO app.settings (section, value, version, updated_at) VALUES ('storage', $1::jsonb, 1, now())
		 ON CONFLICT (section) DO UPDATE SET value = EXCLUDED.value`, value); err != nil {
		e.t.Fatal(err)
	}
}

func (e *clientsEnv) tpMaster(name string) (clientsDoc, *client) {
	e.t.Helper()
	cl := e.clientsCreate(name, name+"@example.com")
	e.clientsActivate(cl.Master.ID)
	return cl, e.clientsLogin(cl.Master.ID)
}

func TestTeamProjectCreate(t *testing.T) {
	e := clientsSetup(t)
	cl, master := e.tpMaster("Alpha")
	other, otherMaster := e.tpMaster("Bravo")
	e.tpSetting(`{"client_project_quota_bytes": 7000}`)

	// session feature
	rec := master.do("GET", "/auth/session", nil)
	var sess struct {
		Features struct {
			CanCreateProjects bool `json:"can_create_projects"`
		} `json:"features"`
		ClientCapabilities []string `json:"client_capabilities"`
	}
	clientsJSON(t, rec, &sess)
	if !sess.Features.CanCreateProjects {
		t.Fatalf("session: %s", rec.Body)
	}

	// validation
	expect(t, master.do("POST", "/team/projects", map[string]any{"name": " "}), 400, "validation_failed")
	expect(t, master.do("POST", "/team/projects", map[string]any{"name": "N", "code": "bad code!"}), 400, "validation_failed")
	if n := e.count(`SELECT count(*) FROM app.projects`); n != 0 {
		t.Fatalf("failed creates left %d rows", n)
	}

	// create with generated code; a smuggled primary_client_id is ignored
	rec = master.do("POST", "/team/projects", map[string]any{"name": "Site A", "description": "d", "site_address": "1 Main St", "primary_client_id": other.ID})
	expect(t, rec, 201, "")
	var p struct{ ID, Code, Name string }
	clientsJSON(t, rec, &p)
	if p.Code != cl.Code+"-001" || p.Name != "Site A" {
		t.Fatalf("project: %+v (client code %s)", p, cl.Code)
	}
	if n := e.count(`SELECT count(*) FROM app.projects WHERE id=$1 AND primary_client_id=$2 AND quota_bytes=7000 AND created_by=$3`,
		mustPG(p.ID), mustPG(cl.ID), mustPG(cl.Master.ID)); n != 1 {
		t.Fatal("project row wrong (client, quota, creator)")
	}
	if n := e.count(`SELECT count(*) FROM app.project_grants WHERE project_id=$1 AND principal_type='client' AND principal_id=$2 AND profile='full' AND can_share AND revoked_at IS NULL`,
		mustPG(p.ID), mustPG(cl.ID)); n != 1 {
		t.Fatal("client grant missing")
	}
	var key string
	if err := e.pool.QueryRow(context.Background(), `SELECT storage_key::text FROM app.projects WHERE id=$1`, mustPG(p.ID)).Scan(&key); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(filepath.Join(e.root, "projects", key, "files")); err != nil || !st.IsDir() {
		t.Fatalf("storage dir: %v", err)
	}
	if !e.rec.has("ensure:"+p.ID) || !e.rec.has("project:"+p.ID) {
		t.Fatalf("propagation: %v", e.rec.calls)
	}
	if n := e.count(`SELECT count(*) FROM audit.events WHERE event_type='project.created' AND project_id=$1 AND actor_user_id=$2`, mustPG(p.ID), mustPG(cl.Master.ID)); n != 1 {
		t.Fatal("project.created audit with the master as actor")
	}
	if n := e.count(`SELECT count(*) FROM audit.events WHERE event_type='project.grant.added' AND project_id=$1`, mustPG(p.ID)); n != 1 {
		t.Fatal("grant audit")
	}

	// the sequence continues; an explicit code is honoured and kept unique
	rec = master.do("POST", "/team/projects", map[string]any{"name": "Site B"})
	expect(t, rec, 201, "")
	clientsJSON(t, rec, &p)
	if p.Code != cl.Code+"-002" {
		t.Fatalf("second code %s", p.Code)
	}
	expect(t, master.do("POST", "/team/projects", map[string]any{"name": "C", "code": "2026-77"}), 201, "")
	expect(t, master.do("POST", "/team/projects", map[string]any{"name": "D", "code": "2026-77"}), 409, "code_taken")

	// the project is visible to its own client and to nobody else
	rec = master.do("GET", "/team/projects", nil)
	expect(t, rec, 200, "")
	if !containsStr(rec.Body.String(), "Site A") {
		t.Fatalf("own list: %s", rec.Body)
	}
	if rec = otherMaster.do("GET", "/team/projects", nil); containsStr(rec.Body.String(), "Site A") {
		t.Fatal("other client sees the project")
	}
	expect(t, otherMaster.do("GET", "/projects/"+p.ID, nil), 404, "")

	// admin detail shows the client creator
	rec = e.admin.do("GET", "/admin/projects/"+p.ID, nil)
	expect(t, rec, 200, "")
	if !containsStr(rec.Body.String(), `"created_by_client":{"id":"`+cl.ID+`"`) {
		t.Fatalf("created_by_client: %s", rec.Body)
	}
}

func containsStr(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestTeamProjectCreateMemberAndSettingOff(t *testing.T) {
	e := clientsSetup(t)
	cl, master := e.tpMaster("Alpha")
	member := e.clientsLogin(e.clientsMember(cl.ID, "mem", "all_client_projects"))

	// a member cannot create (404, nothing written)
	expect(t, member.do("POST", "/team/projects", map[string]any{"name": "X"}), 404, "")
	rec := member.do("GET", "/auth/session", nil)
	if !containsStr(rec.Body.String(), `"can_create_projects":false`) {
		t.Fatalf("member session: %s", rec.Body)
	}
	// admin has no such capability either
	expect(t, e.admin.do("POST", "/team/projects", map[string]any{"name": "X"}), 404, "")

	// an all-projects member sees a master-created project
	expect(t, master.do("POST", "/team/projects", map[string]any{"name": "Shared"}), 201, "")
	rec = member.do("GET", "/projects", nil)
	if !containsStr(rec.Body.String(), "Shared") {
		t.Fatalf("member list: %s", rec.Body)
	}

	// setting off blocks the master and hides the feature
	e.tpSetting(`{"clients_can_create_projects": false}`)
	expect(t, master.do("POST", "/team/projects", map[string]any{"name": "Nope"}), 404, "")
	rec = master.do("GET", "/auth/session", nil)
	if !containsStr(rec.Body.String(), `"can_create_projects":false`) {
		t.Fatalf("session with setting off: %s", rec.Body)
	}
	if n := e.count(`SELECT count(*) FROM app.projects`); n != 1 {
		t.Fatalf("projects = %d", n)
	}

	// client sharing off: grant carries can_share=false
	e.tpSetting(`{}`)
	if _, err := e.pool.Exec(context.Background(), `UPDATE app.clients SET sharing_enabled=false WHERE id=$1`, mustPG(cl.ID)); err != nil {
		t.Fatal(err)
	}
	expect(t, master.do("POST", "/team/projects", map[string]any{"name": "NoShare"}), 201, "")
	if n := e.count(`SELECT count(*) FROM app.project_grants g JOIN app.projects p ON p.id=g.project_id WHERE p.name='NoShare' AND NOT g.can_share AND g.profile='full'`); n != 1 {
		t.Fatal("can_share should follow the client sharing switch")
	}
	// unlimited by default
	if n := e.count(`SELECT count(*) FROM app.projects WHERE name='NoShare' AND quota_bytes IS NULL`); n != 1 {
		t.Fatal("default is no quota")
	}
}
