// SPDX-License-Identifier: AGPL-3.0-only

package files

import (
	"bytes"
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/files/paths"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// IngestParams describes a finished upload waiting in staging/.
type IngestParams struct {
	ProjectID   pgtype.UUID
	Path        string // destination project path including the file name
	StagingFile string // relative to DATA_ROOT/staging, or absolute inside it
	Actor       Actor
	Conflict    Conflict // fail (default), replace, keep_both, skip
	TransferID  string   // required: file.upload.completed carries the transfer id
	// OnIngested, when set, runs inside the operation's transaction after the index and
	// audit writes, with the result. Its error aborts the operation.
	OnIngested func(ctx context.Context, tx pgx.Tx, r IngestResult) error
}

// IngestResult describes what happened to the upload.
type IngestResult struct {
	Node      Node
	Created   bool
	Replaced  bool // the previous content became a version
	VersionID pgtype.UUID
	Unchanged bool // ReplaceFromStaging: the staged bytes equal the current content
}

func (s *Service) uploadEvent(c *txc, p Project, n Node, info FileInfo, transfer string) *audit.Event {
	ev := c.nodeEvent(p, n, "upload.completed")
	ev.TransferID = transfer
	ev.Metadata = map[string]any{"bytes": info.Size, "checksum_sha256": hexSHA(info.SHA256), "mime_type": info.Mime}
	return ev
}

// IngestFromStaging finishes an upload: hashes the staged file, then in one
// transaction either renames it atomically into place (new file, or keep_both)
// or replaces the existing file (the previous content becomes a version, the
// node id is kept), and records index row, version, scan state (pending when
// ClamAV is on, else skipped) and the audit event. conflict skip returns a
// *Error with Code skipped and leaves the staging file untouched; fail returns
// name_conflict. If the index/audit write fails the staging file is put back.
func (s *Service) IngestFromStaging(ctx context.Context, p IngestParams) (IngestResult, error) {
	var res IngestResult
	if p.TransferID == "" || !ids.Valid(p.TransferID) {
		return res, errf(CodeInvalidRequest, "transfer_id is required")
	}
	cp, err := paths.Clean(p.Path)
	if err != nil {
		return res, err
	}
	parentPath, name := paths.Split(cp)
	if name == "" {
		return res, errf(CodeNameInvalid, "empty file name")
	}
	srel, err := s.FS.StagingRel(p.StagingFile)
	if err != nil {
		return res, err
	}
	info, err := s.FS.Inspect(srel) // hash outside the transaction and the lock
	if err != nil {
		return res, err
	}
	err = s.run(ctx, p.Actor, func(c *txc) error {
		pr, err := c.project(p.ProjectID)
		if err != nil {
			return err
		}
		if err := c.lockProjects(pr.Key); err != nil {
			return err
		}
		var parentID pgtype.UUID
		if parentPath != "/" {
			par, err := c.q.GetNodeByPath(c.ctx, sqlc.GetNodeByPathParams{ProjectID: pr.ID, Path: parentPath})
			if err != nil || par.Kind != "dir" {
				return &Error{Code: CodeNotFound, Msg: "destination folder"}
			}
			parentID = par.ID
		}
		// A file that appeared on disk but is not indexed yet (protocol upload) is indexed first.
		if ex, disk, err := c.taken(pr, parentID, parentPath, name, pgtype.UUID{}); err != nil {
			return err
		} else if ex == nil && disk {
			if _, _, err := c.indexPath(pr, paths.Join(parentPath, name), nil); err != nil {
				return err
			}
		}
		mode := p.Conflict
		if mode == "" {
			mode = ConflictFail
		}
		r, err := c.resolveName(pr, parentID, parentPath, name, "file", mode, pgtype.UUID{}, func(i int) string { return paths.KeepBothName(name, i) })
		if err != nil {
			return err
		}
		if r.Skip {
			return &Error{Code: CodeSkipped, Msg: "conflict policy skip"}
		}
		if r.Replace != nil {
			n, ver, err := c.replaceContent(replaceArgs{P: pr, Node: *r.Replace, SrcRel: srel, Move: true, Info: *info, EmitCreated: true})
			if err != nil {
				return err
			}
			res = IngestResult{Node: n, Replaced: ver != nil}
			if ver != nil {
				res.VersionID = ver.ID
			}
		} else {
			full := paths.Join(parentPath, r.Name)
			if err := c.fsRename(srel, liveRel(pr.Key, full), true); err != nil {
				return err
			}
			size, mt, ino, _, err := c.s.FS.Stat(liveRel(pr.Key, full))
			if err != nil {
				return err
			}
			n, err := c.insertFile(pr, parentID, r.Name, full, FileInfo{Size: size, MTime: mt, Inode: ino, SHA256: info.SHA256, Mime: info.Mime})
			if err != nil {
				return err
			}
			if err := c.usageDelta(pr.ID, size, 1, 0, 0, 0); err != nil {
				return err
			}
			res = IngestResult{Node: n, Created: true}
		}
		if err := c.emit(s.uploadEvent(c, pr, res.Node, *info, p.TransferID)); err != nil {
			return err
		}
		if u := c.a.uuid(); u.Valid {
			_ = c.q.UpsertRecent(c.ctx, sqlc.UpsertRecentParams{UserID: u, NodeID: res.Node.ID, Action: txt("upload")})
		}
		if p.OnIngested != nil {
			return p.OnIngested(c.ctx, c.tx, res)
		}
		return nil
	})
	return res, err
}

// ReplaceFromStaging replaces the content of one file, identified by node id (so a
// concurrent rename or move is followed), with a staged file: the previous content
// becomes a version, exactly like an upload with conflict replace. Staged bytes equal
// to the current content change nothing (Unchanged), which makes replays harmless.
// p.ProjectID, p.Path and p.Conflict are ignored.
func (s *Service) ReplaceFromStaging(ctx context.Context, nodeID pgtype.UUID, p IngestParams) (IngestResult, error) {
	var res IngestResult
	if p.TransferID == "" || !ids.Valid(p.TransferID) {
		return res, errf(CodeInvalidRequest, "transfer_id is required")
	}
	srel, err := s.FS.StagingRel(p.StagingFile)
	if err != nil {
		return res, err
	}
	info, err := s.FS.Inspect(srel)
	if err != nil {
		return res, err
	}
	err = s.run(ctx, p.Actor, func(c *txc) error {
		n0, err := c.q.GetNode(c.ctx, nodeID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err // not a missing file: the caller may retry
		}
		if err != nil || n0.Kind != "file" {
			return &Error{Code: CodeNotFound, Msg: "file"}
		}
		pr, err := c.project(n0.ProjectID)
		if err != nil {
			return err
		}
		if err := c.lockProjects(pr.Key); err != nil {
			return err
		}
		n, err := c.q.GetNode(c.ctx, nodeID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err != nil || n.ProjectID != n0.ProjectID {
			return &Error{Code: CodeNotFound, Msg: "file"}
		}
		if bytes.Equal(n.Sha256, info.SHA256) {
			res = IngestResult{Node: n, Unchanged: true}
		} else {
			m, ver, err := c.replaceContent(replaceArgs{P: pr, Node: n, SrcRel: srel, Move: true, Info: *info, EmitCreated: true})
			if err != nil {
				return err
			}
			res = IngestResult{Node: m, Replaced: ver != nil}
			if ver != nil {
				res.VersionID = ver.ID
			}
			if err := c.emit(s.uploadEvent(c, pr, m, *info, p.TransferID)); err != nil {
				return err
			}
			if u := c.a.uuid(); u.Valid {
				_ = c.q.UpsertRecent(c.ctx, sqlc.UpsertRecentParams{UserID: u, NodeID: m.ID, Action: txt("upload")})
			}
		}
		if p.OnIngested != nil {
			return p.OnIngested(c.ctx, c.tx, res)
		}
		return nil
	})
	return res, err
}

func (c *txc) insertFile(p Project, parentID pgtype.UUID, name, full string, info FileInfo) (Node, error) {
	scan := c.set.scanInitial()
	var next pgtype.Timestamptz
	return c.q.InsertNode(c.ctx, sqlc.InsertNodeParams{ID: nodeID(), ProjectID: p.ID, ParentID: parentID, Kind: "file", Name: name,
		NameFold: paths.FoldKey(name), Path: full, SizeBytes: i8(info.Size), FsMtime: nsTime(info.MTime), FsInode: i8(int64(info.Inode)),
		Sha256: info.SHA256, MimeType: txt(info.Mime), NameIssue: txt(paths.NameIssues(name)), ScanStatus: scan, ScanNextAt: next,
		VersionNo: 1, CreatedAt: tsNow(c.s.Now()), CreatedBy: c.a.uuid(), CreatedVia: c.a.via()})
}

// ---- external (protocol / out-of-band) changes ----------------------------------------------------------

// Change kinds reported by IndexExternal.
const (
	ChangeCreated   = "created"
	ChangeUpdated   = "updated"
	ChangeUnchanged = "unchanged"
)

// ExternalResult is the outcome of IndexExternal.
type ExternalResult struct {
	Node   Node
	Change string
}

// ExternalOpts tunes IndexExternal.
type ExternalOpts struct {
	// TransferID marks a protocol upload completion (SFTPGo hook): the audit event is
	// file.upload.completed with this transfer id. Empty means a reconciler/out-of-band
	// observation: the event is file.change.detected and the actor must be a system actor.
	TransferID string
}

// IndexExternal brings the index in line with a file or folder that appeared or
// changed directly on disk (SFTPGo uploads, restored backups): idempotent upsert
// by (project, path) with an inode/size/mtime check, so replaying a hook payload
// converges. The previous node id is kept on overwrite; when a version of the
// previous content exists (PreserveVersion) version_no is bumped. Missing parent
// folders are indexed too.
func (s *Service) IndexExternal(ctx context.Context, a Actor, projectID pgtype.UUID, path string, o ExternalOpts) (ExternalResult, error) {
	cp, err := paths.CleanRaw(path)
	if err != nil || cp == "/" {
		if err == nil {
			err = errf(CodeInvalidRequest, "path is the project root")
		}
		return ExternalResult{}, err
	}
	if o.TransferID == "" && !a.Quiet {
		a.Type = audit.ActorSystem
		a.UserID, a.Username, a.Role = "", "", ""
		if a.Source == "" || a.Source == "api" || a.Source == "web" {
			a.Source = "reconciler"
		}
	} else if o.TransferID != "" && !ids.Valid(o.TransferID) {
		return ExternalResult{}, errf(CodeInvalidRequest, "bad transfer_id")
	}
	var out ExternalResult
	err = s.run(ctx, a, func(c *txc) error {
		p, err := c.project(projectID)
		if err != nil {
			return err
		}
		if err := c.lockProjects(p.Key); err != nil {
			return err
		}
		n, change, err := c.indexPath(p, cp, &o)
		if err != nil {
			return err
		}
		out = ExternalResult{Node: n, Change: change}
		return nil
	})
	return out, err
}

// indexPath upserts the row of one on-disk entry. With o != nil it emits the audit
// event for created/updated; with o == nil it stays silent (inline use by ingest).
func (c *txc) indexPath(p Project, cp string, o *ExternalOpts) (Node, string, error) {
	rel := liveRel(p.Key, cp)
	size, mt, ino, isDir, err := c.s.FS.Stat(rel)
	if err != nil {
		return Node{}, "", err
	}
	parentPath, name := paths.Split(cp)
	var parentID pgtype.UUID
	if parentPath != "/" {
		if parentID, err = c.ensureDirChain(p, parentPath); err != nil {
			return Node{}, "", err
		}
	}
	existing, err := c.q.GetNodeByPath(c.ctx, sqlc.GetNodeByPathParams{ProjectID: p.ID, Path: cp})
	haveRow := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Node{}, "", err
	}
	if haveRow && (existing.Kind == "dir") != isDir { // type changed on disk
		if existing.Kind == "dir" {
			if err := c.q.DeleteSubtreeRows(c.ctx, sqlc.DeleteSubtreeRowsParams{ProjectID: p.ID, Pattern: subtreeLike(cp)}); err != nil {
				return Node{}, "", err
			}
		}
		if err := c.q.DeleteNodeRow(c.ctx, existing.ID); err != nil {
			return Node{}, "", err
		}
		haveRow = false
	}
	if isDir {
		if haveRow {
			return existing, ChangeUnchanged, nil
		}
		n, err := c.insertDir(p, parentID, name, cp, mt, ino)
		if err != nil {
			return Node{}, "", err
		}
		if o != nil {
			if err := c.emit(c.externalEvent(p, n, "", true, nil)); err != nil {
				return Node{}, "", err
			}
		}
		return n, ChangeCreated, nil
	}
	if haveRow && existing.FsInode.Int64 == int64(ino) && existing.SizeBytes.Int64 == size && existing.FsMtime.Valid &&
		SameMTime(existing.FsMtime, mt) && len(existing.Sha256) > 0 {
		return existing, ChangeUnchanged, nil
	}
	info, err := c.s.FS.Inspect(rel)
	if err != nil {
		return Node{}, "", err
	}
	if !haveRow {
		n, err := c.insertFile(p, parentID, name, cp, *info)
		if err != nil {
			return Node{}, "", err
		}
		if err := c.usageDelta(p.ID, info.Size, 1, 0, 0, 0); err != nil {
			return Node{}, "", err
		}
		if o != nil {
			if err := c.emit(c.externalEvent(p, n, o.TransferID, true, nil)); err != nil {
				return Node{}, "", err
			}
		}
		return n, ChangeCreated, nil
	}
	next := existing.VersionNo
	if vs, err := c.q.ListNodeVersions(c.ctx, existing.ID); err == nil && len(vs) > 0 && vs[0].VersionNumber == existing.VersionNo {
		next++
	}
	n, err := c.q.UpdateNodeContent(c.ctx, sqlc.UpdateNodeContentParams{ID: existing.ID, SizeBytes: i8(info.Size), FsMtime: nsTime(info.MTime),
		FsInode: i8(int64(info.Inode)), Sha256: info.SHA256, MimeType: txt(info.Mime), ScanStatus: c.set.scanInitial(), VersionNo: next,
		ModifiedBy: c.a.uuid(), ModifiedVia: c.a.via()})
	if err != nil {
		return Node{}, "", err
	}
	if err := c.usageDelta(p.ID, info.Size-existing.SizeBytes.Int64, 0, 0, 0, 0); err != nil {
		return Node{}, "", err
	}
	if o != nil {
		prev := map[string]any{"size": existing.SizeBytes.Int64, "inode": existing.FsInode.Int64}
		if err := c.emit(c.externalEvent(p, n, o.TransferID, false, prev)); err != nil {
			return Node{}, "", err
		}
	}
	return n, ChangeUpdated, nil
}

// externalEvent is file.upload.completed (with a transfer id) or file.change.detected.
func (c *txc) externalEvent(p Project, n Node, transfer string, created bool, prev map[string]any) *audit.Event {
	var ev *audit.Event
	if transfer != "" && n.Kind == "file" {
		ev = c.nodeEvent(p, n, "upload.completed")
		ev.TransferID = transfer
		ev.Metadata = map[string]any{"bytes": n.SizeBytes.Int64, "checksum_sha256": hexSHA(n.Sha256), "mime_type": n.MimeType.String}
		return ev
	}
	if transfer != "" { // folder created through a protocol
		return c.nodeEvent(p, n, "created")
	}
	ev = c.newEvent(p, "file.change.detected")
	ev.ObjectType, ev.ObjectID, ev.ObjectName, ev.ObjectPath = objType(n.Kind), ids.String(n.ID), n.Name, n.Path
	ev.Severity = audit.SevWarning
	ev.PreviousValue = prev
	kind := "modified"
	if created {
		kind = "new_entry"
	}
	ev.NewValue = map[string]any{"change": kind, "size": n.SizeBytes.Int64}
	return ev
}

// RemoveMissing drops index rows whose path no longer exists on disk (reconciler).
// It re-checks the filesystem under the project lock and does nothing when the
// entry reappeared. It returns the number of rows removed (a folder counts its subtree).
func (s *Service) RemoveMissing(ctx context.Context, a Actor, nodeID pgtype.UUID) (int, error) {
	removed := 0
	err := s.run(ctx, a, func(c *txc) error {
		n0, err := c.q.GetNode(c.ctx, nodeID)
		if err != nil {
			return nil // already gone
		}
		p, err := c.project(n0.ProjectID)
		if err != nil {
			return err
		}
		if err := c.lockProjects(p.Key); err != nil {
			return err
		}
		n, err := c.q.GetNode(c.ctx, nodeID)
		if err != nil {
			return nil
		}
		if ok, err := c.s.FS.Exists(liveRel(p.Key, n.Path)); err != nil || ok {
			return err
		}
		removed = 1
		if n.Kind == "dir" {
			kids, err := c.q.ListSubtree(c.ctx, sqlc.ListSubtreeParams{ProjectID: p.ID, Pattern: subtreeLike(n.Path)})
			if err != nil {
				return err
			}
			removed += len(kids)
			if err := c.q.DeleteSubtreeRows(c.ctx, sqlc.DeleteSubtreeRowsParams{ProjectID: p.ID, Pattern: subtreeLike(n.Path)}); err != nil {
				return err
			}
		}
		if err := c.q.DeleteNodeRow(c.ctx, n.ID); err != nil {
			return err
		}
		if err := c.recomputeUsage(p.ID); err != nil {
			return err
		}
		ev := c.newEvent(p, "file.change.detected")
		ev.ObjectType, ev.ObjectID, ev.ObjectName, ev.ObjectPath = objType(n.Kind), ids.String(n.ID), n.Name, n.Path
		ev.Severity = audit.SevWarning
		ev.NewValue = map[string]any{"change": "missing"}
		ev.Metadata = map[string]any{"items": removed}
		return c.emit(ev)
	})
	return removed, err
}

// RelocateExternal records a rename or move detected on disk (same inode at a new
// path): the node id is kept and only the index changes (reconciler).
func (s *Service) RelocateExternal(ctx context.Context, a Actor, nodeID pgtype.UUID, newPath string) (Node, error) {
	cp, err := paths.CleanRaw(newPath)
	if err != nil {
		return Node{}, err
	}
	var out Node
	err = s.run(ctx, a, func(c *txc) error {
		n0, err := c.q.GetNode(c.ctx, nodeID)
		if err != nil {
			return &Error{Code: CodeNotFound, Msg: "node"}
		}
		p, err := c.project(n0.ProjectID)
		if err != nil {
			return err
		}
		if err := c.lockProjects(p.Key); err != nil {
			return err
		}
		n, err := c.q.GetNode(c.ctx, nodeID)
		if err != nil {
			return &Error{Code: CodeNotFound, Msg: "node"}
		}
		if _, err := c.q.GetNodeByPath(c.ctx, sqlc.GetNodeByPathParams{ProjectID: p.ID, Path: cp}); err == nil {
			return &Error{Code: CodeNameConflict, Msg: cp}
		}
		parentPath, name := paths.Split(cp)
		var parentID pgtype.UUID
		if parentPath != "/" {
			if parentID, err = c.ensureDirChain(p, parentPath); err != nil {
				return err
			}
		}
		m, err := c.q.RelocateNode(c.ctx, sqlc.RelocateNodeParams{ID: n.ID, ProjectID: p.ID, ParentID: parentID, Name: name,
			NameFold: paths.FoldKey(name), Path: cp, NameIssue: txt(paths.NameIssues(name)), ModifiedBy: pgtype.UUID{}, ModifiedVia: c.a.via()})
		if err != nil {
			return err
		}
		if n.Kind == "dir" {
			if err := c.q.RewriteSubtree(c.ctx, sqlc.RewriteSubtreeParams{OldProjectID: p.ID, NewProjectID: p.ID,
				OldPrefix: n.Path, NewPrefix: cp, OldLike: subtreeLike(n.Path)}); err != nil {
				return err
			}
		}
		out = m
		ev := c.newEvent(p, "file.change.detected")
		ev.ObjectType, ev.ObjectID, ev.ObjectName, ev.ObjectPath = objType(n.Kind), ids.String(n.ID), name, cp
		ev.Severity = audit.SevWarning
		ev.PreviousValue = map[string]any{"path": n.Path}
		ev.NewValue = map[string]any{"change": "renamed", "path": cp}
		return c.emit(ev)
	})
	return out, err
}

// SetNameIssue flags (or clears) a non-portable name on a node (reconciler).
func (s *Service) SetNameIssue(ctx context.Context, nodeID pgtype.UUID, issue string) error {
	return sqlc.New(s.DB).SetNodeNameIssue(ctx, sqlc.SetNodeNameIssueParams{ID: nodeID, NameIssue: txt(issue)})
}
