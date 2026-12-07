// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/auditlog"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// ListQuarantine implements GET /admin/quarantine.
func (s *Server) ListQuarantine(ctx context.Context, req gen.ListQuarantineRequestObject) (gen.ListQuarantineResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapFilesAccessAll); err != nil {
		return nil, err
	}
	svc, err := s.upFiles()
	if err != nil {
		return nil, err
	}
	limit := 50
	if req.Params.Limit != nil {
		limit = *req.Params.Limit
	}
	if limit < 1 || limit > 200 {
		return nil, validation("limit", "out_of_range", "limit must be between 1 and 200")
	}
	var pid pgtype.UUID
	if req.Params.ProjectId != nil {
		pid = pgtype.UUID{Bytes: *req.Params.ProjectId, Valid: true}
	}
	cur := ""
	if req.Params.Cursor != nil {
		cur = *req.Params.Cursor
	}
	items, next, err := svc.ListQuarantine(ctx, pid, cur, limit)
	if err != nil {
		return nil, upErr(err)
	}
	var pids, uids []pgtype.UUID
	for _, it := range items {
		pids = append(pids, it.ProjectID)
		uids = append(uids, it.UploadedBy)
	}
	projects := map[pgtype.UUID]gen.ProjectRef{}
	if len(pids) > 0 {
		rows, err := s.q.UploadsProjectRefs(ctx, pids)
		if err != nil {
			return nil, mapErr(err)
		}
		for _, r := range rows {
			code := r.Code
			projects[r.ID] = gen.ProjectRef{Id: upUUID(r.ID), Name: r.Name, Code: &code}
		}
	}
	users := s.upNewUsers()
	users.load(ctx, uids...)
	page := gen.QuarantineItemPage{Items: []gen.QuarantineItem{}}
	for _, it := range items {
		q := gen.QuarantineItem{
			DetectedAt: upTS(it.QuarantinedAt), NodeId: upUUID(it.NodeID), OriginalPath: it.OriginalPath,
			Project: projects[it.ProjectID], PurgeAfter: upTS(it.PurgeAfter), Signature: it.Signature, UploadedBy: users.ref(it.UploadedBy),
		}
		if it.SizeBytes.Valid {
			v := it.SizeBytes.Int64
			q.SizeBytes = &v
		}
		page.Items = append(page.Items, q)
	}
	if next != "" {
		page.NextCursor = &next
	}
	return gen.ListQuarantine200JSONResponse(page), nil
}

// upQuarantineItem resolves the open tombstone of a node (the API addresses them by node id).
func (s *Server) upQuarantineItem(ctx context.Context, node gen.Uuid) (pgtype.UUID, error) {
	it, err := s.q.UploadsQuarantineByNode(ctx, pgtype.UUID{Bytes: node, Valid: true})
	if err != nil {
		return pgtype.UUID{}, errNotFound()
	}
	return it.ID, nil
}

// ReleaseQuarantined implements POST /admin/quarantine/{node_id}/release.
func (s *Server) ReleaseQuarantined(ctx context.Context, req gen.ReleaseQuarantinedRequestObject) (gen.ReleaseQuarantinedResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapFilesAccessAll); err != nil {
		return nil, err
	}
	if err := s.requireStepUp(ctx); err != nil {
		return nil, err
	}
	svc, err := s.upFiles()
	if err != nil {
		return nil, err
	}
	if err := s.upKill(); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	if strings.TrimSpace(req.Body.Reason) == "" || len(req.Body.Reason) > 500 {
		return nil, validation("reason", "invalid", "A reason of at most 500 characters is required")
	}
	id, err := s.upQuarantineItem(ctx, req.NodeId)
	if err != nil {
		return nil, err
	}
	var dest pgtype.UUID
	if req.Body.DestinationFolderId != nil {
		dest = pgtype.UUID{Bytes: *req.Body.DestinationFolderId, Valid: true}
	}
	// Never silently overwrites: a taken name is 409 name_conflict.
	n, err := svc.ReleaseQuarantine(ctx, upActor(ctx), id, dest, files.ConflictFail)
	if err != nil {
		return nil, upErr(err)
	}
	users := s.upNewUsers()
	users.load(ctx, n.CreatedBy, n.ModifiedBy)
	return gen.ReleaseQuarantined200JSONResponse(upNodeDTO(n, authz.PermAllFiles, users)), nil
}

// PurgeQuarantined implements DELETE /admin/quarantine/{node_id}.
func (s *Server) PurgeQuarantined(ctx context.Context, req gen.PurgeQuarantinedRequestObject) (gen.PurgeQuarantinedResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapFilesAccessAll); err != nil {
		return nil, err
	}
	svc, err := s.upFiles()
	if err != nil {
		return nil, err
	}
	if err := s.upKill(); err != nil {
		return nil, err
	}
	id, err := s.upQuarantineItem(ctx, req.NodeId)
	if err != nil {
		return nil, err
	}
	if err := svc.PurgeQuarantine(ctx, upActor(ctx), id); err != nil {
		return nil, upErr(err)
	}
	return gen.PurgeQuarantined204Response{}, nil
}

