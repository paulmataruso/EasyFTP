// SPDX-License-Identifier: AGPL-3.0-only

package files

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/files/paths"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// TrashItem is a trash_items row.
type TrashItem = sqlc.AppTrashItem

// ListTrash pages undeleted, unpurged trash items (projectID invalid = all projects;
// the caller restricts to authorised projects).
func (s *Service) ListTrash(ctx context.Context, projectID pgtype.UUID, cursor string, limit int) ([]TrashItem, string, error) {
	size, off := pageSize(limit), decodeOffset(cursor)
	rows, err := sqlc.New(s.DB).ListTrashItems(ctx, sqlc.ListTrashItemsParams{ProjectID: projectID, Off: off, Lim: size + 1})
	if err != nil {
		return nil, "", err
	}
	next := ""
	if int32(len(rows)) > size {
		rows, next = rows[:size], encodeOffset(off+size)
	}
	return rows, next, nil
}

// GetTrashItem returns one trash item.
func (s *Service) GetTrashItem(ctx context.Context, id pgtype.UUID) (TrashItem, error) {
	t, err := sqlc.New(s.DB).GetTrashItem(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, &Error{Code: CodeNotFound, Msg: "trash item"}
	}
	return t, err
}

// RestoreOpts configures Restore.
type RestoreOpts struct {
	Conflict          Conflict    // fail (default), keep_both, replace
	DestFolderID      pgtype.UUID // restore here instead of the original folder
	CreateParents     bool        // recreate a missing original parent chain (audited folder.created)
	IncludeCorrelated bool        // also restore items deleted in the same batch (protocol folder deletes)
}

// Restore restores trash items. Never silently overwrites: a taken name is
// name_conflict unless Conflict is keep_both ("name (restored).ext") or replace
// (an existing file becomes a version). A missing original folder is
// restore_parent_missing unless DestFolderID or CreateParents is given.
func (s *Service) Restore(ctx context.Context, a Actor, itemIDs []pgtype.UUID, o RestoreOpts) BulkResult {
	res := BulkResult{CorrelationID: newCorrelation(&a)}
	todo := itemIDs
	if o.IncludeCorrelated {
		todo = s.expandCorrelated(ctx, itemIDs)
	}
	for _, id := range todo {
		var item ItemResult
		err := s.run(ctx, a, func(c *txc) error {
			var err error
			item, err = c.restoreOne(id, o)
			return err
		})
		if err != nil {
			item = failed(id, err)
		}
		res.Results = append(res.Results, item)
	}
	return res
}

func (s *Service) expandCorrelated(ctx context.Context, in []pgtype.UUID) []pgtype.UUID {
	q := sqlc.New(s.DB)
	type it struct {
		id   pgtype.UUID
		path string
	}
	seen := map[pgtype.UUID]bool{}
	var all []it
	add := func(t sqlc.AppTrashItem) {
		if !seen[t.ID] {
			seen[t.ID] = true
			all = append(all, it{t.ID, t.OriginalPath})
		}
	}
	for _, id := range in {
		t, err := q.GetTrashItem(ctx, id)
		if err != nil {
			if !seen[id] {
				seen[id] = true
				all = append(all, it{id, ""})
			}
			continue
		}
		add(t)
		if t.CorrelationID.Valid {
			if rows, err := q.ListTrashByCorrelation(ctx, t.CorrelationID); err == nil {
				for _, r := range rows {
					if r.ProjectID == t.ProjectID {
						add(r)
					}
				}
			}
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return len(all[i].path) < len(all[j].path) })
	out := make([]pgtype.UUID, len(all))
	for i, x := range all {
		out[i] = x.id
	}
	return out
}

// ensureDirChain makes sure every directory of dirPath exists (disk and index),
// creating and auditing missing ones, and returns the id of the last (invalid for "/").
func (c *txc) ensureDirChain(p Project, dirPath string) (pgtype.UUID, error) {
	var parent pgtype.UUID
	cur := "/"
	for _, seg := range paths.Segments(dirPath) {
		cur = paths.Join(cur, seg)
		n, err := c.q.GetNodeByPath(c.ctx, sqlc.GetNodeByPathParams{ProjectID: p.ID, Path: cur})
		if err == nil {
			if n.Kind != "dir" {
				return pgtype.UUID{}, &Error{Code: CodeNotFolder, Msg: cur}
			}
			parent = n.ID
			continue
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return pgtype.UUID{}, err
		}
		rel := liveRel(p.Key, cur)
		if ok, _ := c.s.FS.Exists(rel); !ok {
			if err := c.s.FS.Mkdir(rel); err != nil {
				return pgtype.UUID{}, err
			}
			c.onUndo(func() { _ = c.s.FS.Remove(rel) })
		}
		_, mt, ino, _, err := c.s.FS.Stat(rel)
		if err != nil {
			return pgtype.UUID{}, err
		}
		nn, err := c.insertDir(p, parent, seg, cur, mt, ino)
		if err != nil {
			return pgtype.UUID{}, err
		}
		if err := c.emit(c.nodeEvent(p, nn, "created")); err != nil {
			return pgtype.UUID{}, err
		}
		parent = nn.ID
	}
	return parent, nil
}

