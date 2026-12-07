// SPDX-License-Identifier: AGPL-3.0-only

package files

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/files/paths"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// ItemResult is the outcome for one item of a bulk operation.
type ItemResult struct {
	ID          pgtype.UUID
	Status      string // ok | skipped | failed
	Code        string // problem code for failed or skipped items
	Err         error
	Node        *Node
	TrashItemID pgtype.UUID
}

// BulkResult carries the correlation id shared by the audit events of the batch.
type BulkResult struct {
	CorrelationID string
	Results       []ItemResult
}

func failed(id pgtype.UUID, err error) ItemResult {
	return ItemResult{ID: id, Status: "failed", Code: Code(err), Err: err}
}

func (c *txc) usageDelta(p pgtype.UUID, liveBytes, liveFiles, trashBytes, versionsBytes, quarBytes int64) error {
	return c.q.AdjustUsage(c.ctx, sqlc.AdjustUsageParams{ProjectID: p, LiveBytes: liveBytes, LiveFiles: liveFiles,
		TrashBytes: trashBytes, VersionsBytes: versionsBytes, QuarantineBytes: quarBytes})
}

// fsDo runs a filesystem step and registers its undo.
func (c *txc) fsRename(src, dst string, noReplace bool) error {
	var err error
	if noReplace {
		err = c.s.FS.RenameNoReplace(src, dst)
	} else {
		err = c.s.FS.Rename(src, dst)
	}
	if err != nil {
		return err
	}
	c.onUndo(func() {
		if e := c.s.FS.Rename(dst, src); e != nil {
			c.s.Log.Error("files: undo rename failed (reconciler will repair)", "from", dst, "to", src, "err", e)
		}
	})
	return nil
}

// ---- CreateFolder -------------------------------------------------------------

// CreateFolder creates a folder called name under parentID (invalid = root).
func (s *Service) CreateFolder(ctx context.Context, a Actor, projectID, parentID pgtype.UUID, name string) (Node, error) {
	nm, err := paths.ValidateName(name)
	if err != nil {
		return Node{}, err
	}
	var out Node
	err = s.run(ctx, a, func(c *txc) error {
		p, err := c.project(projectID)
		if err != nil {
			return err
		}
		if err := c.lockProjects(p.Key); err != nil {
			return err
		}
		parentPath, _, err := c.parentOf(p, parentID)
		if err != nil {
			return err
		}
		if ex, disk, err := c.taken(p, parentID, parentPath, nm, pgtype.UUID{}); err != nil {
			return err
		} else if ex != nil || disk {
			return &Error{Code: CodeNameConflict, Msg: nm}
		}
		full := paths.Join(parentPath, nm)
		rel := liveRel(p.Key, full)
		if err := c.s.FS.Mkdir(rel); err != nil {
			return err
		}
		c.onUndo(func() { _ = c.s.FS.Remove(rel) })
		_, mt, ino, _, err := c.s.FS.Stat(rel)
		if err != nil {
			return err
		}
		n, err := c.insertDir(p, parentID, nm, full, mt, ino)
		if err != nil {
			return err
		}
		out = n
		return c.emit(c.nodeEvent(p, n, "created"))
	})
	return out, err
}

func (c *txc) insertDir(p Project, parentID pgtype.UUID, name, full string, mtNS int64, ino uint64) (Node, error) {
	return c.q.InsertNode(c.ctx, sqlc.InsertNodeParams{ID: nodeID(), ProjectID: p.ID, ParentID: parentID, Kind: "dir", Name: name,
		NameFold: paths.FoldKey(name), Path: full, FsMtime: nsTime(mtNS), FsInode: i8(int64(ino)), NameIssue: txt(paths.NameIssues(name)),
		ScanStatus: "skipped", VersionNo: 1, CreatedAt: tsNow(c.s.Now()), CreatedBy: c.a.uuid(), CreatedVia: c.a.via()})
}

// ---- relocate (rename / move) -----------------------------------------------------

