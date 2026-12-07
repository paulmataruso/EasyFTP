// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/auditlog"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/files/paths"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/sftpgo/userdef"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// ------------------------------------------------------------------ builders

func cpUsage(live, nfiles, trash, versions, quarantine int64, quota pgtype.Int8, upd pgtype.Timestamptz, admin bool) gen.ProjectUsage {
	u := gen.ProjectUsage{LiveBytes: live, LiveFiles: nfiles, TrashBytes: trash, VersionsBytes: versions, TotalBytes: live + trash + versions}
	if quota.Valid {
		q := quota.Int64
		u.QuotaBytes = &q
		pct := float32(float64(u.TotalBytes) / float64(q) * 100)
		u.QuotaPercent = &pct
	}
	if admin {
		u.QuarantineBytes = &quarantine
	}
	if upd.Valid {
		t := cpTS(upd)
		u.UpdatedAt = &t
	}
	return u
}

func cpQuota(q pgtype.Int8) *int64 {
	if !q.Valid {
		return nil
	}
	return &q.Int64
}

func cpClientRef(id pgtype.UUID, name pgtype.Text) *gen.ClientRef {
	if !id.Valid {
		return nil
	}
	return &gen.ClientRef{Id: gen.Uuid(id.Bytes), Name: name.String}
}

func cpProjectDetail(r sqlc.ListProjectsAPIRow, access []gen.GrantHolder) gen.ProjectDetail {
	files := r.LiveFiles
	upd := cpTS(r.UpdatedAt)
	if access == nil {
		access = []gen.GrantHolder{}
	}
	d := gen.ProjectDetail{
		Id: gen.Uuid(r.ID.Bytes), Code: r.Code, Name: r.Name, Status: gen.ProjectStatus(r.Status),
		ArchivedMode: gen.ArchivedMode(r.ArchivedMode), PrimaryClient: cpClientRef(r.PrimaryClientID, r.ClientName),
		Description: cpText(r.Description), SiteAddress: cpText(r.SiteAddress), QuotaBytes: cpQuota(r.QuotaBytes),
		SharingEnabled: r.SharingEnabled, Usage: cpUsage(r.LiveBytes, r.LiveFiles, r.TrashBytes, r.VersionsBytes, r.QuarantineBytes, r.QuotaBytes, r.UsageUpdatedAt, true),
		FileCount: &files, Access: &access, CreatedAt: cpTS(r.CreatedAt), ArchivedAt: cpTSPtr(r.ArchivedAt),
		DeletedAt: cpTSPtr(r.DeletedAt), UpdatedAt: &upd,
	}
	if r.CreatedBy.Valid {
		d.CreatedBy = &gen.UserRef{Id: gen.Uuid(r.CreatedBy.Bytes), DisplayName: r.CreatedByName.String, Username: cpText(r.CreatedByUsername)}
		d.CreatedByClient = cpClientRef(r.CreatedByClientID, r.CreatedByClientName)
	}
	return d
}

func cpProjectSummary(r sqlc.ListProjectsAPIRow, access []gen.GrantHolder) gen.ProjectSummary {
	d := cpProjectDetail(r, access)
	return gen.ProjectSummary{
		Access: d.Access, CreatedBy: d.CreatedBy, CreatedByClient: d.CreatedByClient, ArchivedAt: d.ArchivedAt, ArchivedMode: d.ArchivedMode, Code: d.Code, CreatedAt: d.CreatedAt,
		Description: d.Description, FileCount: d.FileCount, Id: d.Id, LastActivityAt: d.LastActivityAt, Name: d.Name,
		PrimaryClient: d.PrimaryClient, QuotaBytes: d.QuotaBytes, SharingEnabled: d.SharingEnabled, SiteAddress: d.SiteAddress,
		Status: d.Status, Usage: d.Usage,
	}
}

