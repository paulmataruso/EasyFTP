// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
)

func (u *uploadsEnv) trashDelete(n files.Node) pgtype.UUID {
	u.t.Helper()
	r := u.svc.Delete(context.Background(), u.adminActor(), []pgtype.UUID{n.ID})
	if len(r.Results) != 1 || r.Results[0].Status != "ok" {
		u.t.Fatalf("delete %s: %+v", n.Path, r.Results)
	}
	return r.Results[0].TrashItemID
}

type uploadsTrashPage struct {
	Items []struct {
		ID           string `json:"id"`
		Name         string `json:"name"`
		OriginalPath string `json:"original_path"`
		CanRestore   bool   `json:"can_restore"`
		ChildCount   int    `json:"child_item_count"`
		DeletedBy    *struct {
			DisplayName string `json:"display_name"`
		} `json:"deleted_by"`
		Project struct {
			ID string `json:"id"`
		} `json:"project"`
	} `json:"items"`
	NextCursor *string `json:"next_cursor"`
}

func (u *uploadsEnv) listTrash(c *client, query string) uploadsTrashPage {
	u.t.Helper()
	rec := c.do("GET", "/trash"+query, nil)
	expect(u.t, rec, 200, "")
	var pg uploadsTrashPage
	uploadsJSON(u.t, rec, &pg)
	return pg
}