// relocate renames or moves n (and its subtree) to parentID/newName of project dst.
func (c *txc) relocate(src, dst Project, n Node, parentID pgtype.UUID, parentPath, newName string) (Node, error) {
	newPath := paths.Join(parentPath, newName)
	oldRel, newRel := liveRel(src.Key, n.Path), liveRel(dst.Key, newPath)
	if err := c.fsRename(oldRel, newRel, true); err != nil {
		return Node{}, err
	}
	oldPath := n.Path
	m, err := c.q.RelocateNode(c.ctx, sqlc.RelocateNodeParams{ID: n.ID, ProjectID: dst.ID, ParentID: parentID, Name: newName,
		NameFold: paths.FoldKey(newName), Path: newPath, NameIssue: txt(paths.NameIssues(newName)), ModifiedBy: c.a.uuid(), ModifiedVia: c.a.via()})
	if err != nil {
		return Node{}, err
	}
	if n.Kind == "dir" {
		if err := c.q.RewriteSubtree(c.ctx, sqlc.RewriteSubtreeParams{OldProjectID: src.ID, NewProjectID: dst.ID,
			OldPrefix: oldPath, NewPrefix: newPath, OldLike: subtreeLike(oldPath)}); err != nil {
			return Node{}, err
		}
	}
	return m, nil
}

// Rename renames a node within its folder. A case-only change is allowed; any
// other collision (case-insensitive, after NFC) is name_conflict.
func (s *Service) Rename(ctx context.Context, a Actor, id pgtype.UUID, newName string) (Node, error) {
	nm, err := paths.ValidateName(newName)
	if err != nil {
		return Node{}, err
	}
	var out Node
	err = s.run(ctx, a, func(c *txc) error {
		n0, err := c.q.GetNode(c.ctx, id)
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
		n, err := c.q.GetNode(c.ctx, id)
		if err != nil {
			return &Error{Code: CodeNotFound, Msg: "node"}
		}
		parentPath, _ := paths.Split(n.Path)
		if nm == n.Name {
			out = n
			return nil
		}
		ex, disk, err := c.taken(p, n.ParentID, parentPath, nm, n.ID)
		if err != nil {
			return err
		}
		if ex != nil || (disk && paths.FoldKey(nm) != paths.FoldKey(n.Name)) {
			return &Error{Code: CodeNameConflict, Msg: nm}
		}
		m, err := c.relocate(p, p, n, n.ParentID, parentPath, nm)
		if err != nil {
			return err
		}
		out = m
		ev := c.nodeEvent(p, n, "renamed")
		ev.TargetPath = m.Path
		ev.PreviousValue, ev.NewValue = map[string]any{"name": n.Name}, map[string]any{"name": m.Name}
		return c.emit(ev)
	})
	return out, err
}

// ---- move / copy ---------------------------------------------------------------------

// MoveRequest moves nodes into a destination folder. DestProjectID invalid means
// "each node's own project". DestFolderID invalid means the destination project root.
type MoveRequest struct {
	NodeIDs       []pgtype.UUID
	DestProjectID pgtype.UUID
	DestFolderID  pgtype.UUID
	Conflict      Conflict
}

func newCorrelation(a *Actor) string {
	if a.CorrelationID == "" {
		a.CorrelationID = ids.New()
	}
	return a.CorrelationID
}

// Move moves nodes (same project or cross-project), one transaction per item, and
// returns per-item results. Authorisation (rename/delete at the source, create at
// the destination) is the caller's. A cross-project move audits one event on each
// project. Conflict replace turns the destination file into a version.
func (s *Service) Move(ctx context.Context, a Actor, req MoveRequest) BulkResult {
	res := BulkResult{CorrelationID: newCorrelation(&a)}
	for _, id := range req.NodeIDs {
		var item ItemResult
		err := s.run(ctx, a, func(c *txc) error {
			var err error
			item, err = c.moveOne(id, req)
			return err
		})
		if err != nil {
			item = failed(id, err)
		}
		res.Results = append(res.Results, item)
	}
	return res
}