// ------------------------------------------------------------- purgeProject

// PurgeProject implements POST /admin/projects/{project_id}/purge: it destroys
// every file, version, trash item and quarantined file of a deleted project and
// its index rows. The project row and the audit history stay. The work runs
// inline (index rows and the audit event in one transaction, directories
// removed after the commit) and the Job answers already finished.
func (s *Server) PurgeProject(ctx context.Context, req gen.PurgeProjectRequestObject) (gen.PurgeProjectResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapProjectsManage); err != nil {
		return nil, err
	}
	if _, err := s.requireCapability(ctx, authz.CapFilesAccessAll); err != nil {
		return nil, err
	}
	if err := s.requireStepUp(ctx); err != nil {
		return nil, err
	}
	svc, err := s.upFiles()
	if err != nil {
		return nil, err
	}
	if err := s.upKill(); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	pid := pgtype.UUID{Bytes: req.ProjectId, Valid: true}
	pj, err := s.q.UploadsProjectState(ctx, pid)
	if err != nil {
		return nil, mapErr(err)
	}
	if pj.Status != "deleted" {
		return nil, &ProblemError{Status: 409, Code: "project_not_deleted"}
	}
	if !strings.EqualFold(strings.TrimSpace(req.Body.ConfirmCode), pj.Code) {
		return nil, validation("confirm_code", "mismatch", "Type the project code to confirm")
	}
	p, err := s.requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.verifyOwnPassword(ctx, p, "password", req.Body.Password); err != nil {
		return nil, err
	}
	key := ids.String(pj.StorageKey)
	jobID := ids.NewUUID()
	owner := ids.MustParse(p.User.ID)
	var quarKeys []pgtype.UUID
	var job sqlc.AppJob
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.LockProjectFiles(ctx, key); err != nil {
			return err
		}
		var err error
		if quarKeys, err = q.UploadsProjectPurgeQuarantineKeys(ctx, pid); err != nil {
			return err
		}
		cnt, err := q.CountProjectNodesForPurge(ctx, pid)
		if err != nil {
			return err
		}
		for _, f := range []func(context.Context, pgtype.UUID) error{
			q.UploadsPurgeProjectStars, q.UploadsPurgeProjectRecents, q.UploadsPurgeProjectVersions, q.UploadsPurgeProjectTrash,
			q.UploadsPurgeProjectQuarantine, q.UploadsPurgeProjectUsage, q.UploadsPurgeProjectTransfers, q.UploadsDeleteProjectNodes,
		} {
			if err := f(ctx, pid); err != nil {
				return err
			}
		}
		job, err = q.UploadsInsertFinishedJob(ctx, sqlc.UploadsInsertFinishedJobParams{
			ID: jobID, State: "succeeded", OwnerID: owner, ProjectID: pid, ItemsDone: int32(cnt), ItemsTotal: int32(cnt),
		})
		if err != nil {
			return err
		}
		cid := ""
		if pj.PrimaryClientID.Valid {
			cid = ids.String(pj.PrimaryClientID)
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "project.purged", "success",
			auditlog.Project(ids.String(pid)), auditlog.Client(cid), auditlog.Object("project", ids.String(pid), pj.Code),
			auditlog.Meta("count", cnt)))
	})
	if err != nil {
		return nil, upErr(err)
	}
	// Destructive filesystem steps only after the commit (files package doc).
	rels := []string{"projects/" + key, "deleted/" + key, "trash/" + key, "versions/" + key}
	for _, k := range quarKeys {
		rels = append(rels, "quarantine/"+ids.String(k))
	}
	for _, rel := range rels {
		if err := svc.FS.RemoveAll(rel); err != nil {
			s.logger().Error("project purge: removing storage failed (reconciler reports the orphan)", "path", rel, "err", err)
		}
	}
	s.prop.ProjectChanged(ids.String(pid))
	return gen.PurgeProject202JSONResponse(upJobDTO(job)), nil
}

func upJobDTO(j sqlc.AppJob) gen.Job {
	out := gen.Job{CreatedAt: upTS(j.CreatedAt), Id: upUUID(j.ID), Kind: gen.JobKind(j.Kind), State: gen.JobState(j.State)}
	if j.FinishedAt.Valid {
		t := j.FinishedAt.Time.UTC()
		out.FinishedAt = &t
	}
	out.Progress.ItemsDone, out.Progress.ItemsTotal = int(j.ItemsDone), int(j.ItemsTotal)
	if j.Error.Valid {
		e := j.Error.String
		out.Error = &e
	}
	return out
}
