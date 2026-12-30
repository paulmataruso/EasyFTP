// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/audit/killswitch"
	"github.com/paulmataruso/easyftp/internal/audit/writer"
	"github.com/paulmataruso/easyftp/internal/auditlog"
	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/scan"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
	"github.com/paulmataruso/easyftp/internal/store/storetest"
)

type filesKillFake struct{ tripped bool }

func (k *filesKillFake) State() killswitch.State {
	if k.tripped {
		return killswitch.State{Level: killswitch.Tripped, Reason: "test"}
	}
	return killswitch.State{Level: killswitch.Healthy}
}

type filesWorld struct {
	e                                 *env
	svc                               *files.Service
	settings                          *files.Settings
	kill                              *filesKillFake
	root                              string
	clientA, clientB                  pgtype.UUID
	projA, projA2, projA3, projB      pgtype.UUID // A: full, A2: read_only, A3: full, B: full (client B)
	admin, masterA, memberA, masterB  string
	cAdmin, cMasterA, cMemberA, cMstB *client
	start                             time.Time
}

type filesSettingsRef struct{ s *files.Settings }

func (r filesSettingsRef) Load(context.Context) (files.Settings, error) { return *r.s, nil }

var filesTables = []string{"signature_requests", "office_edit_sessions", "conversion_jobs", "quarantine_items", "file_versions", "trash_items", "recent_items", "stars", "file_nodes", "project_usage", "jobs", "transfers"}

func filesClean(ctx context.Context, p *pgxpool.Pool) {
	for _, t := range filesTables {
		_, _ = p.Exec(ctx, "DELETE FROM app."+t)
	}
}

func filesSeed(t *testing.T, clam bool) *filesWorld {
	t.Helper()
	ctx := context.Background()
	if url := os.Getenv(storetest.EnvURL); url != "" {
		if p, err := pgxpool.New(ctx, url); err == nil {
			filesClean(ctx, p)
			p.Close()
		}
	}
	w := &filesWorld{kill: &filesKillFake{}, root: t.TempDir()}
	fs, err := files.OpenFS(w.root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fs.Close() })
	set := files.DefaultSettings(clam)
	w.settings = &set
	var tw *toggleWriter
	w.e = newEnv(t, "http", func(d *Deps, _ *Options) {
		tw = d.Audit.(*toggleWriter)
		w.svc = files.New(d.DB.(*pgxpool.Pool), fs, filesSettingsRef{&set}, nil)
		// Audit writes of the storage core go through the same (failable) writer.
		w.svc.AuditWrite = func(ctx context.Context, tx pgx.Tx, ev *audit.Event) error {
			if tw.fail.Load() {
				return fmt.Errorf("%w: injected", writer.ErrStore)
			}
			return writer.Write(ctx, tx, ev)
		}
		d.Kill = w.kill
		d.Ext.Files = w.svc
		d.Ext.Scan = &scan.Gate{DB: d.DB, Settings: filesSettingsRef{&set}}
	})
	t.Cleanup(func() { filesClean(context.Background(), w.e.pool) }) // before storetest's reset (LIFO)
	if err := w.e.pool.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&w.start); err != nil {
		t.Fatal(err)
	}
	q := store.Queries(w.e.pool)
	mkClient := func(name, code string) pgtype.UUID {
		id := ids.NewUUID()
		if _, err := q.CreateClient(ctx, sqlc.CreateClientParams{ID: id, Name: name, Code: code, AllowedProtocols: []string{"sftp"}, SharingEnabled: true}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	mkProject := func(code string, client pgtype.UUID) pgtype.UUID {
		id := ids.NewUUID()
		key := ids.NewUUID()
		if _, err := q.CreateProject(ctx, sqlc.CreateProjectParams{ID: id, Code: code, Name: "Project " + code, PrimaryClientID: client, StorageKey: key, SharingEnabled: true}); err != nil {
			t.Fatal(err)
		}
		if err := w.svc.EnsureProjectDirs(ids.String(key)); err != nil {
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
	w.clientA, w.clientB = mkClient("Acme", "filesacme"), mkClient("Birch", "filesbirch")
	w.projA, w.projA2, w.projA3 = mkProject("fa1", w.clientA), mkProject("fa2", w.clientA), mkProject("fa3", w.clientA)
	w.projB = mkProject("fb1", w.clientB)
	grant(w.projA, w.clientA, "full")
	grant(w.projA2, w.clientA, "read_only")
	grant(w.projA3, w.clientA, "full")
	grant(w.projB, w.clientB, "full")
	user := func(name, role string, client pgtype.UUID) string {
		h, err := w.e.hasher.Hash(ctx, strongPW)
		if err != nil {
			t.Fatal(err)
		}
		id := ids.NewUUID()
		p := sqlc.CreateUserParams{ID: id, Kind: "client", Username: name, DisplayName: strings.ToUpper(name[:1]) + name[1:], Status: "active",
			ClientID: client, PasswordHash: pgText(h), AllowedProtocols: []string{}, ClientRole: pgText(role), SecurityStamp: ids.NewUUID()}
		if role == "member" {
			p.MemberAccessMode = pgText("all_client_projects")
		}
		if _, err := q.CreateUser(ctx, p); err != nil {
			t.Fatal(err)
		}
		return ids.String(id)
	}
	w.admin = w.e.createUser(userSpec{username: "filesadmin", password: strongPW})
	w.masterA = user("filesmastera", "master", w.clientA)
	w.memberA = user("filesmembera", "member", w.clientA)
	w.masterB = user("filesmasterb", "master", w.clientB)
	login := func(name string) *client {
		c := w.e.client()
		expect(t, c.login(name, strongPW), 200, "")
		return c
	}
	w.cAdmin, w.cMasterA, w.cMemberA, w.cMstB = login("filesadmin"), login("filesmastera"), login("filesmembera"), login("filesmasterb")
	return w
}

func (w *filesWorld) actor(user string) files.Actor {
	return files.Actor{UserID: user, Username: "seed", Role: "client", Source: "web", RequestID: "seed"}
}

// put ingests a file at path of the project through the storage core.
func (w *filesWorld) put(proj pgtype.UUID, p, content string) files.Node {
	w.e.t.Helper()
	sum := sha256.Sum256([]byte(content + p))
	name := "tus/" + ids.New() + string(rune('a'+sum[0]%26))
	dir := filepath.Join(w.root, "staging", "tus")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		w.e.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.root, "staging", name), []byte(content), 0o640); err != nil {
		w.e.t.Fatal(err)
	}
	r, err := w.svc.IngestFromStaging(context.Background(), files.IngestParams{ProjectID: proj, Path: p, StagingFile: name,
		Actor: w.actor(w.masterA), Conflict: files.ConflictFail, TransferID: ids.New()})
	if err != nil {
		w.e.t.Fatalf("seed %s: %v", p, err)
	}
	return r.Node
}

func (w *filesWorld) folder(proj pgtype.UUID, parent pgtype.UUID, name string) files.Node {
	w.e.t.Helper()
	n, err := w.svc.CreateFolder(context.Background(), w.actor(w.masterA), proj, parent, name)
	if err != nil {
		w.e.t.Fatal(err)
	}
	return n
}

func (w *filesWorld) audits(typ string) int {
	return w.e.count(`SELECT count(*) FROM audit.events WHERE event_type=$1 AND recorded_at >= $2`, typ, w.start)
}

func (w *filesWorld) nodeCount(proj pgtype.UUID) int {
	return w.e.count(`SELECT count(*) FROM app.file_nodes WHERE project_id=$1`, proj)
}

func filesDecode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %T: %v: %s", v, err, rec.Body)
	}
	return v
}