func (c *txc) moveOne(id pgtype.UUID, req MoveRequest) (ItemResult, error) {
	n0, err := c.q.GetNode(c.ctx, id)
	if err != nil {
		return ItemResult{}, &Error{Code: CodeNotFound, Msg: "node"}
	}
	src, err := c.project(n0.ProjectID)
	if err != nil {
		return ItemResult{}, err
	}
	dst := src
	if req.DestProjectID.Valid && req.DestProjectID != n0.ProjectID {
		if dst, err = c.project(req.DestProjectID); err != nil {
			return ItemResult{}, err
		}
	}
	if err := c.lockProjects(src.Key, dst.Key); err != nil {
		return ItemResult{}, err
	}
	n, err := c.q.GetNode(c.ctx, id)
	if err != nil {
		return ItemResult{}, &Error{Code: CodeNotFound, Msg: "node"}
	}
	destPath, _, err := c.parentOf(dst, req.DestFolderID)
	if err != nil {
		return ItemResult{}, err
	}
	same := src.ID == dst.ID
	if same && n.Kind == "dir" && paths.IsWithin(destPath, n.Path) {
		return ItemResult{}, &Error{Code: CodeInvalidMove, Msg: "cannot move a folder into itself"}
	}
	curParent, _ := paths.Split(n.Path)
	if same && curParent == destPath {
		return ItemResult{ID: id, Status: "skipped", Code: "same_location", Node: &n}, nil
	}
	r, err := c.resolveName(dst, req.DestFolderID, destPath, n.Name, n.Kind, req.Conflict, pgtype.UUID{},
		func(i int) string { return paths.KeepBothName(n.Name, i) })
	if err != nil {
		return ItemResult{}, err
	}
	if r.Skip {
		return ItemResult{ID: id, Status: "skipped", Code: CodeNameConflict, Node: &n}, nil
	}
	var out Node
	if r.Replace != nil {
		repl := *r.Replace
		old := n
		out, _, err = c.replaceContent(replaceArgs{P: dst, Node: repl, SrcRel: liveRel(src.Key, n.Path), Move: true,
			Info: infoOf(n), ScanStatus: n.ScanStatus, EmitCreated: true})
		if err != nil {
			return ItemResult{}, err
		}
		if err := c.q.DeleteNodeRow(c.ctx, old.ID); err != nil {
			return ItemResult{}, err
		}
	} else {
		if out, err = c.relocate(src, dst, n, req.DestFolderID, destPath, r.Name); err != nil {
			return ItemResult{}, err
		}
	}
	if !same || r.Replace != nil {
		if err := c.recomputeUsage(src.ID, dst.ID); err != nil {
			return ItemResult{}, err
		}
	}
	ev := c.nodeEvent(src, n, "moved")
	ev.TargetPath = out.Path
	if !same {
		ev.Metadata = map[string]any{"note": "cross_project"}
	}
	if err := c.emit(ev); err != nil {
		return ItemResult{}, err
	}
	if !same {
		ev2 := c.nodeEvent(dst, out, "moved")
		ev2.ObjectPath, ev2.TargetPath = out.Path, out.Path
		ev2.Metadata = map[string]any{"note": "cross_project"}
		if err := c.emit(ev2); err != nil {
			return ItemResult{}, err
		}
	}
	return ItemResult{ID: id, Status: "ok", Node: &out}, nil
}

func (c *txc) recomputeUsage(projects ...pgtype.UUID) error {
	seen := map[pgtype.UUID]bool{}
	for _, p := range projects {
		if seen[p] {
			continue
		}
		seen[p] = true
		if err := c.q.RecomputeUsage(c.ctx, p); err != nil {
			return err
		}
	}
	return nil
}

// Copy copies nodes (same project or cross-project). Copies get new node ids
// (storage.md 4.1(b)). Conflict replace on a file turns the destination file into
// a version; folders cannot be merged (name_conflict).
func (s *Service) Copy(ctx context.Context, a Actor, req MoveRequest) BulkResult {
	res := BulkResult{CorrelationID: newCorrelation(&a)}
	for _, id := range req.NodeIDs {
		var item ItemResult
		err := s.run(ctx, a, func(c *txc) error {
			var err error
			item, err = c.copyOne(id, req)
			return err
		})
		if err != nil {
			item = failed(id, err)
		}
		res.Results = append(res.Results, item)
	}
	return res
}

