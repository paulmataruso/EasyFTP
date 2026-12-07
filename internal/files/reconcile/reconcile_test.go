// SPDX-License-Identifier: AGPL-3.0-only

package reconcile_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/files/filestest"
	"github.com/paulmataruso/easyftp/internal/files/reconcile"
)

var ctx = context.Background()
var noID pgtype.UUID

func write(t *testing.T, e *filestest.Env, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(e.Live(e.Proj, path)), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.Live(e.Proj, path), []byte(content), 0o640); err != nil {
		t.Fatal(err)
	}
}

func TestReconcilerRepairsIndexDrift(t *testing.T) {
	e := filestest.New(t, true)
	p := e.Proj
	r := &reconcile.Reconciler{Files: e.Svc}
	kept := e.MustUpload(p, "/kept.txt", "stays")
	gone := e.MustUpload(p, "/gone.txt", "vanishes")
	edit := e.MustUpload(p, "/edit.txt", "before")
	mvf := e.MustUpload(p, "/move-me.txt", "mover")
	dir := e.MustFolder(p, noID, "olddir")
	child := e.MustUpload(p, "/olddir/child.txt", "child")
	// a finished scan must be reset by drift
	if _, err := e.Svc.CompleteScan(ctx, edit.ID, "clean", edit.Sha256, "t", ""); err != nil {
		t.Fatal(err)
	}

	// out-of-band changes, as if made by SFTPGo or an operator
	write(t, e, "/proto/new.bin", "uploaded by sftp")      // new file in a new folder
	write(t, e, "/ignored/.sftpgo-upload.abc.tmp", "temp") // SFTPGo temp file
	if err := os.Remove(e.Live(p, "/gone.txt")); err != nil {
		t.Fatal(err)
	}
	write(t, e, "/edit.txt", "after, longer")
	if err := os.Rename(e.Live(p, "/move-me.txt"), e.Live(p, "/moved.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(e.Live(p, "/olddir"), e.Live(p, "/newdir")); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, e.Live(p, "/evil")); err != nil {
		t.Fatal(err)
	}
	write(t, e, "/Mixed.txt", "a")
	write(t, e, "/mixed.TXT", "b")
	write(t, e, "/con.txt", "reserved")
	write(t, e, "/café.txt", "nfd")

	rep, err := r.RunProject(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("report: %+v", rep)
	if rep.Drift() == 0 {
		t.Fatal("no drift reported")
	}
	if rep.Removed != 1 || rep.Moved != 2 || rep.Symlinks != 1 {
		t.Fatalf("removed/moved/symlinks: %+v", rep)
	}
	if rep.Updated != 1 {
		t.Fatalf("updated: %+v", rep)
	}
	// new entries: proto/, proto/new.bin, ignored/ (only its temp file is skipped), Mixed, mixed, con, cafe
	if rep.Created != 7 {
		t.Fatalf("created: %+v", rep)
	}
	get := func(path string) files.Node {
		n, err := e.Svc.GetByPath(ctx, p.ID, path)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		return n
	}
	if n := get("/moved.txt"); n.ID != mvf.ID {
		t.Fatal("file rename did not keep the node id")
	}
	if n := get("/newdir"); n.ID != dir.ID {
		t.Fatal("dir rename did not keep the node id")
	}
	if n := get("/newdir/child.txt"); n.ID != child.ID || n.ParentID != dir.ID {
		t.Fatal("child of renamed dir lost identity")
	}
	if n := get("/edit.txt"); n.ID != edit.ID || n.SizeBytes.Int64 != int64(len("after, longer")) || n.ScanStatus != "pending" || n.ModifiedVia.String != "reconciler" {
		t.Fatalf("drifted node %+v", n)
	}
	if n := get("/kept.txt"); n.ID != kept.ID {
		t.Fatal("untouched node changed")
	}
	if _, err := e.Svc.GetByPath(ctx, p.ID, "/gone.txt"); files.Code(err) != files.CodeNotFound {
		t.Fatal("missing file still indexed", gone.ID)
	}
	if n := get("/proto/new.bin"); n.CreatedVia.String != "reconciler" || n.ScanStatus != "pending" || len(n.Sha256) != 32 {
		t.Fatalf("new node %+v", n)
	}
	if _, err := e.Svc.GetByPath(ctx, p.ID, "/evil"); err == nil {
		t.Fatal("symlink indexed")
	}
	if _, err := e.Svc.GetByPath(ctx, p.ID, "/ignored/.sftpgo-upload.abc.tmp"); err == nil {
		t.Fatal("temp upload indexed")
	}
	if get("/con.txt").NameIssue.String != "windows_reserved" {
		t.Fatal("reserved name not flagged")
	}
	if get("/Mixed.txt").NameIssue.String != "case_collision" || get("/mixed.TXT").NameIssue.String != "case_collision" {
		t.Fatal("case collision not flagged")
	}
	if n := get("/café.txt"); n.NameIssue.String != "case_collision" && n.NameIssue.String != "not_nfc" {
		t.Fatalf("NFD name issue %q", n.NameIssue.String)
	}
	if e.Events(p, "security.symlink.detected") != 1 {
		t.Fatal(e.EventTypes(p))
	}
	// every repair is a reconciler audit event (actor system, source reconciler)
	var n int
	if err := e.Pool.QueryRow(ctx, `SELECT count(*) FROM audit.events WHERE project_id = $1::uuid AND source = 'reconciler' AND actor_type = 'system'
		AND event_type IN ('file.change.detected','security.symlink.detected','folder.created')`, p.IDString()).Scan(&n); err != nil || n < rep.Drift() {
		t.Fatalf("reconciler audit events %d < drift %d (%v)", n, rep.Drift(), err)
	}
	usage, _ := e.Q.GetUsage(ctx, p.ID)
	if usage.LiveFiles != 9 { // kept, edit, moved, child, new.bin, Mixed, mixed, con, cafe
		t.Fatalf("usage %+v", usage)
	}

	// A second run finds nothing: the repair is complete and idempotent.
	rep2, err := r.RunProject(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rep2.Drift() != 0 || rep2.Flagged != 0 {
		t.Fatalf("second run still found drift: %+v", rep2)
	}
}

func TestReconcilerIndexesDirectoryTreeAndRunAllLocks(t *testing.T) {
	e := filestest.New(t, false)
	p := e.Proj
	write(t, e, "/a/b/c/d.txt", "deep")
	r := &reconcile.Reconciler{Files: e.Svc, Throttle: time.Millisecond}
	reps, err := r.RunAll(ctx)
	if err != nil || len(reps) != 1 || reps[0].Created != 4 {
		t.Fatalf("%+v %v", reps, err)
	}
	d, err := e.Svc.GetByPath(ctx, p.ID, "/a/b/c/d.txt")
	if err != nil || d.ScanStatus != "skipped" {
		t.Fatalf("%+v %v", d, err)
	}
	crumbs, _ := e.Svc.Breadcrumbs(ctx, d)
	if len(crumbs) != 3 {
		t.Fatalf("breadcrumbs %d", len(crumbs))
	}
	// a second worker holding the singleton lock makes RunAll a no-op
	tx, _ := e.Pool.Begin(ctx)
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('reconcile', 1))"); err != nil {
		t.Fatal(err)
	}
	write(t, e, "/late.txt", "x")
	if reps, err := r.RunAll(ctx); err != nil || len(reps) != 0 {
		t.Fatalf("ran despite lock: %+v %v", reps, err)
	}
}

func TestReconcilerRecoversCrashWindow(t *testing.T) {
	// A crash after the filesystem rename but before the commit leaves disk ahead of the
	// index (a web rename whose transaction never committed). The reconciler detects the
	// rename by inode and keeps the node id.
	e := filestest.New(t, false)
	p := e.Proj
	f := e.MustUpload(p, "/before.txt", "payload")
	if err := os.Rename(e.Live(p, "/before.txt"), e.Live(p, "/after.txt")); err != nil {
		t.Fatal(err)
	}
	r := &reconcile.Reconciler{Files: e.Svc}
	rep, err := r.RunProject(ctx, p.ID)
	if err != nil || rep.Moved != 1 || rep.Created != 0 || rep.Removed != 0 {
		t.Fatalf("%+v %v", rep, err)
	}
	if n, err := e.Svc.GetByPath(ctx, p.ID, "/after.txt"); err != nil || n.ID != f.ID {
		t.Fatal(err)
	}
}