func (c *txc) restoreOne(itemID pgtype.UUID, o RestoreOpts) (ItemResult, error) {
	item, err := c.q.GetTrashItem(c.ctx, itemID)
	if err != nil || item.RestoredAt.Valid || item.PurgedAt.Valid {
		return ItemResult{}, &Error{Code: CodeNotFound, Msg: "trash item"}
	}
	p, err := c.project(item.ProjectID)
	if err != nil {
		return ItemResult{}, err
	}
	if err := c.lockProjects(p.Key); err != nil {
		return ItemResult{}, err
	}
	if item2, err := c.q.GetTrashItem(c.ctx, itemID); err != nil || item2.RestoredAt.Valid || item2.PurgedAt.Valid {
		return ItemResult{}, &Error{Code: CodeNotFound, Msg: "trash item"}
	}
	var tp trashParams
	if err := json.Unmarshal(item.Params, &tp); err != nil || len(tp.Nodes) == 0 {
		return ItemResult{}, errf(CodeInternal, "trash item %s has no snapshot", ids.String(itemID))
	}
	origParent, name := paths.Split(item.OriginalPath)
	var parentID pgtype.UUID
	parentPath := origParent
	switch {
	case o.DestFolderID.Valid:
		pp, _, err := c.parentOf(p, o.DestFolderID)
		if err != nil {
			return ItemResult{}, err
		}
		parentID, parentPath = o.DestFolderID, pp
	case origParent != "/":
		par, err := c.q.GetNodeByPath(c.ctx, sqlc.GetNodeByPathParams{ProjectID: p.ID, Path: origParent})
		switch {
		case err == nil && par.Kind == "dir":
			parentID = par.ID
		case err == nil:
			return ItemResult{}, &Error{Code: CodeParentMissing, Msg: origParent}
		case !errors.Is(err, pgx.ErrNoRows):
			return ItemResult{}, err
		case o.CreateParents:
			if parentID, err = c.ensureDirChain(p, origParent); err != nil {
				return ItemResult{}, err
			}
		default:
			return ItemResult{}, &Error{Code: CodeParentMissing, Msg: origParent}
		}
	}
	mode := o.Conflict
	if mode == "" {
		mode = ConflictFail
	}
	r, err := c.resolveName(p, parentID, parentPath, name, item.Kind, mode, pgtype.UUID{}, func(i int) string { return paths.RestoredName(name, i) })
	if err != nil {
		return ItemResult{}, err
	}
	if r.Skip {
		return ItemResult{ID: itemID, Status: "skipped", Code: CodeNameConflict}, nil
	}
	trel := trashRel(p.Key, ids.String(item.StorageKey))
	root := tp.Nodes[0]
	var out Node
	if r.Replace != nil {
		var sha []byte
		sha, _ = hex.DecodeString(root.SHA256)
		out, _, err = c.replaceContent(replaceArgs{P: p, Node: *r.Replace, SrcRel: trel, Move: true,
			Info: FileInfo{SHA256: sha, Mime: root.Mime}, ScanStatus: root.ScanStatus, EmitCreated: true})
		if err != nil {
			return ItemResult{}, err
		}
	} else {
		newPath := paths.Join(parentPath, r.Name)
		if err := c.fsRename(trel, liveRel(p.Key, newPath), true); err != nil {
			return ItemResult{}, err
		}
		if out, err = c.reinsertSnapshot(p, tp, parentID, newPath, r.Name); err != nil {
			return ItemResult{}, err
		}
	}
	if err := c.q.MarkTrashRestored(c.ctx, itemID); err != nil {
		return ItemResult{}, err
	}
	if err := c.recomputeUsage(p.ID); err != nil {
		return ItemResult{}, err
	}
	ev := c.nodeEvent(p, out, "restored")
	ev.Metadata = map[string]any{"items": len(tp.Nodes)}
	if err := c.emit(ev); err != nil {
		return ItemResult{}, err
	}
	return ItemResult{ID: itemID, Status: "ok", Node: &out, TrashItemID: itemID}, nil
}