func (c *txc) copyOne(id pgtype.UUID, req MoveRequest) (ItemResult, error) {
	n0, err := c.q.GetNode(c.ctx, id)
	if err != nil {
		return ItemResult{}, &Error{Code: CodeNotFound, Msg: "node"}
	}
	src, err := c.project(n0.ProjectID)
	if err != nil {
		return ItemResult{}, err
	}
	dst := src
	if req.DestProjectID.Valid && req.DestProjectID != n0.ProjectID {
		if dst, err = c.project(req.DestProjectID); err != nil {
			return ItemResult{}, err
		}
	}
	if err := c.lockProjects(src.Key, dst.Key); err != nil {
		return ItemResult{}, err
	}
	n, err := c.q.GetNode(c.ctx, id)
	if err != nil {
		return ItemResult{}, &Error{Code: CodeNotFound, Msg: "node"}
	}
	destPath, _, err := c.parentOf(dst, req.DestFolderID)
	if err != nil {
		return ItemResult{}, err
	}
	same := src.ID == dst.ID
	if same && n.Kind == "dir" && paths.IsWithin(destPath, n.Path) {
		return ItemResult{}, &Error{Code: CodeInvalidMove, Msg: "cannot copy a folder into itself"}
	}
	r, err := c.resolveName(dst, req.DestFolderID, destPath, n.Name, n.Kind, req.Conflict, pgtype.UUID{},
		func(i int) string { return paths.KeepBothName(n.Name, i) })
	if err != nil {
		return ItemResult{}, err
	}
	if r.Skip {
		return ItemResult{ID: id, Status: "skipped", Code: CodeNameConflict, Node: &n}, nil
	}
	var out Node
	items := int64(1)
	if r.Replace != nil {
		out, _, err = c.replaceContent(replaceArgs{P: dst, Node: *r.Replace, SrcRel: liveRel(src.Key, n.Path), Move: false,
			Info: infoOf(n), ScanStatus: n.ScanStatus, EmitCreated: true})
		if err != nil {
			return ItemResult{}, err
		}
	} else {
		newPath := paths.Join(destPath, r.Name)
		dstRel := liveRel(dst.Key, newPath)
		if err := c.s.FS.CopyTree(liveRel(src.Key, n.Path), dstRel); err != nil {
			return ItemResult{}, err
		}
		c.onUndo(func() { _ = c.s.FS.RemoveAll(dstRel) })
		if out, items, err = c.insertCopy(src, dst, n, req.DestFolderID, newPath, r.Name); err != nil {
			return ItemResult{}, err
		}
	}
	if err := c.recomputeUsage(dst.ID); err != nil {
		return ItemResult{}, err
	}
	ev := c.nodeEvent(src, n, "copied")
	ev.TargetPath = out.Path
	ev.Metadata = map[string]any{"items": items}
	if !same {
		ev.Metadata["note"] = "cross_project"
	}
	if err := c.emit(ev); err != nil {
		return ItemResult{}, err
	}
	return ItemResult{ID: id, Status: "ok", Node: &out}, nil
}

// insertCopy inserts new-id copies of n and its subtree below newPath.
func (c *txc) insertCopy(src, dst Project, n Node, parentID pgtype.UUID, newPath, newName string) (Node, int64, error) {
	idMap := map[pgtype.UUID]pgtype.UUID{n.ID: nodeID()}
	mk := func(o Node, id, parent pgtype.UUID, name, path string) (Node, error) {
		scan := o.ScanStatus
		if o.Kind == "dir" {
			scan = "skipped"
		}
		return c.q.InsertNode(c.ctx, sqlc.InsertNodeParams{ID: id, ProjectID: dst.ID, ParentID: parent, Kind: o.Kind, Name: name,
			NameFold: paths.FoldKey(name), Path: path, SizeBytes: o.SizeBytes, FsMtime: o.FsMtime, FsInode: o.FsInode, Sha256: o.Sha256,
			MimeType: o.MimeType, NameIssue: txt(paths.NameIssues(name)), ScanStatus: scan, VersionNo: 1,
			CreatedAt: tsNow(c.s.Now()), CreatedBy: c.a.uuid(), CreatedVia: c.a.via()})
	}
	root, err := mk(n, idMap[n.ID], parentID, newName, newPath)
	if err != nil {
		return Node{}, 0, err
	}
	count := int64(1)
	if n.Kind != "dir" {
		return root, count, c.fixCopyInodes(dst, root)
	}
	kids, err := c.q.ListSubtree(c.ctx, sqlc.ListSubtreeParams{ProjectID: src.ID, Pattern: subtreeLike(n.Path)})
	if err != nil {
		return Node{}, 0, err
	}
	for _, k := range kids {
		pp, _ := paths.Split(k.Path)
		parentOld := pgtype.UUID{}
		if pn, err := c.q.GetNodeByPath(c.ctx, sqlc.GetNodeByPathParams{ProjectID: src.ID, Path: pp}); err == nil {
			parentOld = pn.ID
		}
		nid := nodeID()
		idMap[k.ID] = nid
		if _, err := mk(k, nid, idMap[parentOld], k.Name, newPath+strings.TrimPrefix(k.Path, n.Path)); err != nil {
			return Node{}, 0, err
		}
		count++
	}
	return root, count, nil
}

