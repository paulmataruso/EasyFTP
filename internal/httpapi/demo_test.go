// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
)

// demoEnv wires an env with the storage core and a demo content directory
// holding a known set of sample files.
type demoEnv struct {
	*env
	admin     *client
	dataRoot  string
	demoFiles int
}

func demoSetup(t *testing.T) *demoEnv {
	t.Helper()
	dataRoot := t.TempDir()
	t.Setenv("EASYFTP_DATA_ROOT", dataRoot)

	// A demo content directory with two top-level files and one in a sub-folder.
	content := t.TempDir()
	for _, f := range []string{"readme.txt", "plan.dxf"} {
		if err := os.WriteFile(filepath.Join(content, f), []byte("demo "+f), 0o640); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(content, "sub"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(content, "sub", "nested.bin"), []byte("nested"), 0o640); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EASYFTP_DEMO_DIR", content)

	fs, err := files.OpenFS(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fs.Close() })
	set := files.DefaultSettings(false)

	e := newEnv(t, "http", func(d *Deps, _ *Options) {
		d.Ext.Files = files.New(d.DB.(*pgxpool.Pool), fs, filesSettingsRef{&set}, nil)
	})
	e.createUser(userSpec{username: "admin", password: strongPW})
	c := e.client()
	expect(t, c.login("admin", strongPW), 200, "")
	return &demoEnv{env: e, admin: c, dataRoot: dataRoot, demoFiles: 3}
}

func TestDemoDataSeedStatusDelete(t *testing.T) {
	e := demoSetup(t)

	// Absent to start.
	rec := e.admin.do("GET", "/admin/demo-data", nil)
	expect(t, rec, 200, "")
	var st gen.DemoDataStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.Present || st.Clients != 0 || st.Projects != 0 || st.Files != 0 {
		t.Fatalf("expected empty status, got %+v", st)
	}

	// Seed.
	rec = e.admin.do("POST", "/admin/demo-data", map[string]any{})
	expect(t, rec, 201, "")
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if !st.Present || st.Clients != 1 || st.Projects != 1 || st.Files != e.demoFiles {
		t.Fatalf("after seed want present 1 client 1 project %d files, got %+v", e.demoFiles, st)
	}

	// GET reflects the same counts.
	rec = e.admin.do("GET", "/admin/demo-data", nil)
	expect(t, rec, 200, "")
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if !st.Present || st.Projects != 1 || st.Files != e.demoFiles {
		t.Fatalf("GET after seed: %+v", st)
	}

	// The "Demo" folder and its files exist on disk under the project storage.
	if n := e.count(`SELECT count(*) FROM app.file_nodes n JOIN app.projects p ON p.id=n.project_id WHERE p.is_demo AND n.kind='dir'`); n < 2 {
		t.Fatalf("want at least the Demo folder and a sub-folder, got %d dirs", n)
	}

	// Seeding again conflicts.
	expect(t, e.admin.do("POST", "/admin/demo-data", map[string]any{}), 409, "demo_exists")

	// Delete needs step-up.
	expect(t, e.admin.do("DELETE", "/admin/demo-data", nil), 403, "reauth_required")
	expect(t, e.admin.do("POST", "/auth/reauth", gen.ReauthRequest{Password: strongPW}), 200, "")

	rec = e.admin.do("DELETE", "/admin/demo-data", nil)
	expect(t, rec, 200, "")
	var rm gen.DemoDataRemoved
	if err := json.Unmarshal(rec.Body.Bytes(), &rm); err != nil {
		t.Fatal(err)
	}
	if rm.Clients != 1 || rm.Projects != 1 || rm.Files != e.demoFiles {
		t.Fatalf("remove counts: %+v", rm)
	}

	// Absent again, and all is_demo rows gone.
	rec = e.admin.do("GET", "/admin/demo-data", nil)
	expect(t, rec, 200, "")
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.Present || st.Clients != 0 || st.Projects != 0 || st.Files != 0 {
		t.Fatalf("after delete want empty, got %+v", st)
	}
	if n := e.count(`SELECT count(*) FROM app.users WHERE is_demo`); n != 0 {
		t.Fatalf("demo users remain: %d", n)
	}
	if n := e.count(`SELECT count(*) FROM app.clients WHERE is_demo`); n != 0 {
		t.Fatalf("demo clients remain: %d", n)
	}

	// A second delete is idempotent.
	expect(t, e.admin.do("POST", "/auth/reauth", gen.ReauthRequest{Password: strongPW}), 200, "")
	rec = e.admin.do("DELETE", "/admin/demo-data", nil)
	expect(t, rec, 200, "")
	if err := json.Unmarshal(rec.Body.Bytes(), &rm); err != nil {
		t.Fatal(err)
	}
	if rm.Clients != 0 || rm.Projects != 0 || rm.Files != 0 {
		t.Fatalf("second delete should remove nothing: %+v", rm)
	}
}

// A user without projects.manage is denied on every demo-data endpoint. The
// portal hides capability denials as 404 (not 403) so IDs never leak.
func TestDemoDataNonAdminDenied(t *testing.T) {
	e := demoSetup(t)
	e.createUser(userSpec{username: "nobody", password: strongPW, kind: "staff"})
	staff := e.client()
	expect(t, staff.login("nobody", strongPW), 200, "")

	expect(t, staff.do("GET", "/admin/demo-data", nil), 404, "not_found")
	expect(t, staff.do("POST", "/admin/demo-data", map[string]any{}), 404, "not_found")
	expect(t, staff.do("DELETE", "/admin/demo-data", nil), 404, "not_found")

	// Unauthenticated callers get 401.
	anon := e.client()
	expect(t, anon.do("GET", "/admin/demo-data", nil), 401, "")
}