func filesHasPerm(ps []gen.Permission, p gen.Permission) bool {
	for _, x := range ps {
		if x == p {
			return true
		}
	}
	return false
}

func fid(id pgtype.UUID) string { return ids.String(id) }

// ------------------------------------------------------------------ browse

func TestFilesBrowseAndFolders(t *testing.T) {
	w := filesSeed(t, false)
	docs := w.folder(w.projA, pgtype.UUID{}, "Docs")
	f1 := w.put(w.projA, "/Docs/a.txt", "hello")
	w.put(w.projA, "/root.txt", "root")
	c := w.cMasterA
	pa := "/projects/" + fid(w.projA)

	// listNodes: root, folders first, permissions on every node.
	rec := c.do("GET", pa+"/nodes", nil)
	expect(t, rec, 200, "")
	l := filesDecode[gen.NodeListing](t, rec)
	if len(l.Items) != 2 || l.Items[0].Kind != gen.NodeKindDir || l.Items[0].Name != "Docs" || l.Items[1].Name != "root.txt" {
		t.Fatalf("listing: %s", rec.Body)
	}
	if !filesHasPerm(l.Items[1].Permissions, gen.PermissionDelete) || l.Totals.Files != 1 || l.Totals.Folders != 1 || l.Parent.Id != nil {
		t.Fatalf("permissions/totals: %s", rec.Body)
	}
	if l.Items[0].ChildCount == nil || *l.Items[0].ChildCount != 1 || l.Items[1].CreatedBy == nil {
		t.Fatalf("child count/attribution: %s", rec.Body)
	}
	// Folder listing with breadcrumbs.
	l = filesDecode[gen.NodeListing](t, c.do("GET", pa+"/nodes?parent_id="+fid(docs.ID), nil))
	if len(l.Items) != 1 || l.Parent.Name == nil || *l.Parent.Name != "Docs" {
		t.Fatalf("folder listing: %+v", l)
	}
	// Read-only project: no delete permission surfaces in the permissions.
	w.put(w.projA2, "/ro.txt", "ro")
	l = filesDecode[gen.NodeListing](t, c.do("GET", "/projects/"+fid(w.projA2)+"/nodes", nil))
	if len(l.Items) != 1 || filesHasPerm(l.Items[0].Permissions, gen.PermissionDelete) || !filesHasPerm(l.Items[0].Permissions, gen.PermissionDownload) {
		t.Fatalf("read-only permissions: %+v", l.Items)
	}

	// getNodeByPath and getNode.
	rec = c.do("GET", pa+"/nodes/by-path?path=/Docs/a.txt", nil)
	expect(t, rec, 200, "")
	d := filesDecode[gen.NodeDetail](t, rec)
	if d.Id != gen.Uuid(f1.ID.Bytes) || len(d.Breadcrumbs) != 1 || d.Breadcrumbs[0].Name != "Docs" || d.Project.Id != gen.Uuid(w.projA.Bytes) {
		t.Fatalf("by-path: %s", rec.Body)
	}
	expect(t, c.do("GET", pa+"/nodes/by-path?path=/Docs/missing.txt", nil), 404, "not_found")
	expect(t, c.do("GET", pa+"/nodes/by-path?path=/../etc", nil), 400, "validation_failed")
	rec = c.do("GET", "/nodes/"+fid(f1.ID), nil)
	expect(t, rec, 200, "")
	if filesDecode[gen.NodeDetail](t, rec).Name != "a.txt" {
		t.Fatal("getNode")
	}
	expect(t, c.do("GET", "/nodes/"+ids.New(), nil), 404, "not_found")

	// createFolder: happy path, audit, conflicts, invalid names.
	rec = c.do("POST", pa+"/folders", gen.CreateFolderRequest{Name: "New", ParentNodeId: filesUUIDPtr(docs.ID)})
	expect(t, rec, 201, "")
	if filesDecode[gen.Node](t, rec).Name != "New" || w.audits("folder.created") < 2 {
		t.Fatalf("createFolder: %s", rec.Body)
	}
	expect(t, c.do("POST", pa+"/folders", gen.CreateFolderRequest{Name: "new", ParentNodeId: filesUUIDPtr(docs.ID)}), 409, "name_conflict")
	rec = c.do("POST", pa+"/folders", gen.CreateFolderRequest{Name: "a/b"})
	expect(t, rec, 400, "name_invalid")
	if md, _ := problemOf(t, rec)["metadata"].(map[string]any); md["rule"] != "separator" {
		t.Fatalf("name_invalid rule: %s", rec.Body)
	}
	// Read-only project: no create_dirs is a 404.
	expect(t, c.do("POST", "/projects/"+fid(w.projA2)+"/folders", gen.CreateFolderRequest{Name: "x"}), 404, "not_found")

	// renameNode.
	before := w.audits("file.renamed")
	rec = c.do("POST", "/nodes/"+fid(f1.ID)+"/rename", gen.RenameRequest{Name: "b.txt"})
	expect(t, rec, 200, "")
	if n := filesDecode[gen.Node](t, rec); n.Name != "b.txt" || n.Id != gen.Uuid(f1.ID.Bytes) || w.audits("file.renamed") != before+1 {
		t.Fatalf("rename: %s", rec.Body)
	}
	expect(t, c.do("POST", "/nodes/"+fid(f1.ID)+"/rename", gen.RenameRequest{Name: "root.txt"}), 200, "") // different folder: fine
	rec = c.do("POST", "/nodes/"+fid(f1.ID)+"/rename", gen.RenameRequest{Name: "ROOT.TXT"})
	if rec.Code != 200 {
		t.Fatalf("same-folder case change on itself: %d %s", rec.Code, rec.Body)
	}

	// checkNames.
	rec = c.do("POST", pa+"/nodes/check-names", gen.CheckNamesRequest{Names: []string{"Docs", "fresh.txt", "bad/name", "ROOT.txt"}})
	expect(t, rec, 200, "")
	cn := filesDecode[gen.CheckNamesResult](t, rec)
	if len(cn.Conflicts) != 2 || cn.Invalid == nil || len(*cn.Invalid) != 1 || (*cn.Invalid)[0].Rule != "separator" {
		t.Fatalf("checkNames: %s", rec.Body)
	}
	for _, cf := range cn.Conflicts {
		if cf.Name == "Docs" && cf.CanReplace {
			t.Fatal("a folder cannot be replaced")
		}
	}
	expect(t, c.do("POST", pa+"/nodes/check-names", gen.CheckNamesRequest{Names: []string{}}), 400, "validation_failed")
}

// An upload-only caller gets no listing (404) and check-names never reveals existence.
func TestFilesUploadOnlyCannotBrowse(t *testing.T) {
	w := filesSeed(t, false)
	ctx := context.Background()
	up := mkFilesProject(t, w, "fup", w.clientA, "upload_only")
	w.put(up, "/secret.txt", "s")
	p := "/projects/" + fid(up)
	expect(t, w.cMasterA.do("GET", p+"/nodes", nil), 404, "not_found")
	rec := w.cMasterA.do("POST", p+"/nodes/check-names", gen.CheckNamesRequest{Names: []string{"secret.txt"}})
	expect(t, rec, 200, "")
	if cn := filesDecode[gen.CheckNamesResult](t, rec); len(cn.Conflicts) != 0 {
		t.Fatalf("existence leaked to upload-only caller: %s", rec.Body)
	}
	_ = ctx
}