// fixCopyInodes refreshes mtime/inode of a copied file from the copy on disk.
func (c *txc) fixCopyInodes(p Project, n Node) error {
	_, mt, ino, _, err := c.s.FS.Stat(liveRel(p.Key, n.Path))
	if err != nil {
		return err
	}
	return c.q.TouchNodeFS(c.ctx, sqlc.TouchNodeFSParams{ID: n.ID, FsMtime: nsTime(mt), FsInode: i8(int64(ino))})
}

// ---- replace content (versions) --------------------------------------------------------------

func infoOf(n Node) FileInfo {
	return FileInfo{Size: n.SizeBytes.Int64, SHA256: n.Sha256, Mime: n.MimeType.String}
}

type replaceArgs struct {
	P           Project
	Node        Node   // existing file to replace
	SrcRel      string // data-root-relative incoming content
	Move        bool   // rename the source into place (else copy it)
	Info        FileInfo
	ScanStatus  string // status carried by the incoming content ("" = initial)
	EmitCreated bool   // emit file.version.created
}

// replaceContent makes SrcRel the content of an existing file node: the current
// content is renamed into versions/<key>/<uuid> (a file_versions row), the new
// content is renamed or copied into place, and the node keeps its id with
// version_no + 1.
func (c *txc) replaceContent(r replaceArgs) (Node, *sqlc.AppFileVersion, error) {
	liveR := liveRel(r.P.Key, r.Node.Path)
	var ver *sqlc.AppFileVersion
	exists, err := c.s.FS.Exists(liveR)
	if err != nil {
		return Node{}, nil, err
	}
	if exists {
		vid, vkey := ids.NewUUID(), ids.NewUUID()
		vrel := versionRel(r.P.Key, ids.String(vkey))
		if err := c.s.FS.MkdirAll("versions/" + r.P.Key); err != nil {
			return Node{}, nil, err
		}
		if err := c.fsRename(liveR, vrel, true); err != nil {
			return Node{}, nil, err
		}
		v, err := c.q.InsertVersion(c.ctx, sqlc.InsertVersionParams{ID: vid, NodeID: r.Node.ID, ProjectID: r.P.ID, StorageKey: vkey,
			SizeBytes: r.Node.SizeBytes.Int64, Sha256: r.Node.Sha256, MimeType: r.Node.MimeType, CreatedBy: c.a.uuid(), CreatedVia: c.a.via(),
			PurgeAfter: tsNow(c.set.versionPurgeAfter(c.s.Now())), VersionNumber: r.Node.VersionNo})
		if err != nil {
			return Node{}, nil, err
		}
		ver = &v
	}
	if r.Move {
		if err := c.fsRename(r.SrcRel, liveR, true); err != nil {
			return Node{}, nil, err
		}
	} else {
		if err := c.s.FS.CopyTree(r.SrcRel, liveR); err != nil {
			return Node{}, nil, err
		}
		c.onUndo(func() { _ = c.s.FS.Remove(liveR) })
	}
	size, mt, ino, _, err := c.s.FS.Stat(liveR)
	if err != nil {
		return Node{}, nil, err
	}
	scan := r.ScanStatus
	if scan == "" {
		scan = c.set.scanInitial()
	}
	next := r.Node.VersionNo
	if ver != nil {
		next++
	}
	m, err := c.q.UpdateNodeContent(c.ctx, sqlc.UpdateNodeContentParams{ID: r.Node.ID, SizeBytes: i8(size), FsMtime: nsTime(mt),
		FsInode: i8(int64(ino)), Sha256: r.Info.SHA256, MimeType: txt(r.Info.Mime), ScanStatus: scan, VersionNo: next,
		ModifiedBy: c.a.uuid(), ModifiedVia: c.a.via()})
	if err != nil {
		return Node{}, nil, err
	}
	var vb int64
	if ver != nil {
		vb = ver.SizeBytes
	}
	if err := c.usageDelta(r.P.ID, size-r.Node.SizeBytes.Int64, 0, 0, vb, 0); err != nil {
		return Node{}, nil, err
	}
	if ver != nil && r.EmitCreated {
		ev := c.nodeEvent(r.P, m, "version.created")
		ev.Metadata = map[string]any{"version_id": ids.String(ver.ID), "bytes": ver.SizeBytes}
		if err := c.emit(ev); err != nil {
			return Node{}, nil, err
		}
	}
	return m, ver, nil
}

