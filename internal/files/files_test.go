// SPDX-License-Identifier: AGPL-3.0-only

package files_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/files/filestest"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

var ctx = context.Background()
var noID pgtype.UUID

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	if files.Code(err) != code {
		t.Fatalf("error = %v (code %q), want code %q", err, files.Code(err), code)
	}
}

// delta runs fn and returns how many audit events it produced for the project.
func delta(e *filestest.Env, p files.Project, fn func()) int {
	before := e.Events(p, "")
	fn()
	return e.Events(p, "") - before
}

func TestOperationsEmitExactlyOneAuditEvent(t *testing.T) {
	e := filestest.New(t, false)
	p := e.Proj
	var docs, arch, f files.Node
	steps := []struct {
		name string
		want int
		fn   func()
	}{
		{"create folder", 1, func() { docs = e.MustFolder(p, noID, "Docs") }},
		{"create folder 2", 1, func() { arch = e.MustFolder(p, noID, "Archive") }},
		{"ingest", 1, func() { f = e.MustUpload(p, "/Docs/a.txt", "hello") }},
		{"rename", 1, func() {
			n, err := e.Svc.Rename(ctx, e.Actor, f.ID, "b.txt")
			if err != nil {
				t.Fatal(err)
			}
			f = n
		}},
		{"move", 1, func() {
			r := e.Svc.Move(ctx, e.Actor, files.MoveRequest{NodeIDs: []pgtype.UUID{f.ID}, DestFolderID: arch.ID})
			if r.Results[0].Status != "ok" {
				t.Fatal(r.Results[0])
			}
			f = *r.Results[0].Node
		}},
		{"copy", 1, func() {
			r := e.Svc.Copy(ctx, e.Actor, files.MoveRequest{NodeIDs: []pgtype.UUID{f.ID}, DestFolderID: docs.ID})
			if r.Results[0].Status != "ok" {
				t.Fatal(r.Results[0])
			}
		}},
		{"delete", 1, func() {
			r := e.Svc.Delete(ctx, e.Actor, []pgtype.UUID{f.ID})
			if r.Results[0].Status != "ok" {
				t.Fatal(r.Results[0])
			}
		}},
	}
	for _, s := range steps {
		if got := delta(e, p, s.fn); got != s.want {
			t.Fatalf("%s: %d audit events, want %d (%v)", s.name, got, s.want, e.EventTypes(p))
		}
	}
	want := []string{"folder.created", "folder.created", "file.upload.completed", "file.renamed", "file.moved", "file.copied", "file.deleted"}
	got := e.EventTypes(p)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("events %v, want %v", got, want)
	}
	items, _, err := e.Svc.ListTrash(ctx, p.ID, "", 10)
	if err != nil || len(items) != 1 {
		t.Fatalf("trash %v %v", items, err)
	}
	if d := delta(e, p, func() {
		r := e.Svc.Restore(ctx, e.Actor, []pgtype.UUID{items[0].ID}, files.RestoreOpts{})
		if r.Results[0].Status != "ok" {
			t.Fatal(r.Results[0].Err)
		}
	}); d != 1 {
		t.Fatalf("restore events %d", d)
	}
	n, _ := e.Svc.GetByPath(ctx, p.ID, "/Archive/b.txt")
	e.Svc.Delete(ctx, e.Actor, []pgtype.UUID{n.ID})
	items, _, _ = e.Svc.ListTrash(ctx, p.ID, "", 10)
	if d := delta(e, p, func() {
		if err := e.Svc.PurgeTrash(ctx, e.Actor, items[0].ID); err != nil {
			t.Fatal(err)
		}
	}); d != 1 {
		t.Fatalf("purge events %d", d)
	}
}

