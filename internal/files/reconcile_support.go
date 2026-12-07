// SPDX-License-Identifier: AGPL-3.0-only

package files

import (
	"context"
	"io/fs"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// LiveRel is the DATA_ROOT-relative path of a project path (for the reconciler's walk).
func LiveRel(storageKey, p string) string { return liveRel(storageKey, p) }

// ProjectNodes returns every index row of a project, ordered by path.
func (s *Service) ProjectNodes(ctx context.Context, projectID pgtype.UUID) ([]Node, error) {
	return sqlc.New(s.DB).ListAllNodesForProject(ctx, projectID)
}

// ActiveProjects lists projects that have a live tree on disk.
func (s *Service) ActiveProjects(ctx context.Context) ([]Project, error) {
	rows, err := sqlc.New(s.DB).ListStorageProjects(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Project, 0, len(rows))
	for _, r := range rows {
		p := Project{ID: r.ID, Key: ids.String(r.StorageKey), Status: r.Status}
		if r.PrimaryClientID.Valid {
			p.ClientID = ids.String(r.PrimaryClientID)
		}
		out = append(out, p)
	}
	return out, nil
}

// RecomputeUsage rebuilds project_usage from the index (the nightly verification).
func (s *Service) RecomputeUsage(ctx context.Context, projectID pgtype.UUID) error {
	return sqlc.New(s.DB).RecomputeUsage(ctx, projectID)
}

// ReportSymlink audits a symlink or special file found in a project tree
// (security.symlink.detected, critical). The entry is never indexed.
func (s *Service) ReportSymlink(ctx context.Context, a Actor, p Project, path string, mode fs.FileMode) error {
	return s.run(ctx, a, func(c *txc) error {
		ev := c.newEvent(p, "security.symlink.detected")
		ev.Severity = audit.SevCritical
		ev.ObjectType, ev.ObjectPath = "file", path
		ev.Metadata = map[string]any{"detail": mode.String()}
		return c.emit(ev)
	})
}

// FlagName sets (or clears) a node's name_issue flag and audits the finding as
// file.change.detected (notice; warning for case collisions).
func (s *Service) FlagName(ctx context.Context, a Actor, nodeID pgtype.UUID, issue string, siblingIDs []string) error {
	return s.run(ctx, a, func(c *txc) error {
		n, err := c.q.GetNode(c.ctx, nodeID)
		if err != nil {
			return nil
		}
		p, err := c.project(n.ProjectID)
		if err != nil {
			return err
		}
		if err := c.q.SetNodeNameIssue(c.ctx, sqlc.SetNodeNameIssueParams{ID: nodeID, NameIssue: txt(issue)}); err != nil {
			return err
		}
		if issue == "" {
			return nil
		}
		ev := c.newEvent(p, "file.change.detected")
		ev.ObjectType, ev.ObjectID, ev.ObjectName, ev.ObjectPath = objType(n.Kind), ids.String(n.ID), n.Name, n.Path
		ev.Severity = audit.SevNotice
		if issue == "case_collision" {
			ev.Severity = audit.SevWarning
		}
		ev.NewValue = map[string]any{"change": "name_issue", "name_issue": issue}
		if len(siblingIDs) > 0 {
			l := make([]any, len(siblingIDs))
			for i, x := range siblingIDs {
				l[i] = x
			}
			ev.NewValue["colliding_node_ids"] = l
		}
		return c.emit(ev)
	})
}