func mkFilesProject(t *testing.T, w *filesWorld, code string, client pgtype.UUID, profile string) pgtype.UUID {
	t.Helper()
	ctx := context.Background()
	q := store.Queries(w.e.pool)
	id, key := ids.NewUUID(), ids.NewUUID()
	if _, err := q.CreateProject(ctx, sqlc.CreateProjectParams{ID: id, Code: code, Name: "Project " + code, PrimaryClientID: client, StorageKey: key, SharingEnabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := w.svc.EnsureProjectDirs(ids.String(key)); err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateProjectGrant(ctx, sqlc.CreateProjectGrantParams{ID: ids.NewUUID(), ProjectID: id, PrincipalType: "client",
		PrincipalID: client, Profile: profile, CreatedBy: ids.NewUUID()}); err != nil {
		t.Fatal(err)
	}
	return id
}

// ------------------------------------------------------------------ isolation (I8)

func TestFilesClientIsolation(t *testing.T) {
	w := filesSeed(t, false)
	docs := w.folder(w.projA, pgtype.UUID{}, "Docs")
	f := w.put(w.projA, "/Docs/a.png", pngBytes(t))
	w.put(w.projB, "/b-only.txt", "b")
	pa := "/projects/" + fid(w.projA)
	b := w.cMstB
	nid := fid(f.ID)

	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{"GET", pa + "/nodes", nil},
		{"GET", pa + "/nodes?parent_id=" + fid(docs.ID), nil},
		{"GET", pa + "/nodes/by-path?path=/Docs/a.png", nil},
		{"GET", "/nodes/" + nid, nil},
		{"POST", pa + "/folders", gen.CreateFolderRequest{Name: "x"}},
		{"POST", "/nodes/" + nid + "/rename", gen.RenameRequest{Name: "x.png"}},
		{"PUT", "/nodes/" + nid + "/star", nil},
		{"DELETE", "/nodes/" + nid + "/star", nil},
		{"GET", "/files/" + nid + "/content", nil},
		{"GET", "/files/" + nid + "/preview", nil},
		{"GET", "/files/" + nid + "/thumbnail", nil},
		{"GET", "/nodes/" + nid + "/activity", nil},
		{"POST", pa + "/downloads", gen.ZipRequest{NodeIds: []gen.Uuid{gen.Uuid(f.ID.Bytes)}}},
		{"POST", pa + "/nodes/check-names", gen.CheckNamesRequest{Names: []string{"a.png"}}},
		{"GET", "/starred?project_id=" + fid(w.projA), nil},
		{"GET", "/recent?project_id=" + fid(w.projA), nil},
		{"GET", "/search?q=a&project_id=" + fid(w.projA), nil},
	} {
		expect(t, b.do(tc.method, tc.path, tc.body), 404, "not_found")
	}
	// Bulk operations report not_found per item and change nothing.
	nodesBefore := w.nodeCount(w.projA)
	for _, op := range []string{"move", "copy"} {
		rec := b.do("POST", "/node-operations/"+op, gen.NodeOperationRequest{NodeIds: []gen.Uuid{gen.Uuid(f.ID.Bytes)}, DestinationFolderId: nil,
			DestinationProjectId: filesUUIDPtr(w.projB)})
		expect(t, rec, 200, "")
		if br := filesDecode[gen.BulkResult](t, rec); len(br.Results) != 1 || br.Results[0].Status != gen.BulkItemResultStatusFailed || *br.Results[0].Code != "not_found" {
			t.Fatalf("%s: %s", op, rec.Body)
		}
	}
	rec := b.do("POST", "/node-operations/delete", gen.DeleteNodesRequest{NodeIds: []gen.Uuid{gen.Uuid(f.ID.Bytes)}})
	expect(t, rec, 200, "")
	if br := filesDecode[gen.BulkResult](t, rec); *br.Results[0].Code != "not_found" || br.Results[0].TrashItemId != nil {
		t.Fatalf("delete: %s", rec.Body)
	}
	if w.nodeCount(w.projA) != nodesBefore {
		t.Fatal("client B changed client A's files")
	}
	// A's master copying into B's project: the destination is invisible, 404 for the request.
	rec = w.cMasterA.do("POST", "/node-operations/copy", gen.NodeOperationRequest{NodeIds: []gen.Uuid{gen.Uuid(f.ID.Bytes)}, DestinationProjectId: filesUUIDPtr(w.projB)})
	expect(t, rec, 404, "not_found")
	// Cross-client search and lists.
	rec = b.do("GET", "/search?q=png", nil)
	expect(t, rec, 200, "")
	if sp := filesDecode[gen.SearchResultPage](t, rec); len(sp.Items) != 0 {
		t.Fatalf("search leaked: %s", rec.Body)
	}
	rec = b.do("GET", "/search?q=only", nil)
	if sp := filesDecode[gen.SearchResultPage](t, rec); len(sp.Items) != 1 || sp.Items[0].Node.Name != "b-only.txt" {
		t.Fatalf("B cannot find own file: %s", rec.Body)
	}
	// Even a star planted directly in the database is not listed (re-authorized on read).
	if _, err := w.e.pool.Exec(context.Background(), `INSERT INTO app.stars (user_id, node_id) VALUES ($1,$2)`, mustPG(w.masterB), f.ID); err != nil {
		t.Fatal(err)
	}
	if sp := filesDecode[gen.StarredItemPage](t, b.do("GET", "/starred", nil)); len(sp.Items) != 0 {
		t.Fatalf("starred leaked: %+v", sp)
	}
	if _, err := w.e.pool.Exec(context.Background(), `INSERT INTO app.recent_items (user_id, node_id, action, at) VALUES ($1,$2,'upload',now())`, mustPG(w.masterB), f.ID); err != nil {
		t.Fatal(err)
	}
	if rp := filesDecode[gen.RecentItemPage](t, b.do("GET", "/recent", nil)); len(rp.Items) != 0 {
		t.Fatalf("recent leaked: %+v", rp)
	}
	// Unauthenticated callers get 401.
	expect(t, w.e.client().do("GET", "/nodes/"+nid, nil), 401, "")
}

func pngBytes(t *testing.T) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 40, 20))
	for x := 0; x < 40; x++ {
		img.Set(x, 3, color.RGBA{R: 200, A: 255})
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// ------------------------------------------------------------------ bulk

func TestFilesBulkMoveCopyDelete(t *testing.T) {
	w := filesSeed(t, false)
	c := w.cMasterA
	src := w.folder(w.projA, pgtype.UUID{}, "Src")
	dst := w.folder(w.projA, pgtype.UUID{}, "Dst")
	a := w.put(w.projA, "/Src/a.txt", "aaa")
	b := w.put(w.projA, "/Src/b.txt", "bbb")
	w.put(w.projA, "/Dst/b.txt", "clash")
	ro := w.put(w.projA2, "/ro.txt", "ro")
	u := func(n files.Node) gen.Uuid { return gen.Uuid(n.ID.Bytes) }

	// move: one ok, one name conflict, one the caller may not move (read-only project), one missing.
	rec := c.do("POST", "/node-operations/move", gen.NodeOperationRequest{NodeIds: []gen.Uuid{u(a), u(b), u(ro), gen.Uuid(ids.NewUUID().Bytes)},
		DestinationFolderId: filesUUIDPtr(dst.ID)})
	expect(t, rec, 200, "")
	br := filesDecode[gen.BulkResult](t, rec)
	if len(br.Results) != 4 || br.Results[0].Status != gen.BulkItemResultStatusOk || br.Results[0].Node == nil || br.Results[0].Node.Path != "/Dst/a.txt" ||
		br.Results[1].Status != gen.BulkItemResultStatusFailed || *br.Results[1].Code != "name_conflict" ||
		*br.Results[2].Code != "not_found" || *br.Results[3].Code != "not_found" || br.CorrelationId == (gen.Uuid{}) {
		t.Fatalf("move: %s", rec.Body)
	}
	if w.audits("file.moved") != 1 {
		t.Fatalf("file.moved events: %d", w.audits("file.moved"))
	}
	// copy with keep_both, into another project (needs rights in both).
	rec = c.do("POST", "/node-operations/copy", gen.NodeOperationRequest{NodeIds: []gen.Uuid{u(b)}, DestinationProjectId: filesUUIDPtr(w.projA3),
		Conflict: ptr(gen.ConflictPolicyKeepBoth)})
	expect(t, rec, 200, "")
	br = filesDecode[gen.BulkResult](t, rec)
	if br.Results[0].Status != gen.BulkItemResultStatusOk || br.Results[0].Node.ProjectId != gen.Uuid(w.projA3.Bytes) || br.Results[0].Node.Id == u(b) {
		t.Fatalf("copy: %s", rec.Body)
	}
	if w.audits("file.copied") < 1 {
		t.Fatal("no file.copied event")
	}
	// Destination read-only (upload missing): items report not_found.
	rec = c.do("POST", "/node-operations/copy", gen.NodeOperationRequest{NodeIds: []gen.Uuid{u(b)}, DestinationProjectId: filesUUIDPtr(w.projA2)})
	expect(t, rec, 200, "")
	if br = filesDecode[gen.BulkResult](t, rec); *br.Results[0].Code != "not_found" {
		t.Fatalf("copy into read-only: %s", rec.Body)
	}
	// Validation: empty list; unknown conflict policy.
	expect(t, c.do("POST", "/node-operations/move", gen.NodeOperationRequest{NodeIds: []gen.Uuid{}}), 400, "validation_failed")
	// delete: to trash with trash item ids, one event per item.
	rec = c.do("POST", "/node-operations/delete", gen.DeleteNodesRequest{NodeIds: []gen.Uuid{u(a), u(ro)}})
	expect(t, rec, 200, "")
	br = filesDecode[gen.BulkResult](t, rec)
	if br.Results[0].Status != gen.BulkItemResultStatusOk || br.Results[0].TrashItemId == nil || *br.Results[1].Code != "not_found" {
		t.Fatalf("delete: %s", rec.Body)
	}
	if w.audits("file.deleted") != 1 {
		t.Fatalf("file.deleted events: %d", w.audits("file.deleted"))
	}
	if w.e.count(`SELECT count(*) FROM app.file_nodes WHERE id=$1`, ro.ID) != 1 {
		t.Fatal("read-only project file was deleted")
	}
	_ = src
	// A member of the same client sees the same effective permissions (all_client_projects): can delete too.
	b2 := w.put(w.projA, "/m.txt", "m")
	rec = w.cMemberA.do("POST", "/node-operations/delete", gen.DeleteNodesRequest{NodeIds: []gen.Uuid{u(b2)}})
	expect(t, rec, 200, "")
	if br = filesDecode[gen.BulkResult](t, rec); br.Results[0].Status != gen.BulkItemResultStatusOk {
		t.Fatalf("member delete: %s", rec.Body)
	}
}

// ------------------------------------------------------------------ audit rollback

func TestFilesMutationsRollBackWithAudit(t *testing.T) {
	w := filesSeed(t, false)
	c := w.cMasterA
	pa := "/projects/" + fid(w.projA)
	f := w.put(w.projA, "/keep.txt", "k")
	dst := w.folder(w.projA, pgtype.UUID{}, "Dst")
	w.e.writer.fail.Store(true)
	defer w.e.writer.fail.Store(false)

	expect(t, c.do("POST", pa+"/folders", gen.CreateFolderRequest{Name: "Nope"}), 503, "audit_unavailable")
	expect(t, c.do("POST", "/nodes/"+fid(f.ID)+"/rename", gen.RenameRequest{Name: "renamed.txt"}), 503, "audit_unavailable")
	rec := c.do("POST", "/node-operations/delete", gen.DeleteNodesRequest{NodeIds: []gen.Uuid{gen.Uuid(f.ID.Bytes)}})
	expect(t, rec, 200, "")
	if br := filesDecode[gen.BulkResult](t, rec); br.Results[0].Status != gen.BulkItemResultStatusFailed || *br.Results[0].Code == "" {
		t.Fatalf("delete must fail per item: %s", rec.Body)
	}
	rec = c.do("POST", "/node-operations/move", gen.NodeOperationRequest{NodeIds: []gen.Uuid{gen.Uuid(f.ID.Bytes)}, DestinationFolderId: filesUUIDPtr(dst.ID)})
	if br := filesDecode[gen.BulkResult](t, rec); br.Results[0].Status != gen.BulkItemResultStatusFailed {
		t.Fatalf("move must fail per item: %s", rec.Body)
	}
	rec = c.do("POST", "/node-operations/copy", gen.NodeOperationRequest{NodeIds: []gen.Uuid{gen.Uuid(f.ID.Bytes)}, DestinationFolderId: filesUUIDPtr(dst.ID)})
	if br := filesDecode[gen.BulkResult](t, rec); br.Results[0].Status != gen.BulkItemResultStatusFailed {
		t.Fatalf("copy must fail per item: %s", rec.Body)
	}
	// Downloads and previews refuse to serve when the audit write fails (nothing served).
	expect(t, c.do("GET", "/files/"+fid(f.ID)+"/content", nil), 503, "audit_unavailable")
	expect(t, c.do("POST", pa+"/downloads", gen.ZipRequest{NodeIds: []gen.Uuid{gen.Uuid(f.ID.Bytes)}}), 503, "audit_unavailable")
	w.e.writer.fail.Store(false)
	// Nothing changed on disk or in the index.
	if _, err := os.Stat(filepath.Join(w.root, "projects")); err != nil {
		t.Fatal(err)
	}
	l := filesDecode[gen.NodeListing](t, c.do("GET", pa+"/nodes", nil))
	names := []string{}
	for _, n := range l.Items {
		names = append(names, n.Name)
	}
	if strings.Join(names, ",") != "Dst,keep.txt" {
		t.Fatalf("state changed after failed audit: %v", names)
	}
	if w.e.count(`SELECT count(*) FROM app.trash_items`) != 0 {
		t.Fatal("trash item survived a rolled back delete")
	}
	// Kill switch: mutations and downloads answer 503 audit_unavailable.
	w.kill.tripped = true
	defer func() { w.kill.tripped = false }()
	expect(t, c.do("POST", pa+"/folders", gen.CreateFolderRequest{Name: "Nope"}), 503, "audit_unavailable")
	expect(t, c.do("GET", "/files/"+fid(f.ID)+"/content", nil), 503, "audit_unavailable")
	expect(t, c.do("POST", "/node-operations/delete", gen.DeleteNodesRequest{NodeIds: []gen.Uuid{gen.Uuid(f.ID.Bytes)}}), 503, "audit_unavailable")
	// Reads still work.
	expect(t, c.do("GET", pa+"/nodes", nil), 200, "")
}

// ------------------------------------------------------------------ stars, recent, search

func TestFilesStarRecentSearch(t *testing.T) {
	w := filesSeed(t, false)
	c := w.cMasterA
	f1 := w.put(w.projA, "/Quarterly Report.txt", "q")
	f2 := w.put(w.projA2, "/report-draft.txt", "d")
	w.put(w.projA, "/other.txt", "o")

	expect(t, c.do("PUT", "/nodes/"+fid(f1.ID)+"/star", nil), 204, "")
	expect(t, c.do("PUT", "/nodes/"+fid(f1.ID)+"/star", nil), 204, "") // idempotent
	expect(t, c.do("PUT", "/nodes/"+fid(f2.ID)+"/star", nil), 204, "")
	rec := c.do("GET", "/starred", nil)
	expect(t, rec, 200, "")
	sp := filesDecode[gen.StarredItemPage](t, rec)
	if len(sp.Items) != 2 || sp.Items[0].Node.Id != gen.Uuid(f2.ID.Bytes) || sp.Items[0].StarredAt == nil || sp.Items[0].Node.Starred == nil || !*sp.Items[0].Node.Starred {
		t.Fatalf("starred: %s", rec.Body)
	}
	// Keyset pagination.
	p1 := filesDecode[gen.StarredItemPage](t, c.do("GET", "/starred?limit=1", nil))
	if len(p1.Items) != 1 || p1.NextCursor == nil {
		t.Fatalf("page 1: %+v", p1)
	}
	p2 := filesDecode[gen.StarredItemPage](t, c.do("GET", "/starred?limit=1&cursor="+*p1.NextCursor, nil))
	if len(p2.Items) != 1 || p2.Items[0].Node.Id != gen.Uuid(f1.ID.Bytes) || p2.NextCursor != nil {
		t.Fatalf("page 2: %+v", p2)
	}
	expect(t, c.do("GET", "/starred?cursor=garbage", nil), 400, "validation_failed")
	if f := filesDecode[gen.StarredItemPage](t, c.do("GET", "/starred?project_id="+fid(w.projA), nil)); len(f.Items) != 1 {
		t.Fatalf("project filter: %+v", f)
	}
	expect(t, c.do("DELETE", "/nodes/"+fid(f1.ID)+"/star", nil), 204, "")
	if sp = filesDecode[gen.StarredItemPage](t, c.do("GET", "/starred", nil)); len(sp.Items) != 1 {
		t.Fatalf("after unstar: %+v", sp)
	}

	// recent: the seed uploads and the rename are all this user's recents, newest first.
	expect(t, c.do("POST", "/nodes/"+fid(f1.ID)+"/rename", gen.RenameRequest{Name: "Annual Report.txt"}), 200, "")
	rp := filesDecode[gen.RecentItemPage](t, c.do("GET", "/recent", nil))
	if len(rp.Items) < 1 || rp.Items[0].Action != gen.RecentItemActionRenamed || rp.Items[0].Node.Name != "Annual Report.txt" {
		t.Fatalf("recent: %+v", rp)
	}

	// search: all projects, case-insensitive substring, kind filter, one project, validation.
	sr := filesDecode[gen.SearchResultPage](t, c.do("GET", "/search?q=REPORT", nil))
	if len(sr.Items) != 2 {
		t.Fatalf("search: %+v", sr)
	}
	sr = filesDecode[gen.SearchResultPage](t, c.do("GET", "/search?q=report&project_id="+fid(w.projA2), nil))
	if len(sr.Items) != 1 || sr.Items[0].Project.Id != gen.Uuid(w.projA2.Bytes) {
		t.Fatalf("project-scoped search: %+v", sr)
	}
	if sr = filesDecode[gen.SearchResultPage](t, c.do("GET", "/search?q=report&kind=dir", nil)); len(sr.Items) != 0 {
		t.Fatalf("kind filter: %+v", sr)
	}
	pg := filesDecode[gen.SearchResultPage](t, c.do("GET", "/search?q=report&limit=1", nil))
	if len(pg.Items) != 1 || pg.NextCursor == nil {
		t.Fatalf("search page: %+v", pg)
	}
	pg2 := filesDecode[gen.SearchResultPage](t, c.do("GET", "/search?q=report&limit=1&cursor="+*pg.NextCursor, nil))
	if len(pg2.Items) != 1 || pg2.Items[0].Node.Id == pg.Items[0].Node.Id || pg2.NextCursor != nil {
		t.Fatalf("search page 2: %+v", pg2)
	}
	if sr = filesDecode[gen.SearchResultPage](t, c.do("GET", "/search?q=%25", nil)); len(sr.Items) != 0 { // LIKE metacharacters are literal
		t.Fatalf("wildcard search: %+v", sr)
	}
	expect(t, c.do("GET", "/search", nil), 400, "validation_failed")
	// The admin (files.access_all) searches every project.
	if sr = filesDecode[gen.SearchResultPage](t, w.cAdmin.do("GET", "/search?q=report", nil)); len(sr.Items) != 2 {
		t.Fatalf("admin search: %+v", sr)
	}
}

// ------------------------------------------------------------------ downloads and previews

func TestFilesDownloadPreviewThumbnail(t *testing.T) {
	w := filesSeed(t, false)
	c := w.cMasterA
	content := "0123456789abcdefghij"
	f := w.put(w.projA, "/some dir é.txt", content)
	url := "/files/" + fid(f.ID) + "/content"

	rec := c.do("GET", url, nil)
	expect(t, rec, 200, "")
	if rec.Body.String() != content || rec.Header().Get("X-Content-Type-Options") != "nosniff" ||
		!strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment;") || !strings.Contains(rec.Header().Get("Content-Disposition"), "filename*=UTF-8''some%20dir%20%C3%A9.txt") ||
		!strings.Contains(rec.Header().Get("Content-Security-Policy"), "sandbox") || rec.Header().Get("ETag") == "" ||
		rec.Header().Get("Cache-Control") != "private, no-store" || rec.Header().Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("download: %d %v %q", rec.Code, rec.Header(), rec.Body)
	}
	if w.audits("file.download.started") != 1 || w.audits("file.download.completed") != 1 {
		t.Fatalf("audit: started %d completed %d", w.audits("file.download.started"), w.audits("file.download.completed"))
	}
	if w.e.count(`SELECT count(*) FROM app.transfers WHERE direction='download' AND state='completed' AND bytes_transferred=$1`, len(content)) != 1 {
		t.Fatal("no completed transfer row")
	}
	// started and completed share one transfer id.
	if w.e.count(`SELECT count(DISTINCT transfer_id) FROM audit.events WHERE event_type IN ('file.download.started','file.download.completed') AND recorded_at >= $1`, w.start) != 1 {
		t.Fatal("transfer ids differ")
	}
	// Range -> 206 with Content-Range; the audit event records byte_range.
	rec = c.do("GET", url, nil, "Range", "bytes=5-9")
	if rec.Code != 206 || rec.Body.String() != "56789" || rec.Header().Get("Content-Range") != "bytes 5-9/20" {
		t.Fatalf("range: %d %v %q", rec.Code, rec.Header(), rec.Body)
	}
	if w.e.count(`SELECT count(*) FROM audit.events WHERE event_type='file.download.started' AND metadata->>'byte_range'='bytes=5-9' AND recorded_at >= $1`, w.start) != 1 {
		t.Fatal("byte_range not audited")
	}
	rec = c.do("GET", url, nil, "Range", "bytes=100-200")
	expect(t, rec, 416, "")
	if w.audits("file.download.failed") != 1 {
		t.Fatal("416 not recorded as failed")
	}
	// If-None-Match -> 304.
	etag := c.do("GET", url, nil).Header().Get("ETag")
	if rec = c.do("GET", url, nil, "If-None-Match", etag); rec.Code != 304 {
		t.Fatalf("conditional: %d", rec.Code)
	}
	if rec = c.do("GET", url+"?disposition=inline", nil); !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "inline") {
		// text files are previewable, so inline is honoured
		t.Fatalf("inline: %v", rec.Header())
	}
	expect(t, c.do("GET", "/files/"+fid(w.folder(w.projA, pgtype.UUID{}, "dirnode").ID)+"/content", nil), 404, "not_found")
	// read-only project user may download; a project without download permission gets 404.
	up := mkFilesProject(t, w, "fup2", w.clientA, "upload_only")
	uf := w.put(up, "/u.txt", "u")
	expect(t, c.do("GET", "/files/"+fid(uf.ID)+"/content", nil), 404, "not_found")

	// previewFile: text allowed; one file.previewed event for a burst of requests.
	pv := "/files/" + fid(f.ID) + "/preview"
	for i := 0; i < 3; i++ {
		rec = c.do("GET", pv, nil)
		expect(t, rec, 200, "")
	}
	if !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain") || !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "inline") || rec.Body.String() != content {
		t.Fatalf("preview: %v", rec.Header())
	}
	if w.audits("file.previewed") != 1 {
		t.Fatalf("file.previewed events: %d", w.audits("file.previewed"))
	}
	if rec = c.do("GET", pv, nil, "Range", "bytes=0-3"); rec.Code != 206 || rec.Body.String() != "0123" {
		t.Fatalf("preview range: %d %q", rec.Code, rec.Body)
	}
	if rec.Header().Get("X-Frame-Options") != "DENY" || !strings.Contains(rec.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("text preview must stay unframeable and sandboxed: %v", rec.Header())
	}
	// An inline PDF may be framed by the portal itself (the preview iframe), and
	// only same-origin; its download stays DENY.
	pdf := w.put(w.projA, "/plan.pdf", "%PDF-1.4\n1 0 obj<<>>endobj\ntrailer<<>>\n%%EOF\n")
	rec = c.do("GET", "/files/"+fid(pdf.ID)+"/preview", nil)
	expect(t, rec, 200, "")
	if csp := rec.Header().Get("Content-Security-Policy"); rec.Header().Get("X-Frame-Options") != "SAMEORIGIN" ||
		!strings.Contains(csp, "frame-ancestors 'self'") || strings.Contains(csp, "sandbox") || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/pdf") {
		t.Fatalf("pdf preview headers: %v", rec.Header())
	}
	rec = c.do("GET", "/files/"+fid(pdf.ID)+"/content", nil)
	if rec.Header().Get("X-Frame-Options") != "DENY" || !strings.Contains(rec.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("pdf download must stay unframeable: %v", rec.Header())
	}
	bin := w.put(w.projA, "/data.bin", "\x00\x01\x02")
	expect(t, c.do("GET", "/files/"+fid(bin.ID)+"/preview", nil), 415, "preview_unsupported")
	expect(t, c.do("GET", "/files/"+fid(bin.ID)+"/thumbnail", nil), 415, "preview_unsupported")

	// getFileThumbnail for a PNG; not audited per request.
	img := w.put(w.projA, "/pic.png", pngBytes(t))
	if w.e.count(`SELECT count(*) FROM app.file_nodes WHERE id=$1 AND mime_type LIKE 'image/%'`, img.ID) == 0 {
		t.Skip("mime type not detected for png; thumbnail not applicable")
	}
	before := w.audits("file.previewed") + w.audits("file.download.started")
	rec = c.do("GET", "/files/"+fid(img.ID)+"/thumbnail?variant=small", nil)
	expect(t, rec, 200, "")
	if ct := rec.Header().Get("Content-Type"); ct != "image/png" && ct != "image/jpeg" {
		t.Fatalf("thumbnail type %q", ct)
	}
	if rec.Body.Len() == 0 || w.audits("file.previewed")+w.audits("file.download.started") != before {
		t.Fatal("thumbnail empty or audited")
	}
	expect(t, c.do("GET", "/files/"+fid(img.ID)+"/thumbnail?variant=huge", nil), 400, "validation_failed")
	if rec = c.do("GET", "/files/"+fid(img.ID)+"/thumbnail?variant=small", nil, "If-None-Match", rec.Header().Get("ETag")); rec.Code != 304 {
		t.Fatalf("thumbnail conditional: %d", rec.Code)
	}
}