// A failed audit write rolls the transaction back and the filesystem is left as it was.
func TestAuditFailureRollsBackAndLeavesFilesystemConsistent(t *testing.T) {
	e := filestest.New(t, false)
	p := e.Proj
	f := e.MustUpload(p, "/a.txt", "data")
	d := e.MustFolder(p, noID, "D")
	idx0 := e.Events(p, "")

	fail := errors.New("audit store down")
	e.Svc.AuditWrite = func(ctx context.Context, tx pgx.Tx, ev *audit.Event) error {
		_ = tx.Rollback(ctx)
		return fail
	}
	if _, err := e.Svc.CreateFolder(ctx, e.Actor, p.ID, noID, "New"); err == nil {
		t.Fatal("create folder succeeded")
	}
	if e.Exists(p, "/New") {
		t.Fatal("folder left on disk")
	}
	if _, err := e.Svc.Rename(ctx, e.Actor, f.ID, "z.txt"); err == nil {
		t.Fatal("rename succeeded")
	}
	if !e.Exists(p, "/a.txt") || e.Exists(p, "/z.txt") {
		t.Fatal("rename not undone")
	}
	if r := e.Svc.Move(ctx, e.Actor, files.MoveRequest{NodeIDs: []pgtype.UUID{f.ID}, DestFolderID: d.ID}); r.Results[0].Status != "failed" {
		t.Fatal("move succeeded")
	}
	if !e.Exists(p, "/a.txt") || e.Exists(p, "/D/a.txt") {
		t.Fatal("move not undone")
	}
	if r := e.Svc.Delete(ctx, e.Actor, []pgtype.UUID{f.ID}); r.Results[0].Status != "failed" {
		t.Fatal("delete succeeded")
	}
	if !e.Exists(p, "/a.txt") {
		t.Fatal("delete not undone")
	}
	st := e.Stage("up1", []byte("new"))
	if _, err := e.Svc.IngestFromStaging(ctx, files.IngestParams{ProjectID: p.ID, Path: "/up.txt", StagingFile: st, Actor: e.Actor, TransferID: ids.New()}); err == nil {
		t.Fatal("ingest succeeded")
	}
	if e.Exists(p, "/up.txt") {
		t.Fatal("ingest left file in place")
	}
	if _, err := os.Stat(filepath.Join(e.Root, "staging", st)); err != nil {
		t.Fatal("staging file not restored:", err)
	}
	if _, err := e.Svc.GetByPath(ctx, p.ID, "/up.txt"); files.Code(err) != files.CodeNotFound {
		t.Fatal("index row left behind", err)
	}
	// Replace path: the version rename must be undone too.
	if _, err := e.Svc.IngestFromStaging(ctx, files.IngestParams{ProjectID: p.ID, Path: "/a.txt", StagingFile: st, Actor: e.Actor, Conflict: files.ConflictReplace, TransferID: ids.New()}); err == nil {
		t.Fatal("replace succeeded")
	}
	if e.Read(p, "/a.txt") != "data" {
		t.Fatal("original content lost")
	}
	if vs, _ := e.Svc.ListVersions(ctx, f.ID); len(vs) != 0 {
		t.Fatal("version row left behind")
	}
	if e.Events(p, "") != idx0 {
		t.Fatal("events were written")
	}
	// A caller hook failing inside the transaction also rolls everything back.
	e.Svc.AuditWrite = func(ctx context.Context, tx pgx.Tx, ev *audit.Event) error { return nil }
	a := e.Actor
	a.InTx = func(context.Context, pgx.Tx) error { return fail }
	if _, err := e.Svc.CreateFolder(ctx, a, p.ID, noID, "Hooked"); err == nil || e.Exists(p, "/Hooked") {
		t.Fatal("InTx failure not rolled back")
	}
}