func TestTrashRoundTripAndIsolation(t *testing.T) {
	u := uploadsSetup(t)
	a := u.uploadsSeed(u.pFull, "/a.txt", "alpha", files.ConflictFail)
	b := u.uploadsSeed(u.pFull, "/b.txt", "bravo", files.ConflictFail)
	c := u.uploadsSeed(u.pFull, "/c.txt", "charlie", files.ConflictFail)
	other := u.uploadsSeed(u.pB, "/other.txt", "zulu", files.ConflictFail)
	ta, tb, tc := u.trashDelete(a), u.trashDelete(b), u.trashDelete(c)
	u.trashDelete(other)

	// The master of A sees A's items only; B's master sees B's.
	pg := u.listTrash(u.masterA, "")
	if len(pg.Items) != 3 {
		t.Fatalf("masterA sees %d items", len(pg.Items))
	}
	for _, it := range pg.Items {
		if it.Project.ID != u.pFull.IDString() || !it.CanRestore {
			t.Fatalf("unexpected item %+v", it)
		}
	}
	if got := u.listTrash(u.masterB, ""); len(got.Items) != 1 || got.Items[0].Name != "other.txt" {
		t.Fatalf("masterB sees %+v", got.Items)
	}
	if got := u.listTrash(u.admin, ""); len(got.Items) != 4 {
		t.Fatalf("admin sees %d", len(got.Items))
	}
	// Keyset pagination.
	p1 := u.listTrash(u.masterA, "?limit=2")
	if len(p1.Items) != 2 || p1.NextCursor == nil {
		t.Fatalf("page 1: %+v", p1)
	}
	p2 := u.listTrash(u.masterA, "?limit=2&cursor="+*p1.NextCursor)
	if len(p2.Items) != 1 || p2.NextCursor != nil || p2.Items[0].ID == p1.Items[0].ID || p2.Items[0].ID == p1.Items[1].ID {
		t.Fatalf("page 2: %+v", p2)
	}
	expect(t, u.masterA.do("GET", "/trash?cursor=garbage", nil), 400, "invalid_cursor")
	// Filtering by a project of another client is a 404.
	expect(t, u.masterB.do("GET", "/trash?project_id="+u.pFull.IDString(), nil), 404, "not_found")

	// A user without delete permission (contributor profile) sees nothing in that project.
	n1 := u.uploadsSeed(u.pContrib, "/x.txt", "x", files.ConflictFail)
	u.trashDelete(n1)
	if got := u.listTrash(u.masterA, "?project_id="+u.pContrib.IDString()); len(got.Items) != 0 {
		t.Fatalf("contributor can see trash: %+v", got.Items)
	}
	// ... and cannot restore: not_found per item, nothing restored.
	var tx pgtype.UUID
	if err := u.pool.QueryRow(context.Background(), `SELECT id FROM app.trash_items WHERE project_id=$1`, u.pContrib.ID).Scan(&tx); err != nil {
		t.Fatal(err)
	}
	rec := u.masterA.do("POST", "/trash/restore", gen.TrashRestoreRequest{ItemIds: []gen.Uuid{tx.Bytes}})
	expect(t, rec, 200, "")
	var br gen.BulkResult
	uploadsJSON(t, rec, &br)
	if len(br.Results) != 1 || br.Results[0].Status != gen.BulkItemResultStatusFailed || *br.Results[0].Code != "not_found" {
		t.Fatalf("contributor restore: %+v", br.Results)
	}
	// B cannot restore A's items either.
	rec = u.masterB.do("POST", "/trash/restore", gen.TrashRestoreRequest{ItemIds: []gen.Uuid{ta.Bytes}})
	uploadsJSON(t, rec, &br)
	if br.Results[0].Status != gen.BulkItemResultStatusFailed || *br.Results[0].Code != "not_found" {
		t.Fatalf("cross-client restore: %+v", br.Results)
	}
	if _, err := u.node(u.pFull, "/a.txt"); err == nil {
		t.Fatal("a.txt came back for the wrong client")
	}

	// Restore a and c; keep b in trash. A name conflict is reported per item.
	u.uploadsSeed(u.pFull, "/c.txt", "squatter", files.ConflictFail)
	rec = u.masterA.do("POST", "/trash/restore", gen.TrashRestoreRequest{ItemIds: []gen.Uuid{ta.Bytes, tc.Bytes}})
	expect(t, rec, 200, "")
	br = gen.BulkResult{}
	uploadsJSON(t, rec, &br)
	if len(br.Results) != 2 || br.CorrelationId == (gen.Uuid{}) {
		t.Fatalf("results: %+v", br)
	}
	if br.Results[0].Status != gen.BulkItemResultStatusOk || br.Results[0].Node == nil || br.Results[0].Node.Path != "/a.txt" {
		t.Fatalf("a: %+v", br.Results[0])
	}
	if br.Results[1].Status != gen.BulkItemResultStatusFailed || *br.Results[1].Code != "name_conflict" {
		t.Fatalf("c: %+v", br.Results[1])
	}
	if u.live(u.pFull, "/a.txt") != "alpha" || u.live(u.pFull, "/c.txt") != "squatter" {
		t.Fatal("restore touched the wrong content")
	}
	if u.events(u.pFull, "file.restored") != 1 {
		t.Fatalf("file.restored events: %d", u.events(u.pFull, "file.restored"))
	}
	// keep_both restores next to the squatter.
	rec = u.masterA.do("POST", "/trash/restore", gen.TrashRestoreRequest{ItemIds: []gen.Uuid{tc.Bytes}, Conflict: ptr(gen.TrashRestoreRequestConflictKeepBoth)})
	expect(t, rec, 200, "")
	br = gen.BulkResult{}
	uploadsJSON(t, rec, &br)
	if br.Results[0].Status != gen.BulkItemResultStatusOk || !strings.HasPrefix(br.Results[0].Node.Name, "c (restored)") {
		t.Fatalf("keep_both: %+v", br.Results[0])
	}
	// Validation.
	expect(t, u.masterA.do("POST", "/trash/restore", gen.TrashRestoreRequest{ItemIds: []gen.Uuid{}}), 400, "validation_failed")

	// Purge: files.access_all only.
	expect(t, u.masterA.do("DELETE", "/trash/items/"+ids.String(tb), nil), 404, "not_found")
	if rec := u.admin.do("DELETE", "/trash/items/"+ids.String(tb), nil); rec.Code != 204 {
		t.Fatalf("purge: %d %s", rec.Code, rec.Body)
	}
	if u.events(u.pFull, "file.purged") != 1 {
		t.Fatal("file.purged not audited")
	}
	expect(t, u.admin.do("DELETE", "/trash/items/"+ids.String(tb), nil), 404, "not_found")
	// A failing audit write rolls the purge back.
	n2 := u.uploadsSeed(u.pFull, "/d.txt", "delta", files.ConflictFail)
	td := u.trashDelete(n2)
	u.failSvc.Store(true)
	expect(t, u.admin.do("DELETE", "/trash/items/"+ids.String(td), nil), 503, "audit_unavailable")
	u.failSvc.Store(false)
	if u.count(`SELECT count(*) FROM app.trash_items WHERE id=$1 AND purged_at IS NULL`, td) != 1 {
		t.Fatal("trash item purged despite the audit failure")
	}
	// No session: 401.
	expect(t, u.env.client().do("GET", "/trash", nil), 401, "unauthenticated")
}

