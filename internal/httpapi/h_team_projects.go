// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/auditlog"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// clientProjectPolicy is what the company's storage settings say about
// projects created by clients.
type clientProjectPolicy struct {
	Enabled    bool
	QuotaBytes *int64
}

// clientProjectPolicy reads clients_can_create_projects (default on) and
// client_project_quota_bytes (default none) from the storage section.
func (c *core) clientProjectPolicy(ctx context.Context) (clientProjectPolicy, error) {
	pol := clientProjectPolicy{Enabled: true}
	raw, err := c.q.GetSettingsValue(ctx, "storage")
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, store.ErrNotFound) {
			return pol, nil
		}
		return pol, err
	}
	var v struct {
		Enabled *bool  `json:"clients_can_create_projects"`
		Quota   *int64 `json:"client_project_quota_bytes"`
	}
	_ = json.Unmarshal(raw, &v)
	if v.Enabled != nil {
		pol.Enabled = *v.Enabled
	}
	if v.Quota != nil && *v.Quota > 0 {
		pol.QuotaBytes = v.Quota
	}
	return pol, nil
}

// nextClientProjectCode returns the first unused "<client code>-NNN".
func nextClientProjectCode(ctx context.Context, q *sqlc.Queries, clientCode string, client pgtype.UUID) (string, error) {
	prefix := clientCode
	if len(prefix) > 56 {
		prefix = prefix[:56]
	}
	n, err := q.CountProjects(ctx, sqlc.CountProjectsParams{ClientID: client})
	if err != nil {
		return "", err
	}
	for i := int(n) + 1; i < int(n)+10000; i++ {
		code := fmt.Sprintf("%s-%03d", prefix, i)
		if _, err := q.GetProjectByCode(ctx, code); err != nil {
			if errors.Is(err, store.ErrNotFound) || errors.Is(err, pgx.ErrNoRows) {
				return code, nil
			}
			return "", err
		}
	}
	return "", cpConflict("code_taken")
}

// CreateTeamProject implements POST /team/projects. A client master creates a
// project for their own client (never taken from the body). Anyone else, or
// any caller while the company has the feature off, gets the usual 404.
func (s *Server) CreateTeamProject(ctx context.Context, req gen.CreateTeamProjectRequestObject) (gen.CreateTeamProjectResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	subj, p, err := s.teamActor(ctx, authz.CapTeamProjectsCreate)
	if err != nil {
		return nil, err
	}
	pol, err := s.clientProjectPolicy(ctx)
	if err != nil {
		return nil, mapErr(err)
	}
	if !pol.Enabled {
		return nil, s.authz.deny(ctx, "setting:clients_can_create_projects")
	}
	client, err := teamClientPG(subj)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	b := req.Body
	name := strings.TrimSpace(b.Name)
	if name == "" || len(name) > 200 {
		return nil, validation("name", "invalid", "Enter a name up to 200 characters")
	}
	code := ""
	if b.Code != nil {
		code = strings.TrimSpace(*b.Code)
		if code != "" && !cpCodeRe.MatchString(code) {
			return nil, validation("code", "invalid", "Use letters, digits, dots, dashes or underscores")
		}
	}
	desc, _, err := cpOptText(b.Description, 4000, "description")
	if err != nil {
		return nil, err
	}
	site, _, err := cpOptText(b.SiteAddress, 500, "site_address")
	if err != nil {
		return nil, err
	}
	dataRoot := os.Getenv("EASYFTP_DATA_ROOT")
	if dataRoot == "" {
		return nil, &ProblemError{Status: 503, Code: "unavailable", Detail: "The data root is not configured", RetryAfterSeconds: 30}
	}
	var quota pgtype.Int8
	if pol.QuotaBytes != nil {
		quota = pgtype.Int8{Int64: *pol.QuotaBytes, Valid: true}
	}

	pid, key := ids.NewUUID(), ids.NewUUID()
	pids := ids.String(pid)
	dir := cpProjectDir(dataRoot, ids.String(key))
	if err := os.MkdirAll(dir, 0o750); err != nil {
		_ = os.RemoveAll(filepath.Dir(dir))
		return nil, &ProblemError{Status: 503, Code: "unavailable", Detail: "The project folder could not be created", RetryAfterSeconds: 30}
	}
	generated := code == ""
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		cl, err := q.GetClient(ctx, client)
		if err != nil {
			return err
		}
		if generated {
			if code, err = nextClientProjectCode(ctx, q, cl.Code, client); err != nil {
				return err
			}
		}
		cids := ids.String(cl.ID)
		creator := cpActorUUID(p)
		if _, err := q.CreateProject(ctx, sqlc.CreateProjectParams{
			ID: pid, Code: code, Name: name, PrimaryClientID: client, Description: desc, SiteAddress: site, QuotaBytes: quota,
			SharingEnabled: true, StorageKey: key, CreatedBy: creator,
		}); err != nil {
			return err
		}
		meta := map[string]any{"code": code, "name": name, "created_by_client": true, "client_id": cids}
		if quota.Valid {
			meta["quota_bytes"] = quota.Int64
		}
		if err := s.writeAudit(ctx, tx, auditlog.New(ctx, "project.created", audit.OutcomeSuccess,
			auditlog.Project(pids), auditlog.Client(cids), auditlog.Object("project", pids, name),
			auditlog.NewValue(meta))); err != nil {
			return err
		}
		g, err := q.CreateProjectGrant(ctx, sqlc.CreateProjectGrantParams{ID: ids.NewUUID(), ProjectID: pid, PrincipalType: "client",
			PrincipalID: client, Profile: "full", CanShare: cl.SharingEnabled, CreatedBy: creator})
		if err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "project.grant.added", audit.OutcomeSuccess,
			auditlog.Project(pids), auditlog.Client(cids), auditlog.Object("grant", ids.String(g.ID), cl.Name),
			auditlog.NewValue(grantsValue(g.Profile, g.Permissions, g.CanShare, g.ExpiresAt, "client", client))))
	})
	if err != nil {
		_ = os.RemoveAll(filepath.Dir(dir)) // best effort: the project row never committed
		return nil, mapErr(err)
	}
	s.cpEnsureFolder(ctx, pids)
	s.prop.ProjectChanged(pids)
	return gen.CreateTeamProject201JSONResponse(teamProjectRef(pid, code, name)), nil
}