// cpAccessHolders loads the Access column for a set of projects.
func cpAccessHolders(ctx context.Context, q *sqlc.Queries, projects []pgtype.UUID) (map[pgtype.UUID][]gen.GrantHolder, error) {
	out := map[pgtype.UUID][]gen.GrantHolder{}
	if len(projects) == 0 {
		return out, nil
	}
	rows, err := q.ListProjectAccessHoldersAPI(ctx, projects)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		h := gen.GrantHolder{PrincipalId: gen.Uuid(r.PrincipalID.Bytes), Name: r.HolderName, ClientName: cpText(r.HolderClientName)}
		if r.PrincipalType == "client" {
			h.PrincipalType = gen.GrantHolderPrincipalTypeClient
		} else {
			h.PrincipalType = gen.GrantHolderPrincipalTypeUser
		}
		out[r.ProjectID] = append(out[r.ProjectID], h)
	}
	return out, nil
}

// cpLoadProject reads one (not deleted) project for an admin response.
func cpLoadProject(ctx context.Context, q *sqlc.Queries, id pgtype.UUID) (gen.ProjectDetail, error) {
	rows, err := q.ListProjectsAPI(ctx, sqlc.ListProjectsAPIParams{OnlyID: id, Lim: 1})
	if err != nil {
		return gen.ProjectDetail{}, err
	}
	if len(rows) == 0 {
		return gen.ProjectDetail{}, errNotFound()
	}
	acc, err := cpAccessHolders(ctx, q, []pgtype.UUID{id})
	if err != nil {
		return gen.ProjectDetail{}, err
	}
	return cpProjectDetail(rows[0], acc[id]), nil
}

func cpProjectID(id gen.ProjectId) pgtype.UUID { return pgtype.UUID{Bytes: id, Valid: true} }

// ------------------------------------------------------------------ admin list / get

// ListProjects implements GET /admin/projects.
func (s *Server) ListProjects(ctx context.Context, req gen.ListProjectsRequestObject) (gen.ListProjectsResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapProjectsViewAll); err != nil {
		return nil, err
	}
	pp := cpPageParams(req.Params.Cursor, req.Params.Limit)
	after, err := pp.After()
	if err != nil {
		return nil, cpBadCursor()
	}
	prm := sqlc.ListProjectsAPIParams{After: after, Q: cpSearch(req.Params.Q), Lim: pp.Lim()}
	if req.Params.Status != nil {
		if !req.Params.Status.Valid() {
			return nil, validation("status", "invalid", "Unknown status")
		}
		prm.Status = cpPGText(string(*req.Params.Status))
	}
	if req.Params.ClientId != nil {
		prm.ClientID = cpClientID(*req.Params.ClientId)
	}
	rows, err := s.q.ListProjectsAPI(ctx, prm)
	if err != nil {
		return nil, mapErr(err)
	}
	page := store.NewPage(rows, pp, func(r sqlc.ListProjectsAPIRow) pgtype.UUID { return r.ID })
	pids := make([]pgtype.UUID, 0, len(page.Items))
	for _, r := range page.Items {
		pids = append(pids, r.ID)
	}
	acc, err := cpAccessHolders(ctx, s.q, pids)
	if err != nil {
		return nil, mapErr(err)
	}
	seen, err := s.lastActivity(ctx, lastActivityByProjectSQL, pids)
	if err != nil {
		return nil, mapErr(err)
	}
	out := gen.ProjectSummaryPage{Items: make([]gen.ProjectSummary, 0, len(page.Items))}
	for _, r := range page.Items {
		ps := cpProjectSummary(r, acc[r.ID])
		ps.LastActivityAt = lastActivityPtr(seen, r.ID)
		out.Items = append(out.Items, ps)
	}
	if page.NextCursor != "" {
		out.NextCursor = &page.NextCursor
	}
	return gen.ListProjects200JSONResponse(out), nil
}

// GetProject implements GET /admin/projects/{project_id}.
func (s *Server) GetProject(ctx context.Context, req gen.GetProjectRequestObject) (gen.GetProjectResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapProjectsViewAll); err != nil {
		return nil, err
	}
	d, err := cpLoadProject(ctx, s.q, cpProjectID(req.ProjectId))
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.GetProject200JSONResponse(d), nil
}

// ------------------------------------------------------------------ create

// cpProjectDir is the on-disk directory of a project's files under the data
// root, derived from the same mapping SFTPGo uses (userdef.MappedPath).
func cpProjectDir(dataRoot string, key string) string {
	return filepath.Join(dataRoot, filepath.FromSlash(strings.TrimPrefix(userdef.MappedPath(key), userdef.DataRoot)))
}