// ---- delete ------------------------------------------------------------------------------------------

// TrashChild is one entry of a trash item's subtree snapshot (trash_items.params).
type TrashChild struct {
	ID         string `json:"id"`
	RelPath    string `json:"rel"` // "" for the root of the item
	Kind       string `json:"kind"`
	Size       *int64 `json:"size,omitempty"`
	MTimeNS    int64  `json:"mtime_ns,omitempty"`
	Inode      int64  `json:"inode,omitempty"`
	SHA256     string `json:"sha256,omitempty"`
	Mime       string `json:"mime,omitempty"`
	ScanStatus string `json:"scan_status"`
	VersionNo  int32  `json:"version_no"`
	CreatedAt  string `json:"created_at"`
	CreatedBy  string `json:"created_by,omitempty"`
	CreatedVia string `json:"created_via,omitempty"`
}

type trashParams struct {
	OriginalName string       `json:"name"`
	Nodes        []TrashChild `json:"nodes"`
}

func snapshot(n Node, rel string) TrashChild {
	t := TrashChild{ID: ids.String(n.ID), RelPath: rel, Kind: n.Kind, ScanStatus: n.ScanStatus, VersionNo: n.VersionNo,
		Mime: n.MimeType.String, CreatedAt: n.CreatedAt.Time.UTC().Format("2006-01-02T15:04:05.000000Z07:00"), CreatedVia: n.CreatedVia.String}
	if n.SizeBytes.Valid {
		v := n.SizeBytes.Int64
		t.Size = &v
	}
	if n.FsMtime.Valid {
		t.MTimeNS = n.FsMtime.Time.UnixNano()
	}
	if n.FsInode.Valid {
		t.Inode = n.FsInode.Int64
	}
	if len(n.Sha256) > 0 {
		t.SHA256 = hexSHA(n.Sha256)
	}
	if n.CreatedBy.Valid {
		t.CreatedBy = ids.String(n.CreatedBy)
	}
	return t
}

// Delete moves nodes to the project trash (one atomic rename per item) and returns
// per-item results with the trash item ids. All items share one correlation id.
func (s *Service) Delete(ctx context.Context, a Actor, nodeIDs []pgtype.UUID) BulkResult {
	res := BulkResult{CorrelationID: newCorrelation(&a)}
	for _, id := range nodeIDs {
		var item ItemResult
		err := s.run(ctx, a, func(c *txc) error {
			var err error
			item, err = c.deleteOne(id)
			return err
		})
		if err != nil {
			item = failed(id, err)
		}
		res.Results = append(res.Results, item)
	}
	return res
}

// TrashPath moves the file at a project path to the project trash (protocol deletes:
// SFTPGo's pre-delete hook calls it so a deletion over SFTP, FTPS or WebDAV is
// restorable like a web one). An unindexed file is indexed first. The caller's
// audit event covers the deletion when the Actor is Quiet.
func (s *Service) TrashPath(ctx context.Context, a Actor, projectID pgtype.UUID, path string) error {
	cp, err := paths.CleanRaw(path)
	if err != nil || cp == "/" {
		return errf(CodeInvalidRequest, "bad path")
	}
	var id pgtype.UUID
	err = s.run(ctx, a, func(c *txc) error {
		p, err := c.project(projectID)
		if err != nil {
			return err
		}
		if err := c.lockProjects(p.Key); err != nil {
			return err
		}
		n, err := c.q.GetNodeByPath(c.ctx, sqlc.GetNodeByPathParams{ProjectID: p.ID, Path: cp})
		if errors.Is(err, pgx.ErrNoRows) {
			n2, _, err2 := c.indexPath(p, cp, nil)
			if err2 != nil {
				return err2
			}
			id = n2.ID
			return nil
		}
		if err != nil {
			return err
		}
		id = n.ID
		return nil
	})
	if err != nil {
		return err
	}
	res := s.Delete(ctx, a, []pgtype.UUID{id})
	if len(res.Results) != 1 || res.Results[0].Status != "ok" {
		if len(res.Results) == 1 && res.Results[0].Err != nil {
			return res.Results[0].Err
		}
		return errf(CodeInvalidRequest, "trash failed")
	}
	return nil
}