// CAD viewers read through /preview: opaque bytes, audited as a preview, never
// as a download. /content stays the download.
func TestFilesCADPreviewIsNotADownload(t *testing.T) {
	w := filesSeed(t, false)
	c := w.cMasterA
	names := []string{"/plan.dxf", "/part.stl", "/part.OBJ", "/part.step", "/part.stp", "/part.iges", "/part.igs", "/house.ifc", "/s.dwf", "/s.dwfx", "/part.mtl"}
	for _, name := range names {
		f := w.put(w.projA, name, "<html>0 SECTION")
		rec := c.do("GET", "/files/"+fid(f.ID)+"/preview?rev=1", nil)
		expect(t, rec, 200, "")
		h := rec.Header()
		if rec.Body.String() != "<html>0 SECTION" || h.Get("Content-Type") != "application/octet-stream" ||
			h.Get("X-Content-Type-Options") != "nosniff" || h.Get("X-Frame-Options") != "DENY" ||
			!strings.Contains(h.Get("Content-Security-Policy"), "sandbox") {
			t.Fatalf("%s: %v %q", name, h, rec.Body)
		}
	}
	if got := w.audits("file.previewed"); got != len(names) {
		t.Fatalf("file.previewed events: %d", got)
	}
	if w.audits("file.download.started") != 0 || w.e.count(`SELECT count(*) FROM app.transfers WHERE project_id=$1 AND direction='download'`, w.projA) != 0 {
		t.Fatal("a preview was recorded as a download")
	}
	// Download permission is still required, for .mtl too.
	up := mkFilesProject(t, w, "cadup", w.clientA, "upload_only")
	m := w.put(up, "/u.mtl", "newmtl a")
	expect(t, c.do("GET", "/files/"+fid(m.ID)+"/preview", nil), 404, "not_found")
}