func TestTrashRestoreAfterFolderDeleteAndMissingParent(t *testing.T) {
	u := uploadsSetup(t)
	ctx := context.Background()
	dir := u.svcFolder(u.pFull, "proj")
	f := u.uploadsSeed(u.pFull, "/proj/deep.txt", "deep", files.ConflictFail)
	_ = f
	td := u.trashDelete(dir)
	pg := u.listTrash(u.masterA, "")
	if len(pg.Items) != 1 || pg.Items[0].Name != "proj" {
		t.Fatalf("folder not listed: %+v", pg.Items)
	}
	// Restore the folder: its content returns with it.
	rec := u.masterA.do("POST", "/trash/restore", gen.TrashRestoreRequest{ItemIds: []gen.Uuid{td.Bytes}})
	expect(t, rec, 200, "")
	if _, err := u.svc.GetByPath(ctx, u.pFull.ID, "/proj/deep.txt"); err != nil {
		t.Fatalf("content did not return: %v", err)
	}
	// A file whose parent folder is gone: restore_parent_missing unless a destination is given.
	f2 := u.uploadsSeed(u.pFull, "/proj/second.txt", "s", files.ConflictFail)
	t2 := u.trashDelete(f2)
	u.trashDelete(u.nodeMust(u.pFull, "/proj"))
	rec = u.masterA.do("POST", "/trash/restore", gen.TrashRestoreRequest{ItemIds: []gen.Uuid{t2.Bytes}})
	var br gen.BulkResult
	uploadsJSON(t, rec, &br)
	if br.Results[0].Status != gen.BulkItemResultStatusFailed || *br.Results[0].Code != "restore_parent_missing" {
		t.Fatalf("missing parent: %+v", br.Results[0])
	}
	dest := u.svcFolder(u.pFull, "dest")
	did := gen.Uuid(dest.ID.Bytes)
	rec = u.masterA.do("POST", "/trash/restore", gen.TrashRestoreRequest{ItemIds: []gen.Uuid{t2.Bytes}, DestinationFolderId: &did})
	br = gen.BulkResult{}
	uploadsJSON(t, rec, &br)
	if br.Results[0].Status != gen.BulkItemResultStatusOk || br.Results[0].Node.Path != "/dest/second.txt" {
		t.Fatalf("destination restore: %+v", br.Results[0])
	}
	// A destination in another client's project is a 404.
	otherDir := u.svcFolder(u.pB, "theirs")
	oid := gen.Uuid(otherDir.ID.Bytes)
	expect(t, u.masterA.do("POST", "/trash/restore", gen.TrashRestoreRequest{ItemIds: []gen.Uuid{t2.Bytes}, DestinationFolderId: &oid}), 404, "not_found")
}

func (u *uploadsEnv) svcFolder(p files.Project, name string) files.Node {
	u.t.Helper()
	n, err := u.svc.CreateFolder(context.Background(), u.adminActor(), p.ID, pgtype.UUID{}, name)
	if err != nil {
		u.t.Fatal(err)
	}
	return n
}

func (u *uploadsEnv) nodeMust(p files.Project, path string) files.Node {
	u.t.Helper()
	n, err := u.node(p, path)
	if err != nil {
		u.t.Fatal(err)
	}
	return n
}

// ---------------------------------------------------------------- versions