func (c *txc) deleteOne(id pgtype.UUID) (ItemResult, error) {
	n0, err := c.q.GetNode(c.ctx, id)
	if err != nil {
		return ItemResult{}, &Error{Code: CodeNotFound, Msg: "node"}
	}
	p, err := c.project(n0.ProjectID)
	if err != nil {
		return ItemResult{}, err
	}
	if err := c.lockProjects(p.Key); err != nil {
		return ItemResult{}, err
	}
	n, err := c.q.GetNode(c.ctx, id)
	if err != nil {
		return ItemResult{}, &Error{Code: CodeNotFound, Msg: "node"}
	}
	tid, tkey := ids.NewUUID(), ids.NewUUID()
	if err := c.s.FS.MkdirAll("trash/" + p.Key); err != nil {
		return ItemResult{}, err
	}
	snap := trashParams{OriginalName: n.Name, Nodes: []TrashChild{snapshot(n, "")}}
	var bytes, files int64
	if n.Kind == "file" {
		bytes, files = n.SizeBytes.Int64, 1
	}
	if n.Kind == "dir" {
		kids, err := c.q.ListSubtree(c.ctx, sqlc.ListSubtreeParams{ProjectID: p.ID, Pattern: subtreeLike(n.Path)})
		if err != nil {
			return ItemResult{}, err
		}
		for _, k := range kids {
			snap.Nodes = append(snap.Nodes, snapshot(k, strings.TrimPrefix(k.Path, n.Path)))
			if k.Kind == "file" {
				bytes += k.SizeBytes.Int64
				files++
			}
		}
	}
	if err := c.fsRename(liveRel(p.Key, n.Path), trashRel(p.Key, ids.String(tkey)), true); err != nil {
		return ItemResult{}, err
	}
	var corr pgtype.UUID
	if c.a.CorrelationID != "" {
		corr, _ = ids.Parse(c.a.CorrelationID)
	}
	item, err := c.q.InsertTrashItem(c.ctx, sqlc.InsertTrashItemParams{ID: tid, ProjectID: p.ID, OriginalPath: n.Path, Kind: n.Kind,
		SizeBytes: i8(bytes), StorageKey: tkey, DeletedBy: c.a.uuid(), DeletedVia: c.a.via(),
		PurgeAfter: tsNow(c.set.trashPurgeAfter(c.s.Now())), CorrelationID: corr, NodeID: n.ID, Params: mustJSON(snap)})
	if err != nil {
		return ItemResult{}, err
	}
	if n.Kind == "dir" {
		if err := c.q.DeleteSubtreeRows(c.ctx, sqlc.DeleteSubtreeRowsParams{ProjectID: p.ID, Pattern: subtreeLike(n.Path)}); err != nil {
			return ItemResult{}, err
		}
	}
	if err := c.q.DeleteNodeRow(c.ctx, n.ID); err != nil {
		return ItemResult{}, err
	}
	if err := c.usageDelta(p.ID, -bytes, -files, bytes, 0, 0); err != nil {
		return ItemResult{}, err
	}
	ev := c.nodeEvent(p, n, "deleted")
	ev.Metadata = map[string]any{"items": len(snap.Nodes)}
	if n.Kind == "file" {
		ev.Metadata["bytes"] = bytes
	}
	if err := c.emit(ev); err != nil {
		return ItemResult{}, err
	}
	return ItemResult{ID: id, Status: "ok", TrashItemID: item.ID, Node: &n}, nil
}

var _ = errors.New