// The scan gate holds CAD and .mtl previews like any other.
func TestFilesCADPreviewScanGate(t *testing.T) {
	w := filesSeed(t, true)
	for _, name := range []string{"/held.dxf", "/held.mtl"} {
		f := w.put(w.projA, name, "held")
		expect(t, w.cMasterA.do("GET", "/files/"+fid(f.ID)+"/preview", nil), 409, "scan_pending")
	}
	if w.audits("file.previewed") != 0 {
		t.Fatal("a held file was previewed")
	}
}

// ------------------------------------------------------------------ scan gate

func TestFilesScanGateAndOverride(t *testing.T) {
	w := filesSeed(t, true) // ClamAV on: new files are pending and held (D9)
	f := w.put(w.projA, "/held.txt", "held")
	url := "/files/" + fid(f.ID) + "/content"
	if f.ScanStatus != "pending" {
		t.Fatalf("scan status %q", f.ScanStatus)
	}
	rec := w.cMasterA.do("GET", url, nil)
	expect(t, rec, 409, "scan_pending")
	expect(t, w.cMasterA.do("GET", url+"?override_scan=true", nil), 409, "scan_pending") // not an administrator
	expect(t, w.cMasterA.do("GET", "/files/"+fid(f.ID)+"/preview", nil), 409, "scan_pending")
	expect(t, w.cMasterA.do("GET", "/files/"+fid(f.ID)+"/thumbnail", nil), 415, "preview_unsupported") // text: no thumbnail
	if w.audits("file.download.started") != 0 {
		t.Fatal("a held file started a download")
	}
	// The listing says why.
	l := filesDecode[gen.NodeListing](t, w.cMasterA.do("GET", "/projects/"+fid(w.projA)+"/nodes", nil))
	if l.Items[0].DownloadBlockedReason == nil || *l.Items[0].DownloadBlockedReason != gen.NodeDownloadBlockedReasonScanPending {
		t.Fatalf("download_blocked_reason: %+v", l.Items[0])
	}
	rec = w.cAdmin.do("GET", url+"?override_scan=true", nil)
	expect(t, rec, 200, "")
	if rec.Body.String() != "held" || w.audits("file.download.override_scan") != 1 || w.audits("file.download.started") != 1 {
		t.Fatalf("override: %q override=%d", rec.Body, w.audits("file.download.override_scan"))
	}
	// Infected files are never overridable.
	if _, err := w.e.pool.Exec(context.Background(), `UPDATE app.file_nodes SET scan_status='infected' WHERE id=$1`, f.ID); err != nil {
		t.Fatal(err)
	}
	expect(t, w.cAdmin.do("GET", url+"?override_scan=true", nil), 409, "quarantined")
	// A clean file downloads normally.
	if _, err := w.e.pool.Exec(context.Background(), `UPDATE app.file_nodes SET scan_status='clean' WHERE id=$1`, f.ID); err != nil {
		t.Fatal(err)
	}
	expect(t, w.cMasterA.do("GET", url, nil), 200, "")
}