// CreateProject implements POST /admin/projects.
//
// SPEC GAP: the audit catalogue requires client_id on every project.* event, so
// a project must have a primary client even though the spec makes it optional
// (400 validation on primary_client_id when missing).
func (s *Server) CreateProject(ctx context.Context, req gen.CreateProjectRequestObject) (gen.CreateProjectResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapProjectsManage); err != nil {
		return nil, err
	}
	p, err := s.requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	b := req.Body
	code := strings.TrimSpace(b.Code)
	if !cpCodeRe.MatchString(code) {
		return nil, validation("code", "invalid", "Use letters, digits, dots, dashes or underscores")
	}
	name := strings.TrimSpace(b.Name)
	if name == "" || len(name) > 200 {
		return nil, validation("name", "invalid", "Enter a name up to 200 characters")
	}
	if b.PrimaryClientId == (gen.Uuid{}) {
		return nil, validation("primary_client_id", "required", "A project needs a primary client")
	}
	if b.QuotaBytes != nil && *b.QuotaBytes < 1 {
		return nil, validation("quota_bytes", "invalid", "The quota must be at least 1 byte")
	}
	desc, _, err := cpOptText(b.Description, 4000, "description")
	if err != nil {
		return nil, err
	}
	site, _, err := cpOptText(b.SiteAddress, 500, "site_address")
	if err != nil {
		return nil, err
	}
	var folders []string
	seen := map[string]bool{}
	if b.InitialFolders != nil {
		if len(*b.InitialFolders) > 100 {
			return nil, validation("initial_folders", "too_many", "At most 100 initial folders")
		}
		for i, f := range *b.InitialFolders {
			n, nerr := paths.ValidateName(f)
			if nerr != nil {
				msg := "That folder name is not allowed"
				var ne *paths.NameError
				if errors.As(nerr, &ne) {
					if d := nameRuleDetail(ne.Rule); d != "" {
						msg = d
					}
				}
				return nil, validation("initial_folders["+cpItoa(i)+"]", "name_invalid", msg)
			}
			if k := paths.FoldKey(n); !seen[k] {
				seen[k] = true
				folders = append(folders, n)
			}
		}
	}
	dataRoot := os.Getenv("EASYFTP_DATA_ROOT")
	if dataRoot == "" {
		return nil, &ProblemError{Status: 503, Code: "unavailable", Detail: "The data root is not configured", RetryAfterSeconds: 30}
	}
	sharing := true
	if b.SharingEnabled != nil {
		sharing = *b.SharingEnabled
	}
	var quota pgtype.Int8
	if b.QuotaBytes != nil {
		quota = pgtype.Int8{Int64: *b.QuotaBytes, Valid: true}
	}
	client := cpClientID(b.PrimaryClientId)

	pid, key := ids.NewUUID(), ids.NewUUID()
	pids := ids.String(pid)
	dir := cpProjectDir(dataRoot, ids.String(key))
	for _, d := range append([]string{""}, folders...) {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o750); err != nil {
			_ = os.RemoveAll(filepath.Dir(dir))
			return nil, &ProblemError{Status: 503, Code: "unavailable", Detail: "The project folder could not be created", RetryAfterSeconds: 30}
		}
	}
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		cl, err := q.GetClient(ctx, client)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return validation("primary_client_id", "not_found", "That client does not exist")
			}
			return err
		}
		cids := ids.String(cl.ID)
		if _, err := q.CreateProject(ctx, sqlc.CreateProjectParams{
			ID: pid, Code: code, Name: name, PrimaryClientID: client, Description: desc, SiteAddress: site, QuotaBytes: quota,
			SharingEnabled: sharing, StorageKey: key, CreatedBy: cpActorUUID(p),
		}); err != nil {
			return err
		}
		if err := s.writeAudit(ctx, tx, auditlog.New(ctx, "project.created", audit.OutcomeSuccess,
			auditlog.Project(pids), auditlog.Client(cids), auditlog.Object("project", pids, name),
			auditlog.NewValue(map[string]any{"code": code, "name": name}))); err != nil {
			return err
		}
		now := time.Now().UTC()
		for _, f := range folders {
			nid := ids.NewUUID()
			if _, err := q.InsertNode(ctx, sqlc.InsertNodeParams{
				ID: nid, ProjectID: pid, Kind: "dir", Name: f, NameFold: paths.FoldKey(f), Path: "/" + f,
				NameIssue:  pgtype.Text{String: paths.NameIssues(f), Valid: paths.NameIssues(f) != ""},
				ScanStatus: "skipped", VersionNo: 1, CreatedAt: pgtype.Timestamptz{Time: now, Valid: true},
				CreatedBy: cpActorUUID(p), CreatedVia: cpPGText("web"),
			}); err != nil {
				return err
			}
			ev := auditlog.New(ctx, "folder.created", audit.OutcomeSuccess, auditlog.Project(pids), auditlog.Client(cids),
				auditlog.Object("folder", ids.String(nid), f))
			ev.ObjectPath = "/" + f
			if err := s.writeAudit(ctx, tx, ev); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		_ = os.RemoveAll(filepath.Dir(dir)) // best effort: the project row never committed
		return nil, mapErr(err)
	}
	s.cpEnsureFolder(ctx, pids)
	s.prop.ProjectChanged(pids)
	d, err := cpLoadProject(ctx, s.q, pid)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.CreateProject201JSONResponse(d), nil
}