// reinsertSnapshot re-creates the subtree rows of a restored trash item, keeping the
// original node ids when they are still free.
func (c *txc) reinsertSnapshot(p Project, tp trashParams, parentID pgtype.UUID, newPath, newName string) (Node, error) {
	idFor := func(s string) pgtype.UUID {
		if u, err := ids.Parse(s); err == nil {
			if _, err := c.q.GetNode(c.ctx, u); errors.Is(err, pgx.ErrNoRows) {
				return u
			}
		}
		return nodeID()
	}
	byRel := map[string]pgtype.UUID{}
	var rootNode Node
	for i, t := range tp.Nodes {
		path, name, parent := newPath, newName, parentID
		if i > 0 {
			path = newPath + t.RelPath
			pr, nm := paths.Split(t.RelPath)
			name = nm
			if pr == "/" {
				pr = ""
			}
			parent = byRel[pr]
		}
		id := idFor(t.ID)
		byRel[t.RelPath] = id
		sha, _ := hex.DecodeString(t.SHA256)
		created, err := time.Parse("2006-01-02T15:04:05.000000Z07:00", t.CreatedAt)
		if err != nil {
			created = c.s.Now()
		}
		ip := sqlc.InsertNodeParams{ID: id, ProjectID: p.ID, ParentID: parent, Kind: t.Kind, Name: name, NameFold: paths.FoldKey(name),
			Path: path, Sha256: sha, MimeType: txt(t.Mime), NameIssue: txt(paths.NameIssues(name)), ScanStatus: t.ScanStatus,
			VersionNo: t.VersionNo, CreatedAt: tsNow(created), CreatedVia: txt(t.CreatedVia)}
		if t.Size != nil {
			ip.SizeBytes = i8(*t.Size)
		}
		if t.MTimeNS != 0 {
			ip.FsMtime = nsTime(t.MTimeNS)
		}
		if t.Inode != 0 {
			ip.FsInode = i8(t.Inode)
		}
		if t.CreatedBy != "" {
			ip.CreatedBy, _ = ids.Parse(t.CreatedBy)
		}
		n, err := c.q.InsertNode(c.ctx, ip)
		if err != nil {
			return Node{}, err
		}
		if i == 0 {
			rootNode = n
		}
	}
	return rootNode, nil
}

// PurgeTrash permanently deletes one trash item now. The filesystem removal runs
// after the commit, so a crash leaves at worst an orphan under trash/.
func (s *Service) PurgeTrash(ctx context.Context, a Actor, itemID pgtype.UUID) error {
	return s.run(ctx, a, func(c *txc) error {
		item, err := c.q.GetTrashItem(c.ctx, itemID)
		if err != nil || item.RestoredAt.Valid || item.PurgedAt.Valid {
			return &Error{Code: CodeNotFound, Msg: "trash item"}
		}
		p, err := c.project(item.ProjectID)
		if err != nil {
			return err
		}
		if err := c.lockProjects(p.Key); err != nil {
			return err
		}
		if err := c.q.MarkTrashPurged(c.ctx, itemID); err != nil {
			return err
		}
		if err := c.usageDelta(p.ID, 0, 0, -item.SizeBytes.Int64, 0, 0); err != nil {
			return err
		}
		ev := c.newEvent(p, "file.purged")
		ev.ObjectType, ev.ObjectName, ev.ObjectPath = objType(item.Kind), pathBase(item.OriginalPath), item.OriginalPath
		if item.NodeID.Valid {
			ev.ObjectID = ids.String(item.NodeID)
		}
		ev.Metadata = map[string]any{"bytes": item.SizeBytes.Int64}
		if err := c.emit(ev); err != nil {
			return err
		}
		rel := trashRel(p.Key, ids.String(item.StorageKey))
		c.onCommit(func() {
			if err := c.s.FS.RemoveAll(rel); err != nil {
				c.s.Log.Error("files: purge trash removal failed (orphan left in trash/)", "path", rel, "err", err)
			}
		})
		return nil
	})
}

func pathBase(p string) string { _, n := paths.Split(p); return n }

// PurgeExpiredTrash purges items past purge_after (retention job). It returns how
// many items were purged and writes one aggregate system.trash.purged event.
func (s *Service) PurgeExpiredTrash(ctx context.Context, limit int) (int, error) {
	rows, err := sqlc.New(s.DB).ListExpiredTrash(ctx, int32(limit))
	if err != nil {
		return 0, err
	}
	a := SystemActor("worker")
	n := 0
	for _, r := range rows {
		if err := s.PurgeTrash(ctx, a, r.ID); err != nil {
			s.Log.Warn("files: purge trash item failed", "item", ids.String(r.ID), "err", err)
			continue
		}
		n++
	}
	if n > 0 {
		err = s.run(ctx, a, func(c *txc) error {
			return c.emit(&audit.Event{EventType: "system.trash.purged", Category: "system", Outcome: audit.OutcomeSuccess,
				Severity: audit.SevInfo, ActorType: audit.ActorSystem, Source: "worker", Metadata: map[string]any{"count": n}})
		})
	}
	return n, err
}

var _ = strings.TrimSpace