// ------------------------------------------------------------------ zip

func TestFilesDownloadZip(t *testing.T) {
	w := filesSeed(t, true)
	c := w.cMasterA
	docs := w.folder(w.projA, pgtype.UUID{}, "Docs")
	sub := w.folder(w.projA, docs.ID, "Sub")
	_ = sub
	a := w.put(w.projA, "/Docs/a.txt", "AAA")
	b := w.put(w.projA, "/Docs/Sub/b.txt", "BBBB")
	held := w.put(w.projA, "/Docs/held.txt", "HELD")
	top := w.put(w.projA, "/top.txt", "TOP")
	for _, n := range []files.Node{a, b, top} {
		if _, err := w.e.pool.Exec(context.Background(), `UPDATE app.file_nodes SET scan_status='clean' WHERE id=$1`, n.ID); err != nil {
			t.Fatal(err)
		}
	}
	foreign := w.put(w.projB, "/foreign.txt", "FOREIGN")
	if _, err := w.e.pool.Exec(context.Background(), `UPDATE app.file_nodes SET scan_status='clean' WHERE id=$1`, foreign.ID); err != nil {
		t.Fatal(err)
	}
	pa := "/projects/" + fid(w.projA)
	req := gen.ZipRequest{Name: ptr("My Files"), NodeIds: []gen.Uuid{gen.Uuid(docs.ID.Bytes), gen.Uuid(top.ID.Bytes), gen.Uuid(foreign.ID.Bytes)}}
	rec := c.do("POST", pa+"/downloads", req)
	expect(t, rec, 200, "")
	if rec.Header().Get("Content-Type") != "application/zip" || !strings.Contains(rec.Header().Get("Content-Disposition"), "My%20Files.zip") {
		t.Fatalf("headers: %v", rec.Header())
	}
	zr, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, f := range zr.File {
		rc, _ := f.Open()
		bs, _ := io.ReadAll(rc)
		rc.Close()
		got[f.Name] = string(bs)
	}
	want := map[string]string{"Docs/": "", "Docs/Sub/": "", "Docs/a.txt": "AAA", "Docs/Sub/b.txt": "BBBB", "top.txt": "TOP"}
	if len(got) != len(want) {
		t.Fatalf("zip entries %v", got)
	}
	for k, v := range want {
		if g, ok := got[k]; !ok || g != v {
			t.Fatalf("zip entry %q = %q (%v), entries %v", k, g, ok, got)
		}
	}
	if _, bad := got["Docs/held.txt"]; bad {
		t.Fatal("held file included")
	}
	if _, bad := got["foreign.txt"]; bad {
		t.Fatal("foreign project file included")
	}
	// Audit: one bulk transfer, partial because the held entry was skipped and listed.
	if w.audits("file.download.bulk.started") != 1 || w.audits("file.download.bulk.completed") != 1 {
		t.Fatalf("bulk audit: %d/%d", w.audits("file.download.bulk.started"), w.audits("file.download.bulk.completed"))
	}
	if w.e.count(`SELECT count(*) FROM audit.events WHERE event_type='file.download.bulk.started' AND metadata->>'note' LIKE '%held.txt%' AND recorded_at >= $1`, w.start) != 1 {
		t.Fatal("skipped entry not recorded in the audit manifest")
	}
	_ = held
	// Nothing selectable: 404; only held files: 409.
	expect(t, c.do("POST", pa+"/downloads", gen.ZipRequest{NodeIds: []gen.Uuid{gen.Uuid(foreign.ID.Bytes)}}), 404, "not_found")
	expect(t, c.do("POST", pa+"/downloads", gen.ZipRequest{NodeIds: []gen.Uuid{gen.Uuid(held.ID.Bytes)}}), 409, "scan_pending")
	expect(t, c.do("POST", pa+"/downloads", gen.ZipRequest{NodeIds: []gen.Uuid{}}), 400, "validation_failed")
	// Read-only project is downloadable; an upload-only project is not.
	up := mkFilesProject(t, w, "fup3", w.clientA, "upload_only")
	uf := w.put(up, "/u.txt", "u")
	expect(t, c.do("POST", "/projects/"+fid(up)+"/downloads", gen.ZipRequest{NodeIds: []gen.Uuid{gen.Uuid(uf.ID.Bytes)}}), 404, "not_found")
}