// cpEnsureFolder creates the SFTPGo virtual folder object when the propagator
// supports it (provision.Propagator does); a failure is logged and retried in
// the background, never failing the request (the project is committed).
func (s *Server) cpEnsureFolder(ctx context.Context, projectID string) {
	if pf, ok := s.prop.(interface {
		EnsureProjectFolder(ctx context.Context, id string) error
	}); ok {
		if err := pf.EnsureProjectFolder(ctx, projectID); err != nil {
			s.logger().Warn("ensure project folder failed", "project_id", projectID, "err", err)
			if pc, ok := s.prop.(interface{ ProjectCreated(id string) }); ok {
				pc.ProjectCreated(projectID)
			}
		}
	}
}

// ------------------------------------------------------------------ update

// UpdateProject implements PATCH /admin/projects/{project_id}. Absent and null
// fields are left alone; a blank string clears description or site_address.
// The primary client can be changed but not cleared (audit needs a client).
func (s *Server) UpdateProject(ctx context.Context, req gen.UpdateProjectRequestObject) (gen.UpdateProjectResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapProjectsManage); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	b := req.Body
	pid := cpProjectID(req.ProjectId)
	prm := sqlc.UpdateProjectParams{ID: pid}
	var fields []string
	if b.Name != nil {
		n := strings.TrimSpace(*b.Name)
		if n == "" || len(n) > 200 {
			return nil, validation("name", "invalid", "Enter a name up to 200 characters")
		}
		prm.Name = cpPGText(n)
		fields = append(fields, "name")
	}
	if b.Code != nil {
		c := strings.TrimSpace(*b.Code)
		if !cpCodeRe.MatchString(c) {
			return nil, validation("code", "invalid", "Use letters, digits, dots, dashes or underscores")
		}
		prm.Code = cpPGText(c)
		fields = append(fields, "code")
	}
	var err error
	if prm.Description, prm.SetDescription, err = cpOptText(b.Description, 4000, "description"); err != nil {
		return nil, err
	}
	if prm.SiteAddress, prm.SetSiteAddress, err = cpOptText(b.SiteAddress, 500, "site_address"); err != nil {
		return nil, err
	}
	if prm.SetDescription {
		fields = append(fields, "description")
	}
	if prm.SetSiteAddress {
		fields = append(fields, "site_address")
	}
	if b.PrimaryClientId != nil {
		prm.SetPrimaryClient = true
		prm.PrimaryClientID = cpClientID(*b.PrimaryClientId)
		fields = append(fields, "primary_client_id")
	}
	pids := ids.String(pid)
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		prev, err := q.LockProjectForUpdateAPI(ctx, pid)
		if err != nil {
			return err
		}
		if prev.Status == "deleted" {
			return errNotFound()
		}
		if prm.SetPrimaryClient {
			if _, err := q.GetClient(ctx, prm.PrimaryClientID); err != nil {
				if errors.Is(err, store.ErrNotFound) {
					return validation("primary_client_id", "not_found", "That client does not exist")
				}
				return err
			}
		}
		cur, err := q.UpdateProject(ctx, prm)
		if err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "project.updated", audit.OutcomeSuccess,
			auditlog.Project(pids), auditlog.Client(ids.String(cur.PrimaryClientID)), auditlog.Object("project", pids, cur.Name),
			auditlog.Meta("fields", fields),
			auditlog.Previous(map[string]any{"name": prev.Name, "code": prev.Code, "primary_client_id": ids.String(prev.PrimaryClientID)}),
			auditlog.NewValue(map[string]any{"name": cur.Name, "code": cur.Code, "primary_client_id": ids.String(cur.PrimaryClientID)})))
	})
	if err != nil {
		return nil, mapErr(err)
	}
	s.prop.ProjectChanged(pids)
	d, err := cpLoadProject(ctx, s.q, pid)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.UpdateProject200JSONResponse(d), nil
}

