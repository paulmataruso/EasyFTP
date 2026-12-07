// SPDX-License-Identifier: AGPL-3.0-only

package files

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/files/paths"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// QuarantineItem is a quarantine_items row.
type QuarantineItem = sqlc.AppQuarantineItem

// Quarantine moves an infected file out of the live tree into quarantine/<uuid>
// (storage.md section 8): the node row is removed from live listings and a
// quarantine item (the admin-visible tombstone with the signature) is written.
// It audits security.malware.detected and security.file.quarantined.
func (s *Service) Quarantine(ctx context.Context, a Actor, nodeID pgtype.UUID, signature, scanner string) (QuarantineItem, error) {
	var out QuarantineItem
	err := s.run(ctx, a, func(c *txc) error {
		n0, err := c.q.GetNode(c.ctx, nodeID)
		if err != nil || n0.Kind != "file" {
			return &Error{Code: CodeNotFound, Msg: "file"}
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
			return &Error{Code: CodeNotFound, Msg: "file"}
		}
		qid, qkey := ids.NewUUID(), ids.NewUUID()
		if err := c.fsRename(liveRel(p.Key, n.Path), quarantineRel(ids.String(qkey)), false); err != nil {
			return err
		}
		q, err := c.q.InsertQuarantine(c.ctx, sqlc.InsertQuarantineParams{ID: qid, ProjectID: p.ID, NodeID: n.ID, OriginalPath: n.Path,
			SizeBytes: n.SizeBytes, Sha256: n.Sha256, MimeType: n.MimeType, Signature: signature, StorageKey: qkey,
			UploadedBy: n.CreatedBy, UploadedVia: n.CreatedVia, PurgeAfter: tsNow(s.Now().AddDate(0, 0, c.set.QuarantineDays))})
		if err != nil {
			return err
		}
		out = q
		if err := c.q.DeleteNodeRow(c.ctx, n.ID); err != nil {
			return err
		}
		if err := c.usageDelta(p.ID, -n.SizeBytes.Int64, -1, 0, 0, n.SizeBytes.Int64); err != nil {
			return err
		}
		for _, typ := range []string{"security.malware.detected", "security.file.quarantined"} {
			ev := c.newEvent(p, typ)
			ev.Severity = audit.SevCritical
			ev.ObjectType, ev.ObjectID, ev.ObjectName, ev.ObjectPath = "file", ids.String(n.ID), n.Name, n.Path
			ev.Metadata = map[string]any{"signature": signature, "scanner": scanner, "bytes": n.SizeBytes.Int64}
			if err := c.emit(ev); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

// ListQuarantine pages open quarantine items (admin; projectID invalid = all).
func (s *Service) ListQuarantine(ctx context.Context, projectID pgtype.UUID, cursor string, limit int) ([]QuarantineItem, string, error) {
	size, off := pageSize(limit), decodeOffset(cursor)
	rows, err := sqlc.New(s.DB).ListQuarantineItems(ctx, sqlc.ListQuarantineItemsParams{ProjectID: projectID, Off: off, Lim: size + 1})
	if err != nil {
		return nil, "", err
	}
	next := ""
	if int32(len(rows)) > size {
		rows, next = rows[:size], encodeOffset(off+size)
	}
	return rows, next, nil
}

// ReleaseQuarantine is the admin false-positive release: the file goes back to its
// original path (or into destFolderID), scan_status becomes skipped, and
// security.file.released is audited. A missing original folder is
// restore_parent_missing unless destFolderID is given.
func (s *Service) ReleaseQuarantine(ctx context.Context, a Actor, id, destFolderID pgtype.UUID, mode Conflict) (Node, error) {
	var out Node
	err := s.run(ctx, a, func(c *txc) error {
		q, err := c.q.GetQuarantine(c.ctx, id)
		if err != nil || q.ReleasedAt.Valid || q.PurgedAt.Valid {
			return &Error{Code: CodeNotFound, Msg: "quarantine item"}
		}
		p, err := c.project(q.ProjectID)
		if err != nil {
			return err
		}
		if err := c.lockProjects(p.Key); err != nil {
			return err
		}
		origParent, name := paths.Split(q.OriginalPath)
		parentPath, parentID := origParent, pgtype.UUID{}
		if destFolderID.Valid {
			pp, _, err := c.parentOf(p, destFolderID)
			if err != nil {
				return err
			}
			parentPath, parentID = pp, destFolderID
		} else if origParent != "/" {
			par, err := c.q.GetNodeByPath(c.ctx, sqlc.GetNodeByPathParams{ProjectID: p.ID, Path: origParent})
			if errors.Is(err, pgx.ErrNoRows) || (err == nil && par.Kind != "dir") {
				return &Error{Code: CodeParentMissing, Msg: origParent}
			}
			if err != nil {
				return err
			}
			parentID = par.ID
		}
		if mode == "" || mode == ConflictReplace {
			mode = ConflictFail
		}
		r, err := c.resolveName(p, parentID, parentPath, name, "file", mode, pgtype.UUID{}, func(i int) string { return paths.RestoredName(name, i) })
		if err != nil {
			return err
		}
		if r.Skip {
			return &Error{Code: CodeSkipped, Msg: "conflict policy skip"}
		}
		full := paths.Join(parentPath, r.Name)
		if err := c.fsRename(quarantineRel(ids.String(q.StorageKey)), liveRel(p.Key, full), true); err != nil {
			return err
		}
		size, mt, ino, _, err := c.s.FS.Stat(liveRel(p.Key, full))
		if err != nil {
			return err
		}
		nid := nodeID()
		if q.NodeID.Valid {
			if _, err := c.q.GetNode(c.ctx, q.NodeID); errors.Is(err, pgx.ErrNoRows) {
				nid = q.NodeID
			}
		}
		n, err := c.q.InsertNode(c.ctx, sqlc.InsertNodeParams{ID: nid, ProjectID: p.ID, ParentID: parentID, Kind: "file", Name: r.Name,
			NameFold: paths.FoldKey(r.Name), Path: full, SizeBytes: i8(size), FsMtime: nsTime(mt), FsInode: i8(int64(ino)), Sha256: q.Sha256,
			MimeType: q.MimeType, NameIssue: txt(paths.NameIssues(r.Name)), ScanStatus: "skipped", VersionNo: 1, CreatedAt: tsNow(s.Now()),
			CreatedBy: q.UploadedBy, CreatedVia: q.UploadedVia})
		if err != nil {
			return err
		}
		out = n
		if err := c.q.MarkQuarantineReleased(c.ctx, sqlc.MarkQuarantineReleasedParams{ID: id, ReleasedBy: c.a.uuid()}); err != nil {
			return err
		}
		if err := c.recomputeUsage(p.ID); err != nil {
			return err
		}
		ev := c.newEvent(p, "security.file.released")
		ev.ObjectType, ev.ObjectID, ev.ObjectName, ev.ObjectPath = "file", ids.String(n.ID), n.Name, n.Path
		ev.Metadata = map[string]any{"signature": q.Signature, "note": "admin_released"}
		return c.emit(ev)
	})
	return out, err
}

// PurgeQuarantine permanently deletes a quarantined file (removal after commit).
func (s *Service) PurgeQuarantine(ctx context.Context, a Actor, id pgtype.UUID) error {
	return s.run(ctx, a, func(c *txc) error {
		q, err := c.q.GetQuarantine(c.ctx, id)
		if err != nil || q.ReleasedAt.Valid || q.PurgedAt.Valid {
			return &Error{Code: CodeNotFound, Msg: "quarantine item"}
		}
		p, err := c.project(q.ProjectID)
		if err != nil {
			return err
		}
		if err := c.lockProjects(p.Key); err != nil {
			return err
		}
		if err := c.q.MarkQuarantinePurged(c.ctx, id); err != nil {
			return err
		}
		if err := c.usageDelta(p.ID, 0, 0, 0, 0, -q.SizeBytes.Int64); err != nil {
			return err
		}
		ev := c.newEvent(p, "file.purged")
		ev.ObjectType, ev.ObjectName, ev.ObjectPath = "file", pathBase(q.OriginalPath), q.OriginalPath
		if q.NodeID.Valid {
			ev.ObjectID = ids.String(q.NodeID)
		}
		ev.Metadata = map[string]any{"bytes": q.SizeBytes.Int64, "note": "quarantine"}
		if err := c.emit(ev); err != nil {
			return err
		}
		rel := quarantineRel(ids.String(q.StorageKey))
		c.onCommit(func() {
			if err := c.s.FS.RemoveAll(rel); err != nil {
				c.s.Log.Error("files: quarantine removal failed", "path", rel, "err", err)
			}
		})
		return nil
	})
}

// PurgeExpiredQuarantine purges quarantine items past their retention.
func (s *Service) PurgeExpiredQuarantine(ctx context.Context, limit int) (int, error) {
	rows, err := sqlc.New(s.DB).ListExpiredQuarantine(ctx, int32(limit))
	if err != nil {
		return 0, err
	}
	n := 0
	for _, r := range rows {
		if err := s.PurgeQuarantine(ctx, SystemActor("worker"), r.ID); err != nil {
			s.Log.Warn("files: purge quarantine failed", "item", ids.String(r.ID), "err", err)
			continue
		}
		n++
	}
	return n, nil
}