func TestNFCAndCaseCollisions(t *testing.T) {
	e := filestest.New(t, false)
	p := e.Proj
	nfc, nfd := "café", "café"
	n := e.MustFolder(p, noID, nfd)
	if n.Name != nfc {
		t.Fatalf("stored %q, want NFC", n.Name)
	}
	if _, err := e.Svc.CreateFolder(ctx, e.Actor, p.ID, noID, nfc); files.Code(err) != files.CodeNameConflict {
		t.Fatalf("NFC dup: %v", err)
	}
	if _, err := e.Svc.CreateFolder(ctx, e.Actor, p.ID, noID, "CAFÉ"); files.Code(err) != files.CodeNameConflict {
		t.Fatalf("case dup: %v", err)
	}
	g, err := e.Svc.GetByPath(ctx, p.ID, "/"+nfd)
	if err != nil || g.ID != n.ID {
		t.Fatalf("lookup by NFD path: %v", err)
	}
	e.MustUpload(p, "/Report.pdf", "x")
	res, err := e.Svc.NameCheck(ctx, p.ID, noID, []string{"report.pdf", "Report.pdf", "new.pdf", "bad:name", "CON.txt", nfd})
	if err != nil {
		t.Fatal(err)
	}
	if !res[0].Exists || res[0].Collision != "case" || res[0].KeepBoth != "report (1).pdf" {
		t.Fatalf("%+v", res[0])
	}
	if res[1].Collision != "exact" || res[2].Exists || res[3].Valid || res[3].Problem != "windows_hostile_character" || res[4].Problem != "windows_reserved" {
		t.Fatalf("%+v", res)
	}
	if !res[5].Exists || res[5].Normalized != nfc {
		t.Fatalf("%+v", res[5])
	}
	// Upload keep_both avoids the collision.
	r, err := e.Upload(p, "/report.PDF", []byte("y"), files.ConflictKeepBoth)
	if err != nil || r.Node.Name != "report (1).PDF" {
		t.Fatalf("keep both: %v %q", err, r.Node.Name)
	}
	if _, err := e.Upload(p, "/report.pdf", []byte("y"), files.ConflictFail); files.Code(err) != files.CodeNameConflict {
		t.Fatalf("fail mode: %v", err)
	}
	if _, err := e.Upload(p, "/Report.pdf", []byte("y"), files.ConflictSkip); files.Code(err) != files.CodeSkipped {
		t.Fatalf("skip mode: %v", err)
	}
	// Invalid names are rejected by every entry point.
	for _, bad := range []string{"..", "a/b", "con", "x.", "tab\tname", "a‮b"} {
		if _, err := e.Svc.CreateFolder(ctx, e.Actor, p.ID, noID, bad); files.Code(err) != files.CodeNameInvalid {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestSymlinksAndTraversalAreRefused(t *testing.T) {
	e := filestest.New(t, false)
	p := e.Proj
	f := e.MustUpload(p, "/real.txt", "real")
	d := e.MustFolder(p, noID, "dir")
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	other := e.NewProject("other")
	otherFile := e.MustUpload(other, "/o.txt", "other-project")

	// A file replaced by a symlink to an outside file, a dir by a symlink to an outside dir,
	// and a symlink into another project: none can be read, listed or renamed through.
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Remove(e.Live(p, "/real.txt")))
	must(os.Symlink(filepath.Join(outside, "secret"), e.Live(p, "/real.txt")))
	if fh, _, err := e.Svc.OpenFile(ctx, f.ID); err == nil {
		fh.Close()
		t.Fatal("opened a symlink to an outside file")
	} else if files.Code(err) != files.CodeSymlink {
		t.Fatalf("code %q (%v)", files.Code(err), err)
	}
	must(os.Remove(e.Live(p, "/dir")))
	must(os.Symlink(outside, e.Live(p, "/dir")))
	if _, err := e.Svc.CreateFolder(ctx, e.Actor, p.ID, d.ID, "child"); err == nil {
		t.Fatal("created a folder through a symlinked directory")
	}
	if _, err := os.Stat(filepath.Join(outside, "child")); err == nil {
		t.Fatal("outside directory was written to")
	}
	if _, err := e.FS.ReadDir("projects/" + p.Key + "/files/dir"); !errors.Is(err, files.ErrSymlink) {
		t.Fatalf("ReadDir through symlink: %v", err)
	}
	if r := e.Svc.Delete(ctx, e.Actor, []pgtype.UUID{d.ID}); r.Results[0].Status == "ok" {
		// Moving the symlink itself to trash would be harmless but must not follow it.
		if _, err := os.Stat(filepath.Join(outside, "secret")); err != nil {
			t.Fatal("outside file removed")
		}
	}
	must(os.Symlink(e.Live(other, "/o.txt"), e.Live(p, "/link-to-other")))
	if _, err := e.Svc.IndexExternal(ctx, files.SystemActor("reconciler"), p.ID, "/link-to-other", files.ExternalOpts{}); err == nil {
		t.Fatal("indexed a symlink")
	}
	if _, err := os.Stat(e.Live(other, "/o.txt")); err != nil || otherFile.ID == f.ID {
		t.Fatal("other project damaged")
	}
	// Traversal strings never reach the filesystem layer.
	for _, bad := range []string{"/../x", "/a/../../x", "/a/./b", "/a\x00b"} {
		if _, err := e.Svc.GetByPath(ctx, p.ID, bad); files.Code(err) != files.CodeNameInvalid {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if _, err := e.FS.StagingRel("../projects/x"); err == nil {
		t.Fatal("staging escape accepted")
	}
	if _, err := e.FS.StagingRel("/etc/passwd"); err == nil {
		t.Fatal("absolute staging path accepted")
	}
}

func TestVersions(t *testing.T) {
	e := filestest.New(t, false)
	p := e.Proj
	n := e.MustUpload(p, "/v.txt", "one")
	for _, c := range []string{"two", "three"} {
		if r, err := e.Upload(p, "/v.txt", []byte(c), files.ConflictReplace); err != nil || !r.Replaced || r.Node.ID != n.ID {
			t.Fatalf("replace: %+v %v", r, err)
		}
	}
	cur, _ := e.Svc.Get(ctx, n.ID)
	if cur.VersionNo != 3 || e.Read(p, "/v.txt") != "three" {
		t.Fatalf("current v%d %q", cur.VersionNo, e.Read(p, "/v.txt"))
	}
	vs, err := e.Svc.ListVersions(ctx, n.ID)
	if err != nil || len(vs) != 2 || vs[0].VersionNumber != 2 || vs[1].VersionNumber != 1 {
		t.Fatalf("%+v %v", vs, err)
	}
	fh, _, err := e.Svc.OpenVersion(ctx, vs[1].ID)
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 10)
	k, _ := fh.Read(b)
	fh.Close()
	if string(b[:k]) != "one" {
		t.Fatalf("version 1 content %q", b[:k])
	}
	if e.Events(p, "file.version.created") != 2 {
		t.Fatal("version events", e.EventTypes(p))
	}
	// Restore version 1: current content ("three") becomes a version, node id unchanged, version 1 stays listed.
	d := delta(e, p, func() {
		m, err := e.Svc.RestoreVersion(ctx, e.Actor, n.ID, vs[1].ID)
		if err != nil || m.ID != n.ID || m.VersionNo != 4 {
			t.Fatalf("restore: %+v %v", m, err)
		}
	})
	if d != 1 || e.Events(p, "file.version.restored") != 1 {
		t.Fatalf("restore audit events %d", d)
	}
	if e.Read(p, "/v.txt") != "one" {
		t.Fatal("content not restored")
	}
	vs, _ = e.Svc.ListVersions(ctx, n.ID)
	if len(vs) != 3 {
		t.Fatalf("%d versions after restore", len(vs))
	}
	// Usage accounting.
	u, _ := e.Q.GetUsage(ctx, p.ID)
	if u.LiveBytes != 3 || u.VersionsBytes != int64(3+3+5) && u.VersionsBytes <= 0 {
		t.Fatalf("usage %+v", u)
	}
	// Retention: keep the last 1 and anything newer than 0 days (keep_more): older ones go.
	e.Settings.VersionKeepCount, e.Settings.VersionKeepDays, e.Settings.VersionMode = 1, 0, "keep_more"
	time.Sleep(10 * time.Millisecond)
	cnt, err := e.Svc.PurgeExpiredVersions(ctx, 100)
	if err != nil || cnt != 2 {
		t.Fatalf("purged %d: %v", cnt, err)
	}
	vs, _ = e.Svc.ListVersions(ctx, n.ID)
	if len(vs) != 1 || vs[0].VersionNumber != 4-1 {
		t.Fatalf("after retention: %+v", vs)
	}
	var sys int
	_ = e.Pool.QueryRow(ctx, "SELECT count(*) FROM audit.events WHERE event_type = 'system.versions.purged'").Scan(&sys)
	if e.Events(p, "file.version.purged") != 2 || sys < 1 {
		t.Fatalf("%v", e.EventTypes(p))
	}
	entries, _ := os.ReadDir(filepath.Join(e.Root, "versions", p.Key))
	if len(entries) != 1 {
		t.Fatalf("%d version files left", len(entries))
	}
	// Protocol overwrite: preserve, then index the new content; version_no is bumped.
	pv, err := e.Svc.PreserveVersion(ctx, files.SystemActor("worker"), p.ID, "/v.txt")
	if err != nil || pv == nil {
		t.Fatal(pv, err)
	}
	if pv2, _ := e.Svc.PreserveVersion(ctx, files.SystemActor("worker"), p.ID, "/v.txt"); pv2 == nil || pv2.ID != pv.ID {
		t.Fatal("PreserveVersion is not idempotent")
	}
	if err := os.WriteFile(e.Live(p, "/v.txt"), []byte("sftp-new"), 0o640); err != nil {
		t.Fatal(err)
	}
	r, err := e.Svc.IndexExternal(ctx, e.Actor, p.ID, "/v.txt", files.ExternalOpts{TransferID: ids.New()})
	if err != nil || r.Change != files.ChangeUpdated || r.Node.ID != n.ID || r.Node.VersionNo != 5 {
		t.Fatalf("%+v %v", r, err)
	}
	if e.Events(p, "file.upload.completed") < 4 {
		t.Fatal(e.EventTypes(p))
	}
}

func TestTrashRestoreConflicts(t *testing.T) {
	e := filestest.New(t, false)
	p := e.Proj
	del := func(n files.Node) pgtype.UUID {
		r := e.Svc.Delete(ctx, e.Actor, []pgtype.UUID{n.ID})
		if r.Results[0].Status != "ok" {
			t.Fatal(r.Results[0].Err)
		}
		return r.Results[0].TrashItemID
	}
	restore := func(id pgtype.UUID, o files.RestoreOpts) files.ItemResult {
		return e.Svc.Restore(ctx, e.Actor, []pgtype.UUID{id}, o).Results[0]
	}
	f := e.MustUpload(p, "/doc.txt", "old")
	tid := del(f)
	if e.Exists(p, "/doc.txt") {
		t.Fatal("file still live after delete")
	}
	if _, err := e.Svc.GetByPath(ctx, p.ID, "/doc.txt"); files.Code(err) != files.CodeNotFound {
		t.Fatal("index row remains")
	}
	e.MustUpload(p, "/doc.txt", "new")
	// fail (default)
	if r := restore(tid, files.RestoreOpts{}); r.Status != "failed" || r.Code != files.CodeNameConflict {
		t.Fatalf("%+v", r)
	}
	if !e.Exists(p, "/doc.txt") || e.Read(p, "/doc.txt") != "new" {
		t.Fatal("conflict overwrote the live file")
	}
	// keep_both
	r := restore(tid, files.RestoreOpts{Conflict: files.ConflictKeepBoth})
	if r.Status != "ok" || r.Node.Name != "doc (restored).txt" || e.Read(p, "/doc (restored).txt") != "old" || r.Node.ID != f.ID {
		t.Fatalf("%+v", r)
	}
	// replace: existing becomes a version, restored content takes the path
	g := e.MustUpload(p, "/g.txt", "gen1")
	gt := del(g)
	e.MustUpload(p, "/g.txt", "gen2")
	if r := restore(gt, files.RestoreOpts{Conflict: files.ConflictReplace}); r.Status != "ok" || e.Read(p, "/g.txt") != "gen1" {
		t.Fatalf("%+v", r)
	}
	gn := mustGet(t, e, p, "/g.txt")
	if vs, _ := e.Svc.ListVersions(ctx, gn.ID); len(vs) != 1 {
		t.Fatalf("replaced content not kept as version: %d", len(vs))
	}

	// Folder with a subtree: descendants keep their node ids.
	d := e.MustFolder(p, noID, "Folder")
	sub := e.MustFolder(p, d.ID, "Sub")
	leaf := e.MustUpload(p, "/Folder/Sub/leaf.txt", "leaf")
	ft := del(d)
	if e.Exists(p, "/Folder") {
		t.Fatal("folder live after delete")
	}
	if r := restore(ft, files.RestoreOpts{}); r.Status != "ok" {
		t.Fatalf("%+v", r)
	}
	lf := mustGet(t, e, p, "/Folder/Sub/leaf.txt")
	sb := mustGet(t, e, p, "/Folder/Sub")
	if lf.ID != leaf.ID || sb.ID != sub.ID || e.Read(p, "/Folder/Sub/leaf.txt") != "leaf" || lf.ParentID != sb.ID {
		t.Fatal("subtree ids not preserved")
	}
	// parent missing, then CreateParents
	lt := del(lf)
	st := del(mustGet(t, e, p, "/Folder"))
	_ = st
	if r := restore(lt, files.RestoreOpts{}); r.Status != "failed" || r.Code != files.CodeParentMissing {
		t.Fatalf("%+v", r)
	}
	before := e.Events(p, "folder.created")
	if r := restore(lt, files.RestoreOpts{CreateParents: true}); r.Status != "ok" || e.Read(p, "/Folder/Sub/leaf.txt") != "leaf" {
		t.Fatalf("%+v", r)
	}
	if e.Events(p, "folder.created")-before != 2 {
		t.Fatal("recreated parents not audited")
	}
	// retention purge removes the file from disk and writes the aggregate event.
	h := e.MustUpload(p, "/h.txt", "bye")
	ht := del(h)
	if _, err := e.Pool.Exec(ctx, "UPDATE app.trash_items SET purge_after = now() - interval '1 hour' WHERE id = $1", ht); err != nil {
		t.Fatal(err)
	}
	item, _ := e.Svc.GetTrashItem(ctx, ht)
	tfile := filepath.Join(e.Root, "trash", p.Key, ids.String(item.StorageKey))
	if _, err := os.Stat(tfile); err != nil {
		t.Fatal(err)
	}
	if n, err := e.Svc.PurgeExpiredTrash(ctx, 10); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	if _, err := os.Stat(tfile); err == nil {
		t.Fatal("trash file not removed")
	}
	if e.Events(p, "file.purged") != 1 {
		t.Fatal(e.EventTypes(p))
	}
	if _, err := e.Svc.GetTrashItem(ctx, ht); err != nil {
		t.Fatal(err)
	}
	if r := restore(ht, files.RestoreOpts{}); r.Code != files.CodeNotFound {
		t.Fatalf("restored a purged item: %+v", r)
	}
}

func mustGet(t *testing.T, e *filestest.Env, p files.Project, path string) files.Node {
	t.Helper()
	n, err := e.Svc.GetByPath(ctx, p.ID, path)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return n
}

func TestProtocolStyleFolderDeleteRestoresByCorrelation(t *testing.T) {
	e := filestest.New(t, false)
	p := e.Proj
	d := e.MustFolder(p, noID, "Proj")
	a := e.MustUpload(p, "/Proj/a.txt", "a")
	b := e.MustUpload(p, "/Proj/b.txt", "b")
	corr := ids.New()
	act := e.Actor
	act.CorrelationID = corr
	r := e.Svc.Delete(ctx, act, []pgtype.UUID{a.ID, b.ID})
	if r.CorrelationID != corr || r.Results[0].Status != "ok" || r.Results[1].Status != "ok" {
		t.Fatalf("%+v", r)
	}
	e.Svc.Delete(ctx, e.Actor, []pgtype.UUID{d.ID}) // the empty folder (like the rmdir events)
	res := e.Svc.Restore(ctx, e.Actor, []pgtype.UUID{r.Results[0].TrashItemID}, files.RestoreOpts{IncludeCorrelated: true, CreateParents: true})
	if len(res.Results) != 2 {
		t.Fatalf("%d results", len(res.Results))
	}
	for _, x := range res.Results {
		if x.Status != "ok" {
			t.Fatalf("%+v", x)
		}
	}
	if e.Read(p, "/Proj/a.txt") != "a" || e.Read(p, "/Proj/b.txt") != "b" {
		t.Fatal("contents")
	}
}

func TestCrossProjectMoveAndCopy(t *testing.T) {
	e := filestest.New(t, false)
	src := e.Proj
	dst := e.NewProject("dest")
	d := e.MustFolder(src, noID, "Plans")
	f := e.MustUpload(src, "/Plans/p.dwg", "drawing")
	e.MustUpload(src, "/Plans/p.dwg-copy", "x")
	if _, err := e.Upload(src, "/Plans/p.dwg", []byte("drawing2"), files.ConflictReplace); err != nil {
		t.Fatal(err)
	}
	destRoot := e.MustFolder(dst, noID, "Incoming")
	before := [2]int{e.Events(src, ""), e.Events(dst, "")}
	r := e.Svc.Move(ctx, e.Actor, files.MoveRequest{NodeIDs: []pgtype.UUID{d.ID}, DestProjectID: dst.ID, DestFolderID: destRoot.ID})
	if r.Results[0].Status != "ok" {
		t.Fatal(r.Results[0].Err)
	}
	if e.Exists(src, "/Plans") || e.Read(dst, "/Incoming/Plans/p.dwg") != "drawing2" {
		t.Fatal("files not moved on disk")
	}
	if e.Events(src, "")-before[0] != 1 || e.Events(dst, "")-before[1] != 1 {
		t.Fatalf("events src +%d dst +%d, want one on each side", e.Events(src, "")-before[0], e.Events(dst, "")-before[1])
	}
	moved := mustGet(t, e, dst, "/Incoming/Plans/p.dwg")
	if moved.ID != f.ID || moved.ProjectID != dst.ID {
		t.Fatal("node id/project not kept")
	}
	if _, err := e.Svc.GetByPath(ctx, src.ID, "/Plans/p.dwg"); files.Code(err) != files.CodeNotFound {
		t.Fatal("source row remains")
	}
	// versions followed the node (still readable, still attributed to the original project's storage)
	vs, _ := e.Svc.ListVersions(ctx, f.ID)
	if len(vs) != 1 {
		t.Fatalf("%d versions", len(vs))
	}
	fh, _, err := e.Svc.OpenVersion(ctx, vs[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	fh.Close()
	us, _ := e.Q.GetUsage(ctx, src.ID)
	ud, _ := e.Q.GetUsage(ctx, dst.ID)
	if us.LiveBytes != 0 || ud.LiveBytes != int64(len("drawing2")+1) || ud.LiveFiles != 2 {
		t.Fatalf("usage src %+v dst %+v", us, ud)
	}
	// moving a folder into itself, and onto an existing name
	plans := mustGet(t, e, dst, "/Incoming/Plans")
	sub := e.MustFolder(dst, plans.ID, "inner")
	if r := e.Svc.Move(ctx, e.Actor, files.MoveRequest{NodeIDs: []pgtype.UUID{plans.ID}, DestFolderID: sub.ID}); r.Results[0].Code != files.CodeInvalidMove {
		t.Fatalf("%+v", r.Results[0])
	}
	// copy back across projects: new ids, source untouched; conflict keep_both
	cr := e.Svc.Copy(ctx, e.Actor, files.MoveRequest{NodeIDs: []pgtype.UUID{plans.ID}, DestProjectID: src.ID})
	if cr.Results[0].Status != "ok" || cr.Results[0].Node.ID == plans.ID {
		t.Fatalf("%+v", cr.Results[0])
	}
	if e.Read(src, "/Plans/p.dwg") != "drawing2" || e.Read(dst, "/Incoming/Plans/p.dwg") != "drawing2" {
		t.Fatal("copy contents")
	}
	cr2 := e.Svc.Copy(ctx, e.Actor, files.MoveRequest{NodeIDs: []pgtype.UUID{plans.ID}, DestProjectID: src.ID, Conflict: files.ConflictKeepBoth})
	if cr2.Results[0].Status != "ok" || cr2.Results[0].Node.Name != "Plans (1)" {
		t.Fatalf("%+v", cr2.Results[0])
	}
	cr3 := e.Svc.Copy(ctx, e.Actor, files.MoveRequest{NodeIDs: []pgtype.UUID{plans.ID}, DestProjectID: src.ID})
	if cr3.Results[0].Code != files.CodeNameConflict {
		t.Fatalf("%+v", cr3.Results[0])
	}
	skip := e.Svc.Copy(ctx, e.Actor, files.MoveRequest{NodeIDs: []pgtype.UUID{plans.ID}, DestProjectID: src.ID, Conflict: files.ConflictSkip})
	if skip.Results[0].Status != "skipped" {
		t.Fatalf("%+v", skip.Results[0])
	}
	// per-item results: a missing id fails only itself
	mix := e.Svc.Delete(ctx, e.Actor, []pgtype.UUID{ids.NewUUID(), moved.ID})
	if mix.Results[0].Status != "failed" || mix.Results[0].Code != files.CodeNotFound || mix.Results[1].Status != "ok" {
		t.Fatalf("%+v", mix.Results)
	}
}

func TestListSortPaginateStarsRecent(t *testing.T) {
	e := filestest.New(t, false)
	p := e.Proj
	e.MustFolder(p, noID, "zdir")
	for i, c := range []string{"b", "a", "c"} {
		e.MustUpload(p, "/"+c+".txt", strings.Repeat("x", (i+1)*10))
	}
	l, err := e.Svc.List(ctx, files.ListParams{ProjectID: p.ID, Limit: 2})
	if err != nil || len(l.Items) != 2 || l.NextCursor == "" || l.Items[0].Name != "zdir" || l.Items[1].Name != "a.txt" {
		t.Fatalf("%+v %v", l, err)
	}
	if l.Totals.Folders != 1 || l.Totals.Files != 3 || l.Totals.Bytes != 60 {
		t.Fatalf("%+v", l.Totals)
	}
	l2, _ := e.Svc.List(ctx, files.ListParams{ProjectID: p.ID, Limit: 2, Cursor: l.NextCursor})
	if len(l2.Items) != 2 || l2.NextCursor != "" || l2.Items[0].Name != "b.txt" {
		t.Fatalf("%+v", l2.Items)
	}
	l3, _ := e.Svc.List(ctx, files.ListParams{ProjectID: p.ID, SortBy: "size", Desc: true})
	if l3.Items[1].Name != "c.txt" {
		t.Fatalf("%v", l3.Items[1].Name)
	}
	u := e.Actor.UserID
	uid, _ := ids.Parse(u)
	a := mustGet(t, e, p, "/a.txt")
	if err := e.Svc.Star(ctx, uid, a.ID); err != nil {
		t.Fatal(err)
	}
	st, _, _ := e.Svc.ListStarred(ctx, uid, noID, "", 10)
	am, _ := e.Svc.StarredAmong(ctx, uid, []pgtype.UUID{a.ID, ids.NewUUID()})
	if len(st) != 1 || !am[a.ID] || len(am) != 1 {
		t.Fatal(st, am)
	}
	_ = e.Svc.Unstar(ctx, uid, a.ID)
	if st, _, _ := e.Svc.ListStarred(ctx, uid, noID, "", 10); len(st) != 0 {
		t.Fatal("unstar")
	}
	rc, _, _ := e.Svc.ListRecent(ctx, uid, p.ID, "", 10) // uploads touch recents
	if len(rc) != 3 {
		t.Fatalf("recent %d", len(rc))
	}
	crumbs, err := e.Svc.Breadcrumbs(ctx, mustGet(t, e, p, "/zdir"))
	if err != nil || len(crumbs) != 0 {
		t.Fatal(crumbs, err)
	}
	sub := e.MustFolder(p, mustGet(t, e, p, "/zdir").ID, "in")
	crumbs, _ = e.Svc.Breadcrumbs(ctx, sub)
	if len(crumbs) != 1 || crumbs[0].Name != "zdir" {
		t.Fatal(crumbs)
	}
	found, _, _ := e.Svc.Search(ctx, p.ID, "B.TX", "", 10)
	if len(found) != 1 {
		t.Fatal(found)
	}
}

func TestIndexExternalIsIdempotentAndEmitsUploadCompleted(t *testing.T) {
	e := filestest.New(t, true)
	p := e.Proj
	if err := os.MkdirAll(e.Live(p, "/in/deep"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.Live(p, "/in/deep/f.bin"), []byte("proto"), 0o640); err != nil {
		t.Fatal(err)
	}
	tr := ids.New()
	r1, err := e.Svc.IndexExternal(ctx, e.Actor, p.ID, "/in/deep/f.bin", files.ExternalOpts{TransferID: tr})
	if err != nil || r1.Change != files.ChangeCreated || r1.Node.ScanStatus != "pending" || len(r1.Node.Sha256) != 32 {
		t.Fatalf("%+v %v", r1, err)
	}
	r2, err := e.Svc.IndexExternal(ctx, e.Actor, p.ID, "/in/deep/f.bin", files.ExternalOpts{TransferID: tr})
	if err != nil || r2.Change != files.ChangeUnchanged || r2.Node.ID != r1.Node.ID {
		t.Fatalf("replay: %+v %v", r2, err)
	}
	if e.Events(p, "file.upload.completed") != 1 || e.Events(p, "folder.created") != 2 {
		t.Fatal(e.EventTypes(p))
	}
	if _, err := e.Svc.IndexExternal(ctx, e.Actor, p.ID, "/in/deep/f.bin", files.ExternalOpts{}); err != nil {
		t.Fatal(err) // no transfer: coerced to a system change-detected observation
	}
	if _, err := e.Svc.IndexExternal(ctx, e.Actor, p.ID, "/missing.txt", files.ExternalOpts{}); err == nil {
		t.Fatal("indexed a missing file")
	}
}

func TestIndexExternalQuietIndexesWithoutAudit(t *testing.T) {
	e := filestest.New(t, true)
	p := e.Proj
	if err := os.WriteFile(e.Live(p, "/q.bin"), []byte("sftp"), 0o640); err != nil {
		t.Fatal(err)
	}
	a := e.Actor
	a.Quiet = true
	before := len(e.EventTypes(p))
	r, err := e.Svc.IndexExternal(ctx, a, p.ID, "/q.bin", files.ExternalOpts{})
	if err != nil || r.Change != files.ChangeCreated || r.Node.CreatedBy.Valid != (a.UserID != "") {
		t.Fatalf("%+v %v", r, err)
	}
	if len(e.EventTypes(p)) != before {
		t.Fatalf("quiet index wrote audit events: %v", e.EventTypes(p))
	}
}

func TestTrashPathTrashesUnindexedFile(t *testing.T) {
	e := filestest.New(t, true)
	p := e.Proj
	if err := os.WriteFile(e.Live(p, "/gone.bin"), []byte("sftp"), 0o640); err != nil {
		t.Fatal(err)
	}
	a := e.Actor
	a.Quiet = true
	if err := e.Svc.TrashPath(ctx, a, p.ID, "/gone.bin"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(e.Live(p, "/gone.bin")); !os.IsNotExist(err) {
		t.Fatalf("file still at its path: %v", err)
	}
	items, _, err := e.Svc.ListTrash(ctx, p.ID, "", 10)
	if err != nil || len(items) != 1 || items[0].OriginalPath != "/gone.bin" {
		t.Fatalf("trash %+v %v", items, err)
	}
}

func TestSettingsFromDatabase(t *testing.T) {
	e := filestest.New(t, true)
	ds := files.DBSettings{DB: e.Pool, ClamEnabled: true}
	s, err := ds.Load(ctx)
	if err != nil || !s.ClamEnabled || !s.HoldUntilScanned || s.TrashDays != 30 || s.VersionKeepCount != 10 || s.VersionKeepDays != 90 {
		t.Fatalf("%+v %v", s, err)
	}
	if _, err := e.Q.InsertSettingsSection(ctx, sqlc.InsertSettingsSectionParams{Section: "retention", Value: []byte(`{"trash_days":7,"version_keep_count":3}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Q.InsertSettingsSection(ctx, sqlc.InsertSettingsSectionParams{Section: "antivirus", Value: []byte(`{"scan_mode":"async"}`)}); err != nil {
		t.Fatal(err)
	}
	s, _ = ds.Load(ctx)
	if s.TrashDays != 7 || s.VersionKeepCount != 3 || s.HoldUntilScanned || !s.ClamEnabled {
		t.Fatalf("%+v", s)
	}
}

func TestSettingsAPIFieldNames(t *testing.T) {
	e := filestest.New(t, true)
	ds := files.DBSettings{DB: e.Pool, ClamEnabled: true}
	// storage.md: by default the rule that keeps more wins (version_rule "any").
	if s, _ := ds.Load(ctx); s.VersionMode != "keep_more" {
		t.Fatalf("default version mode %q", s.VersionMode)
	}
	if _, err := e.Q.InsertSettingsSection(ctx, sqlc.InsertSettingsSectionParams{Section: "retention", Value: []byte(`{"version_rule":"all"}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Q.InsertSettingsSection(ctx, sqlc.InsertSettingsSectionParams{Section: "antivirus", Value: []byte(`{"enabled":true,"scan_mode":"hold_until_scanned"}`)}); err != nil {
		t.Fatal(err)
	}
	s, _ := ds.Load(ctx)
	if s.VersionMode != "keep_less" || !s.HoldUntilScanned {
		t.Fatalf("%+v", s)
	}
}

// Keyset paging must walk exactly the same sequence as one big page, for every
// sort and direction, at the root and inside a folder, with tied keys, NULL
// sizes (folders) and mixed case names; folders always come first.
func TestListKeysetPagingAllSorts(t *testing.T) {
	e := filestest.New(t, false)
	p := e.Proj
	sub := e.MustFolder(p, noID, "sub")
	fill := func(parent pgtype.UUID, prefix string) {
		for _, d := range []string{"Beta", "alpha", "Gamma"} {
			e.MustFolder(p, parent, prefix+d)
		}
		for i, n := range []string{"b.txt", "A.txt", "c.txt", "d.txt", "E.txt", "f.txt", "g.txt"} {
			path := "/" + prefix + n
			if parent.Valid {
				path = "/sub/" + prefix + n
			}
			e.MustUpload(p, path, strings.Repeat("x", 5+(i%3)*5)) // tied sizes
		}
	}
	fill(noID, "")
	fill(sub.ID, "s_")
	for _, parent := range []pgtype.UUID{noID, sub.ID} {
		for _, sortBy := range []string{"name", "size", "modified", ""} {
			for _, desc := range []bool{false, true} {
				base := files.ListParams{ProjectID: p.ID, ParentID: parent, SortBy: sortBy, Desc: desc}
				full := base
				full.Limit = 500
				all, err := e.Svc.List(ctx, full)
				if err != nil || all.NextCursor != "" {
					t.Fatal(err, all.NextCursor)
				}
				var got []string
				cur := ""
				for pages := 0; pages < 20; pages++ {
					q := base
					q.Limit, q.Cursor = 3, cur
					l, err := e.Svc.List(ctx, q)
					if err != nil {
						t.Fatal(err)
					}
					for _, it := range l.Items {
						got = append(got, it.Name)
					}
					if cur = l.NextCursor; cur == "" {
						break
					}
				}
				var want []string
				seenFile := false
				for _, it := range all.Items {
					want = append(want, it.Name)
					if it.Kind == "dir" && seenFile {
						t.Fatalf("%v %q desc=%v: folder after file", parent.Valid, sortBy, desc)
					}
					seenFile = seenFile || it.Kind != "dir"
				}
				if strings.Join(got, ",") != strings.Join(want, ",") || len(want) < 10 {
					t.Fatalf("parent=%v sort=%q desc=%v\n got  %v\n want %v", parent.Valid, sortBy, desc, got, want)
				}
			}
		}
	}
	// A cursor from another sort (or garbage) restarts at the first page.
	l, _ := e.Svc.List(ctx, files.ListParams{ProjectID: p.ID, Limit: 3})
	other, _ := e.Svc.List(ctx, files.ListParams{ProjectID: p.ID, Limit: 3, SortBy: "size", Cursor: l.NextCursor})
	first, _ := e.Svc.List(ctx, files.ListParams{ProjectID: p.ID, Limit: 3, SortBy: "size"})
	if other.Items[0].ID != first.Items[0].ID {
		t.Fatal("foreign cursor must restart")
	}
}