// cpProjectMutation locks the project, checks its status is one of from, runs
// do and audits. It reports 404 for a deleted or missing project and 409
// invalid_state for any other wrong status.
func (s *Server) cpProjectMutation(ctx context.Context, pid pgtype.UUID, from []string, event string,
	do func(q *sqlc.Queries, cur sqlc.AppProject) (sqlc.AppProject, []auditlog.Option, error)) error {
	pids := ids.String(pid)
	return s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		cur, err := q.LockProjectForUpdateAPI(ctx, pid)
		if err != nil {
			return err
		}
		if cur.Status == "deleted" {
			return errNotFound()
		}
		if from != nil {
			ok := false
			for _, f := range from {
				ok = ok || f == cur.Status
			}
			if !ok {
				return cpConflict("invalid_state")
			}
		}
		next, opts, err := do(q, cur)
		if err != nil {
			return err
		}
		base := []auditlog.Option{auditlog.Project(pids), auditlog.Client(ids.String(next.PrimaryClientID)), auditlog.Object("project", pids, next.Name)}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, event, audit.OutcomeSuccess, append(base, opts...)...))
	})
}

func (s *Server) cpProjectResult(ctx context.Context, pid pgtype.UUID) (gen.ProjectDetail, error) {
	s.prop.ProjectChanged(ids.String(pid))
	d, err := cpLoadProject(ctx, s.q, pid)
	return d, mapErr(err)
}

// ArchiveProject implements POST /admin/projects/{project_id}/archive.
func (s *Server) ArchiveProject(ctx context.Context, req gen.ArchiveProjectRequestObject) (gen.ArchiveProjectResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapProjectsManage); err != nil {
		return nil, err
	}
	mode := pgtype.Text{}
	if req.Body != nil && req.Body.Mode != nil {
		if !req.Body.Mode.Valid() {
			return nil, validation("mode", "invalid", "Use read_only or hidden")
		}
		mode = cpPGText(string(*req.Body.Mode))
	}
	pid := cpProjectID(req.ProjectId)
	err := s.cpProjectMutation(ctx, pid, []string{"active"}, "project.archived", func(q *sqlc.Queries, _ sqlc.AppProject) (sqlc.AppProject, []auditlog.Option, error) {
		n, err := q.ArchiveProject(ctx, sqlc.ArchiveProjectParams{ID: pid, ArchivedMode: mode})
		return n, []auditlog.Option{auditlog.Meta("mode", n.ArchivedMode)}, err
	})
	if err != nil {
		return nil, mapErr(err)
	}
	d, err := s.cpProjectResult(ctx, pid)
	if err != nil {
		return nil, err
	}
	return gen.ArchiveProject200JSONResponse(d), nil
}

// UnarchiveProject implements POST /admin/projects/{project_id}/unarchive.
func (s *Server) UnarchiveProject(ctx context.Context, req gen.UnarchiveProjectRequestObject) (gen.UnarchiveProjectResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapProjectsManage); err != nil {
		return nil, err
	}
	pid := cpProjectID(req.ProjectId)
	err := s.cpProjectMutation(ctx, pid, []string{"archived"}, "project.unarchived", func(q *sqlc.Queries, _ sqlc.AppProject) (sqlc.AppProject, []auditlog.Option, error) {
		n, err := q.UnarchiveProject(ctx, pid)
		return n, nil, err
	})
	if err != nil {
		return nil, mapErr(err)
	}
	d, err := s.cpProjectResult(ctx, pid)
	if err != nil {
		return nil, err
	}
	return gen.UnarchiveProject200JSONResponse(d), nil
}