func TestVersionsRoundTrip(t *testing.T) {
	u := uploadsSetup(t)
	n := u.uploadsSeed(u.pFull, "/v.txt", "version one", files.ConflictFail)
	u.uploadsSeed(u.pFull, "/v.txt", "version two!", files.ConflictReplace)
	u.uploadsSeed(u.pFull, "/v.txt", "version three!!", files.ConflictReplace)
	nid := ids.String(n.ID)

	rec := u.masterA.do("GET", "/files/"+nid+"/versions", nil)
	expect(t, rec, 200, "")
	var vl gen.FileVersionList
	uploadsJSON(t, rec, &vl)
	if len(vl.Items) != 3 || !vl.Items[0].IsCurrent || vl.Items[1].IsCurrent || vl.Items[0].Id != gen.Uuid(n.ID.Bytes) {
		t.Fatalf("versions: %+v", vl.Items)
	}
	if vl.Items[0].VersionNumber <= vl.Items[1].VersionNumber || vl.Items[1].VersionNumber <= vl.Items[2].VersionNumber {
		t.Fatalf("version numbers not descending: %+v", vl.Items)
	}
	if vl.Items[0].SizeBytes != int64(len("version three!!")) || vl.Items[2].SizeBytes != int64(len("version one")) || vl.Items[0].Sha256 == nil {
		t.Fatalf("sizes: %+v", vl.Items)
	}
	oldest, middle := ids.String(pgtype.UUID{Bytes: vl.Items[2].Id, Valid: true}), ids.String(pgtype.UUID{Bytes: vl.Items[1].Id, Valid: true})

	// Download an earlier version: audited, with Range support.
	rec = u.masterA.do("GET", "/files/"+nid+"/versions/"+oldest+"/content", nil)
	if rec.Code != 200 || rec.Body.String() != "version one" {
		t.Fatalf("download: %d %q", rec.Code, rec.Body)
	}
	if h := rec.Header(); h.Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(h.Get("Content-Disposition"), "filename*=UTF-8''v.txt") {
		t.Fatalf("download headers: %v", h)
	}
	rec = u.masterA.do("GET", "/files/"+nid+"/versions/"+oldest+"/content", nil, "Range", "bytes=8-10")
	if rec.Code != 206 || rec.Body.String() != "one" {
		t.Fatalf("range: %d %q", rec.Code, rec.Body)
	}
	if u.events(u.pFull, "file.download.started") != 2 || u.events(u.pFull, "file.download.completed") != 2 {
		t.Fatalf("download audit: started=%d completed=%d", u.events(u.pFull, "file.download.started"), u.events(u.pFull, "file.download.completed"))
	}
	if u.count(`SELECT count(*) FROM app.transfers WHERE direction='download' AND state='completed'`) != 2 {
		t.Fatal("download transfers not completed")
	}
	// The current content downloads under the node id.
	rec = u.masterA.do("GET", "/files/"+nid+"/versions/"+nid+"/content", nil)
	if rec.Code != 200 || rec.Body.String() != "version three!!" {
		t.Fatalf("current download: %d %q", rec.Code, rec.Body)
	}

	// Restore the oldest: it becomes current, the previous current is kept as a version.
	rec = u.masterA.do("POST", "/files/"+nid+"/versions/"+oldest+"/restore", nil)
	expect(t, rec, 200, "")
	var node gen.Node
	uploadsJSON(t, rec, &node)
	if node.Id != gen.Uuid(n.ID.Bytes) || u.live(u.pFull, "/v.txt") != "version one" {
		t.Fatalf("restore: %+v", node)
	}
	if u.events(u.pFull, "file.version.restored") != 1 {
		t.Fatal("file.version.restored not audited")
	}
	rec = u.masterA.do("GET", "/files/"+nid+"/versions", nil)
	vl = gen.FileVersionList{}
	uploadsJSON(t, rec, &vl)
	if len(vl.Items) != 4 {
		t.Fatalf("after restore: %d versions, want 4 (nothing lost)", len(vl.Items))
	}
	expect(t, u.masterA.do("POST", "/files/"+nid+"/versions/"+nid+"/restore", nil), 409, "version_current")

	// Purge needs files.access_all; the current version cannot be purged.
	expect(t, u.masterA.do("DELETE", "/files/"+nid+"/versions/"+middle, nil), 404, "not_found")
	expect(t, u.admin.do("DELETE", "/files/"+nid+"/versions/"+nid, nil), 409, "version_current")
	if rec := u.admin.do("DELETE", "/files/"+nid+"/versions/"+middle, nil); rec.Code != 204 {
		t.Fatalf("purge: %d %s", rec.Code, rec.Body)
	}
	if u.events(u.pFull, "file.version.purged") != 1 {
		t.Fatal("file.version.purged not audited")
	}
	expect(t, u.admin.do("DELETE", "/files/"+nid+"/versions/"+middle, nil), 404, "not_found")
	expect(t, u.masterA.do("GET", "/files/"+nid+"/versions/"+middle+"/content", nil), 404, "not_found")
	// A version of another node is not reachable through this node.
	n2 := u.uploadsSeed(u.pFull, "/w.txt", "w1", files.ConflictFail)
	u.uploadsSeed(u.pFull, "/w.txt", "w2", files.ConflictReplace)
	vs, _ := u.svc.ListVersions(context.Background(), n2.ID)
	expect(t, u.masterA.do("GET", "/files/"+nid+"/versions/"+ids.String(vs[0].ID)+"/content", nil), 404, "not_found")
	expect(t, u.masterA.do("POST", "/files/"+nid+"/versions/"+ids.String(vs[0].ID)+"/restore", nil), 404, "not_found")
}