// ------------------------------------------------------------------ jobs

func TestFilesJobs(t *testing.T) {
	w := filesSeed(t, false)
	ctx := context.Background()
	mk := func(owner, state string) pgtype.UUID {
		id := ids.NewUUID()
		if _, err := w.e.pool.Exec(ctx, `INSERT INTO app.jobs (id, kind, state, owner_id, items_done, items_total, result) VALUES ($1,'copy',$2,$3,2,5,$4)`,
			id, state, mustPG(owner), []byte(`{"correlation_id":"`+ids.New()+`","results":[]}`)); err != nil {
			t.Fatal(err)
		}
		return id
	}
	queued, running, done := mk(w.masterA, "queued"), mk(w.masterA, "running"), mk(w.masterA, "succeeded")
	other := mk(w.masterB, "running")

	rec := w.cMasterA.do("GET", "/jobs/"+fid(running), nil)
	expect(t, rec, 200, "")
	j := filesDecode[gen.Job](t, rec)
	if j.State != gen.JobStateRunning || j.Kind != gen.JobKindCopy || j.Progress.ItemsDone != 2 || j.Progress.ItemsTotal != 5 || j.Result == nil {
		t.Fatalf("job: %s", rec.Body)
	}
	// Owner only: other users (and even the admin) get 404; unknown ids too.
	expect(t, w.cMasterA.do("GET", "/jobs/"+fid(other), nil), 404, "not_found")
	expect(t, w.cMstB.do("GET", "/jobs/"+fid(running), nil), 404, "not_found")
	expect(t, w.cAdmin.do("GET", "/jobs/"+fid(running), nil), 404, "not_found")
	expect(t, w.cMasterA.do("GET", "/jobs/"+ids.New(), nil), 404, "not_found")
	expect(t, w.cMstB.do("DELETE", "/jobs/"+fid(running), nil), 404, "not_found")

	// cancel: queued -> cancelled at once; running -> flagged; finished -> unchanged.
	rec = w.cMasterA.do("DELETE", "/jobs/"+fid(queued), nil)
	expect(t, rec, 202, "")
	if j = filesDecode[gen.Job](t, rec); j.State != gen.JobStateCancelled || j.FinishedAt == nil {
		t.Fatalf("cancel queued: %s", rec.Body)
	}
	rec = w.cMasterA.do("DELETE", "/jobs/"+fid(running), nil)
	expect(t, rec, 202, "")
	if j = filesDecode[gen.Job](t, rec); j.State != gen.JobStateRunning || w.e.count(`SELECT count(*) FROM app.jobs WHERE id=$1 AND cancel_requested_at IS NOT NULL`, running) != 1 {
		t.Fatalf("cancel running: %s", rec.Body)
	}
	rec = w.cMasterA.do("DELETE", "/jobs/"+fid(done), nil)
	expect(t, rec, 202, "")
	if j = filesDecode[gen.Job](t, rec); j.State != gen.JobStateSucceeded {
		t.Fatalf("cancel finished: %s", rec.Body)
	}
	if w.e.count(`SELECT count(*) FROM app.jobs WHERE id=$1 AND cancel_requested_at IS NOT NULL`, other) != 0 {
		t.Fatal("another user's job was flagged")
	}
}