// DeleteProject implements DELETE /admin/projects/{project_id} (soft delete).
func (s *Server) DeleteProject(ctx context.Context, req gen.DeleteProjectRequestObject) (gen.DeleteProjectResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapProjectsManage); err != nil {
		return nil, err
	}
	if err := s.requireStepUp(ctx); err != nil {
		return nil, err
	}
	pid := cpProjectID(req.ProjectId)
	err := s.cpProjectMutation(ctx, pid, nil, "project.deleted", func(q *sqlc.Queries, _ sqlc.AppProject) (sqlc.AppProject, []auditlog.Option, error) {
		n, err := q.MarkProjectDeleted(ctx, pid)
		return n, nil, err
	})
	if err != nil {
		return nil, mapErr(err)
	}
	s.prop.ProjectChanged(ids.String(pid))
	return gen.DeleteProject204Response{}, nil
}

// SetProjectQuota implements PUT /admin/projects/{project_id}/quota.
func (s *Server) SetProjectQuota(ctx context.Context, req gen.SetProjectQuotaRequestObject) (gen.SetProjectQuotaResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapProjectsManage); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	var quota pgtype.Int8
	if req.Body.QuotaBytes != nil {
		if *req.Body.QuotaBytes < 1 {
			return nil, validation("quota_bytes", "invalid", "The quota must be at least 1 byte")
		}
		quota = pgtype.Int8{Int64: *req.Body.QuotaBytes, Valid: true}
	}
	pid := cpProjectID(req.ProjectId)
	err := s.cpProjectMutation(ctx, pid, nil, "project.quota.changed", func(q *sqlc.Queries, cur sqlc.AppProject) (sqlc.AppProject, []auditlog.Option, error) {
		n, err := q.SetProjectQuota(ctx, sqlc.SetProjectQuotaParams{ID: pid, QuotaBytes: quota})
		opts := []auditlog.Option{
			auditlog.Previous(map[string]any{"quota_bytes": cpQuota(cur.QuotaBytes)}),
			auditlog.NewValue(map[string]any{"quota_bytes": cpQuota(quota)}),
		}
		if quota.Valid {
			opts = append(opts, auditlog.Meta("quota_bytes", quota.Int64))
		}
		return n, opts, err
	})
	if err != nil {
		return nil, mapErr(err)
	}
	d, err := s.cpProjectResult(ctx, pid)
	if err != nil {
		return nil, err
	}
	return gen.SetProjectQuota200JSONResponse(d), nil
}

// SetProjectSharing implements PUT /admin/projects/{project_id}/sharing.
// Deactivating the project's existing share links belongs to the sharing phase.
func (s *Server) SetProjectSharing(ctx context.Context, req gen.SetProjectSharingRequestObject) (gen.SetProjectSharingResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapProjectsManage); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	enabled := req.Body.Enabled
	pid := cpProjectID(req.ProjectId)
	err := s.cpProjectMutation(ctx, pid, nil, "project.sharing.changed", func(q *sqlc.Queries, cur sqlc.AppProject) (sqlc.AppProject, []auditlog.Option, error) {
		n, err := q.SetProjectSharingAPI(ctx, sqlc.SetProjectSharingAPIParams{ID: pid, Enabled: enabled})
		return n, []auditlog.Option{
			auditlog.Previous(map[string]any{"sharing_enabled": cur.SharingEnabled}),
			auditlog.NewValue(map[string]any{"sharing_enabled": enabled}),
		}, err
	})
	if err != nil {
		return nil, mapErr(err)
	}
	d, err := s.cpProjectResult(ctx, pid)
	if err != nil {
		return nil, err
	}
	return gen.SetProjectSharing200JSONResponse(d), nil
}

// ------------------------------------------------------------------ my projects

