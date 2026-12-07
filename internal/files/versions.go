// SPDX-License-Identifier: AGPL-3.0-only

package files

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/files/paths"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// Version is a file_versions row (an earlier content of a node; the current
// content is the node itself and has version_no).
type Version = sqlc.AppFileVersion

// ListVersions lists a node's retained earlier versions, newest first.
func (s *Service) ListVersions(ctx context.Context, nodeID pgtype.UUID) ([]Version, error) {
	return sqlc.New(s.DB).ListNodeVersions(ctx, nodeID)
}

// OpenVersion opens an earlier version's content for download.
func (s *Service) OpenVersion(ctx context.Context, versionID pgtype.UUID) (*os.File, Version, error) {
	q := sqlc.New(s.DB)
	v, err := q.GetVersion(ctx, versionID)
	if err != nil || v.PurgedAt.Valid {
		return nil, v, &Error{Code: CodeNotFound, Msg: "version"}
	}
	p, err := s.projectQ(ctx, q, v.ProjectID)
	if err != nil {
		return nil, v, err
	}
	f, err := s.FS.Open(versionRel(p.Key, ids.String(v.StorageKey)))
	if errors.Is(err, os.ErrNotExist) {
		return nil, v, &Error{Code: CodeNotFound, Msg: "version content missing"}
	}
	return f, v, err
}

// RestoreVersion makes an earlier version the current content. The current
// content first becomes a new version (nothing is lost) and the restored
// version stays listed: it is copied (reflink when possible), not moved.
func (s *Service) RestoreVersion(ctx context.Context, a Actor, nodeID, versionID pgtype.UUID) (Node, error) {
	var out Node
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
		v, err := c.q.GetVersion(c.ctx, versionID)
		if err != nil || v.NodeID != n.ID || v.PurgedAt.Valid {
			return &Error{Code: CodeNotFound, Msg: "version"}
		}
		vp, err := c.project(v.ProjectID)
		if err != nil {
			return err
		}
		m, nv, err := c.replaceContent(replaceArgs{P: p, Node: n, SrcRel: versionRel(vp.Key, ids.String(v.StorageKey)), Move: false,
			Info: FileInfo{SHA256: v.Sha256, Mime: v.MimeType.String}})
		if err != nil {
			return err
		}
		out = m
		ev := c.nodeEvent(p, m, "version.restored")
		ev.Metadata = map[string]any{"version_id": ids.String(v.ID)}
		ev.PreviousValue = map[string]any{"version_number": int64(n.VersionNo)}
		ev.NewValue = map[string]any{"restored_version_number": int64(v.VersionNumber), "version_number": int64(m.VersionNo)}
		if nv != nil {
			ev.NewValue["archived_version_id"] = ids.String(nv.ID)
		}
		return c.emit(ev)
	})
	return out, err
}

// PreserveVersion copies (reflink when possible) the current content of an
// indexed file into versions/ BEFORE a protocol overwrite (the pre-upload hook,
// storage.md 7.1). It is idempotent: when the current content already has a
// version it returns it. IndexExternal then bumps version_no when the upload
// lands. It returns (nil, nil) when the path is not an indexed file.
func (s *Service) PreserveVersion(ctx context.Context, a Actor, projectID pgtype.UUID, path string) (*Version, error) {
	cp, err := paths.Clean(path)
	if err != nil {
		return nil, err
	}
	var out *Version
	err = s.run(ctx, a, func(c *txc) error {
		p, err := c.project(projectID)
		if err != nil {
			return err
		}
		if err := c.lockProjects(p.Key); err != nil {
			return err
		}
		n, err := c.q.GetNodeByPath(c.ctx, sqlc.GetNodeByPathParams{ProjectID: p.ID, Path: cp})
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && n.Kind != "file") {
			return nil
		}
		if err != nil {
			return err
		}
		vs, err := c.q.ListNodeVersions(c.ctx, n.ID)
		if err != nil {
			return err
		}
		if len(vs) > 0 && vs[0].VersionNumber == n.VersionNo {
			out = &vs[0]
			return nil
		}
		info, err := c.s.FS.Inspect(liveRel(p.Key, n.Path))
		if err != nil {
			return err
		}
		vid, vkey := ids.NewUUID(), ids.NewUUID()
		if err := c.s.FS.MkdirAll("versions/" + p.Key); err != nil {
			return err
		}
		vrel := versionRel(p.Key, ids.String(vkey))
		if err := c.s.FS.CopyFile(liveRel(p.Key, n.Path), vrel); err != nil {
			return err
		}
		c.onUndo(func() { _ = c.s.FS.Remove(vrel) })
		v, err := c.q.InsertVersion(c.ctx, sqlc.InsertVersionParams{ID: vid, NodeID: n.ID, ProjectID: p.ID, StorageKey: vkey,
			SizeBytes: info.Size, Sha256: info.SHA256, MimeType: txt(info.Mime), CreatedBy: c.a.uuid(), CreatedVia: c.a.via(),
			PurgeAfter: tsNow(c.set.versionPurgeAfter(c.s.Now())), VersionNumber: n.VersionNo})
		if err != nil {
			return err
		}
		out = &v
		if err := c.usageDelta(p.ID, 0, 0, 0, info.Size, 0); err != nil {
			return err
		}
		ev := c.nodeEvent(p, n, "version.created")
		ev.Metadata = map[string]any{"version_id": ids.String(v.ID), "bytes": info.Size}
		return c.emit(ev)
	})
	return out, err
}