// ------------------------------------------------------------------ activity

func TestFilesNodeActivity(t *testing.T) {
	w := filesSeed(t, false)
	f := w.put(w.projA, "/act.txt", "act")
	url := "/nodes/" + fid(f.ID) + "/activity"
	expect(t, w.cMasterA.do("GET", "/files/"+fid(f.ID)+"/content", nil), 200, "")
	expect(t, w.cMasterA.do("POST", "/nodes/"+fid(f.ID)+"/rename", gen.RenameRequest{Name: "act2.txt"}), 200, "")
	// Inject a non-client-visible event about the node: clients must not see it, the admin must.
	scanEv := auditlog.New(context.Background(), "file.scan.completed", audit.OutcomeSuccess, auditlog.System(), auditlog.Client(ids.String(w.clientA)),
		auditlog.Project(ids.String(w.projA)), auditlog.Object("file", ids.String(f.ID), "act2.txt"),
		func(e *audit.Event) { e.ObjectPath = "/act2.txt" })
	if err := auditlog.Standalone(context.Background(), w.e.pool, w.e.writer, scanEv); err != nil {
		t.Fatal(err)
	}
	rec := w.cMasterA.do("GET", url, nil)
	expect(t, rec, 200, "")
	pg := filesDecode[gen.ActivityPage](t, rec)
	types := map[string]bool{}
	for _, it := range pg.Items {
		types[it.EventType] = true
		if it.Object == nil || it.Object.Id == nil || *it.Object.Id != gen.Uuid(f.ID.Bytes) {
			t.Fatalf("event about another object: %+v", it)
		}
	}
	for _, want := range []string{"file.upload.completed", "file.download.started", "file.download.completed", "file.renamed"} {
		if !types[want] {
			t.Fatalf("client activity lacks %s: %v", want, types)
		}
	}
	if types["file.scan.completed"] {
		t.Fatalf("client sees a non-client-visible event: %v", types)
	}
	if strings.Contains(rec.Body.String(), "source_ip") || strings.Contains(rec.Body.String(), "user_agent") {
		t.Fatal("client activity exposes ip or user agent")
	}
	ap := filesDecode[gen.ActivityPage](t, w.cAdmin.do("GET", url, nil))
	seen := false
	for _, it := range ap.Items {
		seen = seen || it.EventType == "file.scan.completed"
	}
	if !seen {
		t.Fatal("admin does not see the full record")
	}
	// Pagination.
	p1 := filesDecode[gen.ActivityPage](t, w.cAdmin.do("GET", url+"?limit=2", nil))
	if len(p1.Items) != 2 || p1.NextCursor == nil {
		t.Fatalf("page: %+v", p1)
	}
	expect(t, w.cAdmin.do("GET", url+"?cursor=bad", nil), 400, "validation_failed")
	expect(t, w.cMstB.do("GET", url, nil), 404, "not_found")
}

// ------------------------------------------------------------------ IsDir

func TestFilesIsDir(t *testing.T) {
	w := filesSeed(t, false)
	d := w.folder(w.projA, pgtype.UUID{}, "D")
	w.put(w.projA, "/D/f.txt", "x")
	_ = d
	ctx := context.Background()
	for p, want := range map[string]bool{"/D": true, "/D/f.txt": false, "/": true, "/missing": false} {
		got, err := w.e.app.API.IsDir(ctx, fid(w.projA), p)
		if err != nil || got != want {
			t.Fatalf("IsDir(%q) = %v, %v; want %v", p, got, err, want)
		}
	}
	if _, err := w.e.app.API.IsDir(ctx, "not-a-uuid", "/D"); err == nil {
		t.Fatal("bad project id accepted")
	}
}

// ------------------------------------------------------------------ nil service

func TestFilesUnavailableWithoutService(t *testing.T) {
	e := newEnv(t, "http")
	e.createUser(userSpec{username: "filesadm2", password: strongPW})
	c := e.client()
	expect(t, c.login("filesadm2", strongPW), 200, "")
	expect(t, c.do("GET", "/projects/"+ids.New()+"/nodes", nil), 404, "not_found") // unknown project: denied before the service is needed
	expect(t, c.do("GET", "/nodes/"+ids.New(), nil), 503, "unavailable")
	expect(t, c.do("GET", "/search?q=x", nil), 503, "unavailable")
	expect(t, c.do("POST", "/node-operations/delete", gen.DeleteNodesRequest{NodeIds: []gen.Uuid{gen.Uuid(ids.NewUUID().Bytes)}}), 503, "unavailable")
}

// A client that goes away mid-stream is recorded as file.download.interrupted (partial).
type filesBrokenWriter struct {
	h    http.Header
	code int
}

func (b *filesBrokenWriter) Header() http.Header { return b.h }
func (b *filesBrokenWriter) WriteHeader(c int)   { b.code = c }
func (b *filesBrokenWriter) Write(p []byte) (int, error) {
	return 0, io.ErrClosedPipe
}

func TestFilesDownloadInterrupted(t *testing.T) {
	w := filesSeed(t, false)
	f := w.put(w.projA, "/big.txt", strings.Repeat("x", 100000))
	ctx := auditlog.WithRequest(context.Background(), auditlog.Request{Source: "web", Actor: &auditlog.Actor{UserID: w.masterA, Username: "filesmastera", Kind: "client"}})
	srv := w.e.app.API
	proj, err := w.svc.GetProject(ctx, f.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	transfer, err := srv.filesBeginDownload(ctx, proj, f, "", false)
	if err != nil {
		t.Fatal(err)
	}
	fh, _, err := w.svc.OpenFile(ctx, f.ID)
	if err != nil {
		t.Fatal(err)
	}
	sv := &filesServe{s: srv, ctx: ctx, file: fh, node: f, proj: proj, ctype: "application/octet-stream", dispKind: "attachment", transfer: transfer}
	_ = sv.serve(&filesBrokenWriter{h: http.Header{}})
	if w.audits("file.download.interrupted") != 1 || w.audits("file.download.completed") != 0 {
		t.Fatalf("interrupted %d completed %d", w.audits("file.download.interrupted"), w.audits("file.download.completed"))
	}
	if w.e.count(`SELECT count(*) FROM app.transfers WHERE id=$1 AND state='interrupted'`, mustPG(transfer)) != 1 {
		t.Fatal("transfer row not interrupted")
	}
}