// cpProfileOf names the profile whose permissions equal perms (share aside),
// or nil for a custom combination.
func cpProfileOf(perms authz.PermSet) *gen.Profile {
	base := perms.Minus(authz.PermShare)
	for _, p := range []authz.Profile{authz.ProfileFull, authz.ProfileContributor, authz.ProfileReadOnly, authz.ProfileUploadOnly} {
		if authz.ProfilePerms(p, nil) == base {
			g := gen.Profile(p)
			return &g
		}
	}
	return nil
}

func cpPermissions(perms authz.PermSet) []gen.Permission {
	out := []gen.Permission{}
	for _, n := range perms.Names() {
		out = append(out, gen.Permission(n))
	}
	return out
}

// cpMyCursor encodes (pin_rank, id): one rank byte then the 16 id bytes.
func cpMyCursor(rank int32, id pgtype.UUID) string {
	b := append([]byte{byte(rank)}, id.Bytes[:]...)
	return base64.RawURLEncoding.EncodeToString(b)
}

func cpParseMyCursor(c string) (rank pgtype.Int4, id pgtype.UUID, err error) {
	if c == "" {
		return rank, id, nil
	}
	b, derr := base64.RawURLEncoding.DecodeString(c)
	if derr != nil || len(b) != 17 || b[0] > 1 {
		return rank, id, cpBadCursor()
	}
	copy(id.Bytes[:], b[1:])
	id.Valid = true
	return pgtype.Int4{Int32: int32(b[0]), Valid: true}, id, nil
}

// ListMyProjects implements GET /projects. Pinned projects come first for
// everyone (spec gap: there is no `pinned` filter parameter). Every row is
// re-checked with authz, so a page can be shorter than the limit.
func (s *Server) ListMyProjects(ctx context.Context, req gen.ListMyProjectsRequestObject) (gen.ListMyProjectsResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	p, err := s.requireSession(ctx)
	if err != nil {
		return nil, err
	}
	subj, err := s.subject(ctx)
	if err != nil {
		return nil, mapErr(err)
	}
	all := false
	if sc := req.Params.Scope; sc != nil {
		switch *sc {
		case gen.ListMyProjectsParamsScopeMine:
		case gen.ListMyProjectsParamsScopeAll:
			if !authz.Can(subj, authz.CapFilesAccessAll) && !authz.Can(subj, authz.CapProjectsViewAll) {
				return nil, s.authz.deny(ctx, "scope_all")
			}
			all = true
		default:
			return nil, validation("scope", "invalid", "Use mine or all")
		}
	}
	uid := cpActorUUID(p)
	cursor := ""
	if req.Params.Cursor != nil {
		cursor = *req.Params.Cursor
	}
	afterRank, afterID, err := cpParseMyCursor(cursor)
	if err != nil {
		return nil, err
	}
	pp := cpPageParams(nil, req.Params.Limit)
	rows, err := s.q.ListMyProjectsAPI(ctx, sqlc.ListMyProjectsAPIParams{
		UserID: uid, AfterID: afterID, AfterRank: afterRank, Q: cpSearch(req.Params.Q), AllProjects: all, Lim: pp.Lim(),
	})
	if err != nil {
		return nil, mapErr(err)
	}
	page := store.NewPage(rows, pp, func(r sqlc.ListMyProjectsAPIRow) pgtype.UUID { return r.ID })
	out := gen.MyProjectPage{Items: make([]gen.MyProject, 0, len(page.Items))}
	now := s.now()
	for _, r := range page.Items {
		d, err := s.authz.a.Effective(ctx, p.User.ID, ids.String(r.ID), "/", now)
		if err != nil {
			return nil, mapErr(err)
		}
		if !d.Visible() {
			continue
		}
		out.Items = append(out.Items, gen.MyProject{
			Id: gen.Uuid(r.ID.Bytes), Code: r.Code, Name: r.Name, Status: gen.ProjectStatus(r.Status),
			Description: cpText(r.Description), SiteAddress: cpText(r.SiteAddress), PrimaryClient: cpClientRef(r.PrimaryClientID, r.ClientName),
			EffectiveProfile: cpProfileOf(d.Permissions), Permissions: cpPermissions(d.Permissions), CanShare: d.CanShare(),
			Pinned: r.Pinned, LiveBytes: &r.LiveBytes, LiveFiles: &r.LiveFiles, QuotaBytes: cpQuota(r.QuotaBytes),
		})
	}
	if page.NextCursor != "" {
		last := page.Items[len(page.Items)-1]
		c := cpMyCursor(last.PinRank, last.ID)
		out.NextCursor = &c
	}
	return gen.ListMyProjects200JSONResponse(out), nil
}