func TestVersionsIsolationAndPermissions(t *testing.T) {
	u := uploadsSetup(t)
	n := u.uploadsSeed(u.pFull, "/v.txt", "one", files.ConflictFail)
	u.uploadsSeed(u.pFull, "/v.txt", "two", files.ConflictReplace)
	nid := ids.String(n.ID)
	vs, _ := u.svc.ListVersions(context.Background(), n.ID)
	vid := ids.String(vs[0].ID)
	// Client B: everything is 404.
	expect(t, u.masterB.do("GET", "/files/"+nid+"/versions", nil), 404, "not_found")
	expect(t, u.masterB.do("GET", "/files/"+nid+"/versions/"+vid+"/content", nil), 404, "not_found")
	expect(t, u.masterB.do("POST", "/files/"+nid+"/versions/"+vid+"/restore", nil), 404, "not_found")
	expect(t, u.masterB.do("DELETE", "/files/"+nid+"/versions/"+vid, nil), 404, "not_found")
	expect(t, u.env.client().do("GET", "/files/"+nid+"/versions", nil), 401, "unauthenticated")
	// Read-only grant: can list and download, cannot restore.
	ro := u.uploadsSeed(u.pRO, "/r.txt", "one", files.ConflictFail)
	u.uploadsSeed(u.pRO, "/r.txt", "two", files.ConflictReplace)
	rvs, _ := u.svc.ListVersions(context.Background(), ro.ID)
	rid, rvid := ids.String(ro.ID), ids.String(rvs[0].ID)
	expect(t, u.masterA.do("GET", "/files/"+rid+"/versions", nil), 200, "")
	if rec := u.masterA.do("GET", "/files/"+rid+"/versions/"+rvid+"/content", nil); rec.Code != 200 || rec.Body.String() != "one" {
		t.Fatalf("read-only download: %d", rec.Code)
	}
	expect(t, u.masterA.do("POST", "/files/"+rid+"/versions/"+rvid+"/restore", nil), 404, "not_found")
	// A folder id is not a file.
	d := u.svcFolder(u.pFull, "dir")
	expect(t, u.masterA.do("GET", "/files/"+ids.String(d.ID)+"/versions", nil), 404, "not_found")
	// An audit failure rolls the restore back.
	u.failSvc.Store(true)
	expect(t, u.masterA.do("POST", "/files/"+nid+"/versions/"+vid+"/restore", nil), 503, "audit_unavailable")
	u.failSvc.Store(false)
	if u.live(u.pFull, "/v.txt") != "two" {
		t.Fatal("restore not rolled back")
	}
	// An audit failure at download start serves nothing.
	u.writer.fail.Store(true)
	expect(t, u.masterA.do("GET", "/files/"+nid+"/versions/"+vid+"/content", nil), 503, "audit_unavailable")
	u.writer.fail.Store(false)
}

// -------------------------------------------------------------- quarantine

