// SPDX-License-Identifier: AGPL-3.0-only

// Package reconcile compares each project folder on disk with the file index
// and repairs the index (storage.md 4.1(d)): the filesystem is authoritative.
//
// Findings and repairs, each audited as a reconciler event
// (file.change.detected, source=reconciler, actor system):
//
//	on disk, not indexed         -> index it (protocol uploads the hooks missed)
//	indexed, gone from disk      -> remove the row (a folder removes its subtree)
//	gone at A, same inode at B   -> rename: keep the node id, update the path
//	size, mtime or inode changed -> update the row, reset sha256 and scan state
//	symlink / special file       -> never indexed; security.symlink.detected (critical)
//	non-portable name, NFD name, case collision -> name_issue flag
//
// Entries named .sftpgo-upload.* (SFTPGo temp files) are ignored.
package reconcile

import (
	"context"
	"io/fs"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/files/paths"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// Report counts what one project run found and repaired.
type Report struct {
	ProjectID string
	Scanned   int
	Created   int
	Updated   int
	Removed   int
	Moved     int
	Flagged   int
	Symlinks  int
	Errors    int
	Duration  time.Duration
}

// Drift is the number of index repairs made.
func (r Report) Drift() int { return r.Created + r.Updated + r.Removed + r.Moved }

// Reconciler repairs index drift.
type Reconciler struct {
	Files *files.Service
	Log   *slog.Logger
	// Throttle sleeps between entries to bound IO (default none).
	Throttle time.Duration
}

type entry struct {
	path  string
	name  string
	dir   bool
	size  int64
	mtime int64
	inode uint64
}

func (r *Reconciler) log() *slog.Logger {
	if r.Log != nil {
		return r.Log
	}
	return slog.Default()
}

// RunAll reconciles every project, one at a time, under a cluster-wide advisory
// lock so that two workers never run it concurrently. It returns the reports of
// the projects it processed (nil when another worker holds the lock).
func (r *Reconciler) RunAll(ctx context.Context) ([]Report, error) {
	tx, err := r.Files.DB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	locked, err := sqlc.New(tx).TryLockJob(ctx, "reconcile")
	if err != nil || !locked {
		return nil, err
	}
	projs, err := r.Files.ActiveProjects(ctx)
	if err != nil {
		return nil, err
	}
	var out []Report
	for _, p := range projs {
		rep, err := r.RunProject(ctx, p.ID)
		if err != nil {
			r.log().Error("reconcile: project failed", "project", p.IDString(), "err", err)
			continue
		}
		out = append(out, rep)
	}
	return out, nil
}

// RunProject reconciles one project.
func (r *Reconciler) RunProject(ctx context.Context, projectID pgtype.UUID) (Report, error) {
	return r.RunProjectAs(ctx, projectID, files.SystemActor("reconciler"))
}

// RunProjectAs reconciles one project as the given actor. With a Quiet actor the
// index is repaired without audit events (the SFTPGo hook already audited the
// operation that caused the drift).
func (r *Reconciler) RunProjectAs(ctx context.Context, projectID pgtype.UUID, a files.Actor) (Report, error) {
	start := time.Now()
	rep := Report{ProjectID: ids.String(projectID)}
	p, err := r.Files.GetProject(ctx, projectID)
	if err != nil {
		return rep, err
	}
	if err := r.Files.EnsureProjectDirs(p.Key); err != nil {
		return rep, err
	}
	disk, err := r.walk(ctx, p, a, &rep)
	if err != nil {
		return rep, err
	}
	rep.Scanned = len(disk)
	rows, err := r.Files.ProjectNodes(ctx, p.ID)
	if err != nil {
		return rep, err
	}

	// Phase 1: renames (same inode at a new path), shallowest first.
	indexed := map[string]files.Node{}
	for _, n := range rows {
		indexed[n.Path] = n
	}
	newByInode := map[uint64][]*entry{}
	for _, e := range disk {
		if _, ok := indexed[e.path]; !ok && e.inode != 0 {
			newByInode[e.inode] = append(newByInode[e.inode], e)
		}
	}
	var missing []files.Node
	for _, n := range rows {
		if _, ok := disk[n.Path]; !ok {
			missing = append(missing, n)
		}
	}
	sort.Slice(missing, func(i, j int) bool { return len(missing[i].Path) < len(missing[j].Path) })
	var movedFrom []string
	renamed := false
	for _, m := range missing {
		if r.skipUnder(movedFrom, m.Path) || m.FsInode.Int64 == 0 {
			continue
		}
		for _, cand := range newByInode[uint64(m.FsInode.Int64)] {
			if cand.dir != (m.Kind == "dir") || (!cand.dir && cand.size != m.SizeBytes.Int64) {
				continue
			}
			if _, taken := indexed[cand.path]; taken {
				continue
			}
			if _, err := r.Files.RelocateExternal(ctx, a, m.ID, cand.path); err != nil {
				r.log().Warn("reconcile: relocate failed", "path", cand.path, "err", err)
				rep.Errors++
				continue
			}
			rep.Moved++
			renamed = true
			if m.Kind == "dir" {
				movedFrom = append(movedFrom, m.Path)
			}
			cand.inode = 0 // consumed
			indexed[cand.path] = m
			break
		}
	}
	if renamed {
		if rows, err = r.Files.ProjectNodes(ctx, p.ID); err != nil {
			return rep, err
		}
		indexed = map[string]files.Node{}
		for _, n := range rows {
			indexed[n.Path] = n
		}
	}

	// Phase 2: new and drifted entries, shallowest first so parents exist.
	order := make([]*entry, 0, len(disk))
	for _, e := range disk {
		order = append(order, e)
	}
	sort.Slice(order, func(i, j int) bool { return order[i].path < order[j].path })
	sort.SliceStable(order, func(i, j int) bool { return strings.Count(order[i].path, "/") < strings.Count(order[j].path, "/") })
	for _, e := range order {
		if ctx.Err() != nil {
			return rep, ctx.Err()
		}
		if r.Throttle > 0 {
			time.Sleep(r.Throttle)
		}
		n, ok := indexed[e.path]
		if ok && (n.Kind == "dir") == e.dir && (e.dir || (n.SizeBytes.Int64 == e.size && n.FsInode.Int64 == int64(e.inode) &&
			files.SameMTime(n.FsMtime, e.mtime) && len(n.Sha256) > 0)) {
			continue
		}
		res, err := r.Files.IndexExternal(ctx, a, p.ID, e.path, files.ExternalOpts{})
		if err != nil {
			r.log().Warn("reconcile: index failed", "path", e.path, "err", err)
			rep.Errors++
			continue
		}
		switch res.Change {
		case files.ChangeCreated:
			rep.Created++
		case files.ChangeUpdated:
			rep.Updated++
		}
	}

	// Phase 3: rows whose entry is gone, shallowest first (a folder removes its subtree).
	sort.Slice(rows, func(i, j int) bool { return len(rows[i].Path) < len(rows[j].Path) })
	for _, n := range rows {
		if _, ok := disk[n.Path]; ok {
			continue
		}
		removed, err := r.Files.RemoveMissing(ctx, a, n.ID)
		if err != nil {
			r.log().Warn("reconcile: remove failed", "path", n.Path, "err", err)
			rep.Errors++
			continue
		}
		rep.Removed += removed
	}

	// Phase 4: name flags (non-portable, NFD, case collisions) on the repaired index.
	if err := r.flagNames(ctx, p, a, &rep); err != nil {
		return rep, err
	}
	if err := r.Files.RecomputeUsage(ctx, p.ID); err != nil {
		return rep, err
	}
	rep.Duration = time.Since(start)
	return rep, nil
}

func (r *Reconciler) skipUnder(prefixes []string, p string) bool {
	for _, d := range prefixes {
		if paths.IsWithin(p, d) {
			return true
		}
	}
	return false
}

// walk lists the live tree. Symlinks and special files are reported and skipped.
func (r *Reconciler) walk(ctx context.Context, p files.Project, a files.Actor, rep *Report) (map[string]*entry, error) {
	out := map[string]*entry{}
	var rec func(dir string) error
	rec = func(dir string) error {
		ents, err := r.Files.FS.ReadDir(files.LiveRel(p.Key, dir))
		if err != nil {
			return err
		}
		for _, d := range ents {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			name := d.Name()
			if strings.HasPrefix(name, ".sftpgo-upload.") {
				continue
			}
			full := paths.Join(dir, name)
			if !d.IsDir() && !d.Type().IsRegular() {
				rep.Symlinks++
				mode := d.Type()
				if err := r.Files.ReportSymlink(ctx, a, p, full, mode); err != nil {
					rep.Errors++
				}
				continue
			}
			if d.Type()&fs.ModeSymlink != 0 {
				continue
			}
			size, mt, ino, isDir, err := r.Files.FS.Stat(files.LiveRel(p.Key, full))
			if err != nil {
				rep.Errors++
				continue
			}
			// The path in the index is the raw on-disk path; it must be a valid
			// canonical path to be addressable. Names that fail only portability rules
			// are flagged, not skipped; paths too long or too deep are skipped.
			if len(full) > paths.MaxPathBytes || strings.Count(full, "/") > paths.MaxDepth {
				rep.Errors++
				continue
			}
			out[full] = &entry{path: full, name: name, dir: isDir, size: size, mtime: mt, inode: ino}
			if isDir {
				if err := rec(full); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := rec("/"); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *Reconciler) flagNames(ctx context.Context, p files.Project, a files.Actor, rep *Report) error {
	rows, err := r.Files.ProjectNodes(ctx, p.ID)
	if err != nil {
		return err
	}
	groups := map[string][]files.Node{} // parent path + fold key
	for _, n := range rows {
		parent, _ := paths.Split(n.Path)
		k := parent + "\x00" + paths.FoldKey(n.Name)
		groups[k] = append(groups[k], n)
	}
	collide := map[pgtype.UUID][]string{}
	for _, g := range groups {
		if len(g) < 2 {
			continue
		}
		for _, n := range g {
			var others []string
			for _, o := range g {
				if o.ID != n.ID {
					others = append(others, ids.String(o.ID))
				}
			}
			collide[n.ID] = others
		}
	}
	for _, n := range rows {
		want := paths.NameIssues(n.Name)
		var sib []string
		if others, ok := collide[n.ID]; ok {
			want, sib = "case_collision", others
		}
		if n.NameIssue.String == want {
			continue
		}
		if err := r.Files.FlagName(ctx, a, n.ID, want, sib); err != nil {
			rep.Errors++
			continue
		}
		if want != "" {
			rep.Flagged++
		}
	}
	return nil
}