// GetMyProject implements GET /projects/{project_id}.
func (s *Server) GetMyProject(ctx context.Context, req gen.GetMyProjectRequestObject) (gen.GetMyProjectResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	p, err := s.requireSession(ctx)
	if err != nil {
		return nil, err
	}
	pid := cpProjectID(req.ProjectId)
	d, err := s.authz.ForProject(ctx, ids.String(pid), "/")
	if err != nil {
		return nil, err
	}
	r, err := s.q.GetMyProjectRowAPI(ctx, sqlc.GetMyProjectRowAPIParams{UserID: cpActorUUID(p), ID: pid})
	if err != nil {
		return nil, mapErr(err)
	}
	usage := cpUsage(r.LiveBytes, r.LiveFiles, r.TrashBytes, r.VersionsBytes, 0, r.QuotaBytes, r.UsageUpdatedAt, false)
	return gen.GetMyProject200JSONResponse(gen.MyProjectDetail{
		Id: gen.Uuid(r.ID.Bytes), Code: r.Code, Name: r.Name, Status: gen.ProjectStatus(r.Status),
		Description: cpText(r.Description), SiteAddress: cpText(r.SiteAddress), PrimaryClient: cpClientRef(r.PrimaryClientID, r.ClientName),
		EffectiveProfile: cpProfileOf(d.Permissions), Permissions: cpPermissions(d.Permissions), CanShare: d.CanShare(),
		Pinned: r.Pinned, LiveBytes: &r.LiveBytes, LiveFiles: &r.LiveFiles, QuotaBytes: cpQuota(r.QuotaBytes), Usage: &usage,
	}), nil
}

// PinProject implements PUT /projects/{project_id}/pin (idempotent, at most 8).
func (s *Server) PinProject(ctx context.Context, req gen.PinProjectRequestObject) (gen.PinProjectResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	p, err := s.requireSession(ctx)
	if err != nil {
		return nil, err
	}
	pid := cpProjectID(req.ProjectId)
	if _, err := s.authz.ForProject(ctx, ids.String(pid), "/"); err != nil {
		return nil, err
	}
	uid := cpActorUUID(p)
	for attempt := 0; ; attempt++ {
		err = s.tx(ctx, func(tx pgx.Tx) error {
			q := store.Queries(tx)
			if _, err := q.GetPinnedProject(ctx, sqlc.GetPinnedProjectParams{UserID: uid, ProjectID: pid}); err == nil {
				return nil
			} else if !errors.Is(err, store.ErrNotFound) {
				return err
			}
			pos, err := q.NextPinPosition(ctx, uid)
			if err != nil {
				return err
			}
			if pos < 0 {
				return store.ErrPinLimit
			}
			_, err = q.PinProject(ctx, sqlc.PinProjectParams{UserID: uid, ProjectID: pid, Position: pos})
			return err
		})
		if errors.Is(err, store.ErrPinPositionTaken) && attempt < 3 {
			continue // lost a race for the same slot: pick again
		}
		break
	}
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.PinProject204Response{}, nil
}

// UnpinProject implements DELETE /projects/{project_id}/pin.
func (s *Server) UnpinProject(ctx context.Context, req gen.UnpinProjectRequestObject) (gen.UnpinProjectResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	p, err := s.requireSession(ctx)
	if err != nil {
		return nil, err
	}
	pid := cpProjectID(req.ProjectId)
	if _, err := s.authz.ForProject(ctx, ids.String(pid), "/"); err != nil {
		return nil, err
	}
	if _, err := s.q.UnpinProject(ctx, sqlc.UnpinProjectParams{UserID: cpActorUUID(p), ProjectID: pid}); err != nil {
		return nil, mapErr(err)
	}
	return gen.UnpinProject204Response{}, nil
}