// PurgeVersion permanently deletes one version (the file is removed after commit).
func (s *Service) PurgeVersion(ctx context.Context, a Actor, versionID pgtype.UUID) error {
	return s.run(ctx, a, func(c *txc) error {
		v, err := c.q.GetVersion(c.ctx, versionID)
		if err != nil || v.PurgedAt.Valid {
			return &Error{Code: CodeNotFound, Msg: "version"}
		}
		p, err := c.project(v.ProjectID)
		if err != nil {
			return err
		}
		if err := c.lockProjects(p.Key); err != nil {
			return err
		}
		if err := c.q.MarkVersionPurged(c.ctx, versionID); err != nil {
			return err
		}
		if err := c.usageDelta(p.ID, 0, 0, 0, -v.SizeBytes, 0); err != nil {
			return err
		}
		ev := c.newEvent(p, "file.version.purged")
		ev.ObjectType, ev.ObjectID = "file", ids.String(v.NodeID)
		ev.ObjectPath = "/(deleted)/" + ids.String(v.ID)
		if n, err := c.q.GetNode(c.ctx, v.NodeID); err == nil {
			ev.ObjectPath, ev.ObjectName = n.Path, n.Name
		}
		ev.Metadata = map[string]any{"version_id": ids.String(v.ID), "bytes": v.SizeBytes}
		if err := c.emit(ev); err != nil {
			return err
		}
		rel := versionRel(p.Key, ids.String(v.StorageKey))
		c.onCommit(func() {
			if err := c.s.FS.RemoveAll(rel); err != nil {
				c.s.Log.Error("files: purge version removal failed", "path", rel, "err", err)
			}
		})
		return nil
	})
}

// PurgeExpiredVersions applies the retention policy (count and age, keep_more or
// keep_less) and returns the number of versions purged. One aggregate
// system.versions.purged event is written.
func (s *Service) PurgeExpiredVersions(ctx context.Context, limit int) (int, error) {
	set, err := s.Settings.Load(ctx)
	if err != nil {
		return 0, err
	}
	cutoff := s.Now().Add(-time.Duration(set.VersionKeepDays) * 24 * time.Hour)
	rows, err := sqlc.New(s.DB).ListVersionsOverRetention(ctx, sqlc.ListVersionsOverRetentionParams{Mode: set.VersionMode,
		KeepCount: int32(set.VersionKeepCount), Cutoff: tsNow(cutoff), Lim: int32(limit)})
	if err != nil {
		return 0, err
	}
	a := SystemActor("worker")
	n := 0
	for _, r := range rows {
		if err := s.PurgeVersion(ctx, a, r.ID); err != nil {
			s.Log.Warn("files: purge version failed", "version", ids.String(r.ID), "err", err)
			continue
		}
		n++
	}
	if n > 0 {
		err = s.run(ctx, a, func(c *txc) error {
			return c.emit(&audit.Event{EventType: "system.versions.purged", Category: "system", Outcome: audit.OutcomeSuccess,
				Severity: audit.SevInfo, ActorType: audit.ActorSystem, Source: "worker", Metadata: map[string]any{"count": n}})
		})
	}
	return n, err
}