func TestQuarantineListReleasePurge(t *testing.T) {
	u := uploadsSetup(t)
	n1 := u.uploadsSeed(u.pFull, "/bad1.bin", "virus-one", files.ConflictFail)
	n2 := u.uploadsSeed(u.pFull, "/bad2.bin", "virus-two", files.ConflictFail)
	for _, n := range []files.Node{n1, n2} {
		if _, err := u.svc.Quarantine(context.Background(), u.adminActor(), n.ID, "Eicar-Test-Signature", "clamav"); err != nil {
			t.Fatal(err)
		}
	}
	rec := u.admin.do("GET", "/admin/quarantine", nil)
	expect(t, rec, 200, "")
	var pg gen.QuarantineItemPage
	uploadsJSON(t, rec, &pg)
	if len(pg.Items) != 2 || pg.Items[0].Signature != "Eicar-Test-Signature" || pg.Items[0].Project.Id != gen.Uuid(u.pFull.ID.Bytes) {
		t.Fatalf("list: %+v", pg.Items)
	}
	// Not for clients, not unauthenticated, and the project filter works.
	expect(t, u.masterA.do("GET", "/admin/quarantine", nil), 404, "not_found")
	expect(t, u.env.client().do("GET", "/admin/quarantine", nil), 401, "unauthenticated")
	rec = u.admin.do("GET", "/admin/quarantine?project_id="+u.pB.IDString(), nil)
	pg = gen.QuarantineItemPage{}
	uploadsJSON(t, rec, &pg)
	if len(pg.Items) != 0 {
		t.Fatal("filter ignored")
	}
	id1, id2 := ids.String(n1.ID), ids.String(n2.ID)
	body := gen.ReleaseQuarantineRequest{Reason: "false positive, verified by hand"}
	expect(t, u.masterA.do("POST", "/admin/quarantine/"+id1+"/release", body), 404, "not_found")
	expect(t, u.admin.do("POST", "/admin/quarantine/"+id1+"/release", body), 403, "reauth_required")
	expect(t, u.admin.do("POST", "/auth/reauth", gen.ReauthRequest{Password: strongPW}), 200, "")
	expect(t, u.admin.do("POST", "/admin/quarantine/"+id1+"/release", gen.ReleaseQuarantineRequest{Reason: " "}), 400, "validation_failed")
	rec = u.admin.do("POST", "/admin/quarantine/"+id1+"/release", body)
	expect(t, rec, 200, "")
	var node gen.Node
	uploadsJSON(t, rec, &node)
	if node.Path != "/bad1.bin" || u.live(u.pFull, "/bad1.bin") != "virus-one" {
		t.Fatalf("release: %+v", node)
	}
	if u.events(u.pFull, "security.file.released") != 1 {
		t.Fatal("security.file.released not audited")
	}
	expect(t, u.admin.do("POST", "/admin/quarantine/"+id1+"/release", body), 404, "not_found")
	// Purge.
	expect(t, u.masterA.do("DELETE", "/admin/quarantine/"+id2, nil), 404, "not_found")
	if rec := u.admin.do("DELETE", "/admin/quarantine/"+id2, nil); rec.Code != 204 {
		t.Fatalf("purge: %d %s", rec.Code, rec.Body)
	}
	if u.events(u.pFull, "file.purged") != 1 {
		t.Fatal("file.purged not audited")
	}
	expect(t, u.admin.do("DELETE", "/admin/quarantine/"+id2, nil), 404, "not_found")
	// Audit failure rolls the release back.
	n3 := u.uploadsSeed(u.pFull, "/bad3.bin", "virus-three", files.ConflictFail)
	_, _ = u.svc.Quarantine(context.Background(), u.adminActor(), n3.ID, "Sig", "clamav")
	u.failSvc.Store(true)
	expect(t, u.admin.do("POST", "/admin/quarantine/"+ids.String(n3.ID)+"/release", body), 503, "audit_unavailable")
	u.failSvc.Store(false)
	if _, err := u.node(u.pFull, "/bad3.bin"); err == nil {
		t.Fatal("released despite the audit failure")
	}
}

// ------------------------------------------------------------ purgeProject

func TestPurgeProject(t *testing.T) {
	u := uploadsSetup(t)
	n := u.uploadsSeed(u.pRO, "/keep.txt", "one", files.ConflictFail)
	u.uploadsSeed(u.pRO, "/keep.txt", "two", files.ConflictReplace)
	gone := u.uploadsSeed(u.pRO, "/gone.txt", "g", files.ConflictFail)
	u.trashDelete(gone)
	bad := u.uploadsSeed(u.pRO, "/bad.bin", "v", files.ConflictFail)
	_, _ = u.svc.Quarantine(context.Background(), u.adminActor(), bad.ID, "Sig", "clamav")
	_ = n
	pid := u.pRO.IDString()
	req := gen.PurgeProjectRequest{ConfirmCode: "x", Password: strongPW}
	// Not deleted yet: the capability check comes first, then step-up, then state.
	expect(t, u.masterA.do("POST", "/admin/projects/"+pid+"/purge", req), 404, "not_found")
	expect(t, u.admin.do("POST", "/admin/projects/"+pid+"/purge", req), 403, "reauth_required")
	expect(t, u.admin.do("POST", "/auth/reauth", gen.ReauthRequest{Password: strongPW}), 200, "")
	expect(t, u.admin.do("POST", "/admin/projects/"+pid+"/purge", req), 409, "project_not_deleted")
	if _, err := u.pool.Exec(context.Background(), `UPDATE app.projects SET status='deleted', deleted_at=now() WHERE id=$1`, u.pRO.ID); err != nil {
		t.Fatal(err)
	}
	var code string
	if err := u.pool.QueryRow(context.Background(), `SELECT code FROM app.projects WHERE id=$1`, u.pRO.ID).Scan(&code); err != nil {
		t.Fatal(err)
	}
	expect(t, u.admin.do("POST", "/admin/projects/"+pid+"/purge", gen.PurgeProjectRequest{ConfirmCode: "wrong", Password: strongPW}), 400, "validation_failed")
	expect(t, u.admin.do("POST", "/admin/projects/"+pid+"/purge", gen.PurgeProjectRequest{ConfirmCode: code, Password: "not the password"}), 400, "validation_failed")
	if u.count(`SELECT count(*) FROM app.file_nodes WHERE project_id=$1`, u.pRO.ID) == 0 {
		t.Fatal("a refused purge destroyed data")
	}
	// An audit failure rolls the whole purge back and leaves the files.
	u.writer.fail.Store(true)
	expect(t, u.admin.do("POST", "/admin/projects/"+pid+"/purge", gen.PurgeProjectRequest{ConfirmCode: code, Password: strongPW}), 503, "audit_unavailable")
	u.writer.fail.Store(false)
	if u.count(`SELECT count(*) FROM app.file_nodes WHERE project_id=$1`, u.pRO.ID) == 0 {
		t.Fatal("purge not rolled back")
	}
	if _, err := os.Stat(filepath.Join(u.root, "projects", u.pRO.Key, "files", "keep.txt")); err != nil {
		t.Fatalf("files removed despite rollback: %v", err)
	}
	rec := u.admin.do("POST", "/admin/projects/"+pid+"/purge", gen.PurgeProjectRequest{ConfirmCode: strings.ToUpper(code), Password: strongPW})
	expect(t, rec, 202, "")
	var job gen.Job
	uploadsJSON(t, rec, &job)
	if job.Kind != gen.JobKindPurge || job.State != gen.JobStateSucceeded {
		t.Fatalf("job: %+v", job)
	}
	for _, tbl := range []string{"file_nodes", "file_versions", "trash_items", "quarantine_items"} {
		if u.count(`SELECT count(*) FROM app.`+tbl+` WHERE project_id=$1`, u.pRO.ID) != 0 {
			t.Fatalf("%s rows remain", tbl)
		}
	}
	for _, d := range []string{"projects", "trash", "versions"} {
		if _, err := os.Stat(filepath.Join(u.root, d, u.pRO.Key)); !os.IsNotExist(err) {
			t.Fatalf("%s/%s remains: %v", d, u.pRO.Key, err)
		}
	}
	if u.events(u.pRO, "project.purged") != 1 {
		t.Fatal("project.purged not audited")
	}
	// The audit history of the project stays.
	if u.events(u.pRO, "file.upload.completed") == 0 {
		t.Fatal("audit history was destroyed")
	}
	if u.count(`SELECT count(*) FROM app.jobs WHERE id=$1`, mustPG(ids.String(pgtype.UUID{Bytes: job.Id, Valid: true}))) != 1 {
		t.Fatal("job row missing")
	}
	// Other projects are untouched.
	u.uploadsSeed(u.pFull, "/still.txt", "x", files.ConflictFail)
}
