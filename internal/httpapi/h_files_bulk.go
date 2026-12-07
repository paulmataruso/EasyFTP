// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// Bulk operations (move, copy, delete) and jobs.
//
// The spec documents only a 200 BulkResult for these operations and the
// generated response types cannot express a 202 with a Job, so large
// selections are processed synchronously in the request (the storage core runs
// one transaction per item, so a long request makes progress that survives a
// client disconnect only for already-finished items). getJob and cancelJob
// read and cancel app.jobs rows owned by the caller; the rows are produced by
// background producers (restore, purge, zip preparation).

const filesMaxBulk = 1000

type filesBulkKind int

const (
	filesBulkMove filesBulkKind = iota
	filesBulkCopy
	filesBulkDelete
)

// filesCanAct is the permission test at the source for one operation.
func filesCanAct(kind filesBulkKind, d authz.Decision) bool {
	switch kind {
	case filesBulkMove:
		return d.Has(authz.PermRename | authz.PermDelete)
	case filesBulkCopy:
		return d.Has(authz.PermCopy) || d.Has(authz.PermDownload)
	}
	return d.Has(authz.PermDelete)
}

func filesDedupe(in []openapi_types.UUID) ([]pgtype.UUID, error) {
	if len(in) == 0 || len(in) > filesMaxBulk {
		return nil, validation("node_ids", "invalid", "Provide between 1 and 1000 items")
	}
	seen := map[pgtype.UUID]bool{}
	out := make([]pgtype.UUID, 0, len(in))
	for _, u := range in {
		id := filesPG(u)
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out, nil
}

// filesBulk authorizes every item, runs the allowed ones through the storage
// core and merges the per-item results in request order. Items the caller
// cannot see (or may not act on) report not_found.
func (s *Server) filesBulk(ctx context.Context, kind filesBulkKind, nodeIDs []openapi_types.UUID, req *gen.NodeOperationRequest) (gen.BulkResult, error) {
	if _, err := s.requireSession(ctx); err != nil { // records the decision; each item is authorized below
		return gen.BulkResult{}, err
	}
	svc, err := s.filesSvc(ctx)
	if err != nil {
		return gen.BulkResult{}, err
	}
	ids_, err := filesDedupe(nodeIDs)
	if err != nil {
		return gen.BulkResult{}, err
	}
	if err := s.filesKill(); err != nil {
		return gen.BulkResult{}, err
	}
	ev, err := s.filesEvaluator(ctx)
	if err != nil {
		return gen.BulkResult{}, err
	}
	rows, err := sqlc.New(svc.DB).ListNodesByIDs(ctx, ids_)
	if err != nil {
		return gen.BulkResult{}, mapErr(err)
	}
	byID := map[pgtype.UUID]files.Node{}
	for _, n := range rows {
		byID[n.ID] = n
	}

	// Destination (move and copy).
	mr := files.MoveRequest{Conflict: files.ConflictFail}
	var destFolder *files.Node
	var destProj pgtype.UUID
	if kind != filesBulkDelete {
		if req.Conflict != nil {
			switch *req.Conflict {
			case gen.ConflictPolicyFail, gen.ConflictPolicyKeepBoth, gen.ConflictPolicyReplace, gen.ConflictPolicySkip:
				mr.Conflict = files.Conflict(*req.Conflict)
			default:
				return gen.BulkResult{}, validation("conflict", "invalid", "Unknown conflict policy")
			}
		}
		destProj = filesPGPtr(req.DestinationProjectId)
		if req.DestinationFolderId != nil {
			f, err := svc.Get(ctx, filesPG(*req.DestinationFolderId))
			if err != nil || f.Kind != "dir" {
				return gen.BulkResult{}, s.authz.deny(ctx, "destination")
			}
			if destProj.Valid && destProj != f.ProjectID {
				return gen.BulkResult{}, validation("destination_folder_id", "invalid", "The folder is not in the destination project")
			}
			destProj, destFolder = f.ProjectID, &f
			mr.DestFolderID = f.ID
		}
		mr.DestProjectID = destProj
	}
	destPath := "/"
	if destFolder != nil {
		destPath = destFolder.Path
	}

	results := make(map[pgtype.UUID]gen.BulkItemResult, len(ids_))
	var allowed []pgtype.UUID
	notFound := func(id pgtype.UUID) {
		results[id] = gen.BulkItemResult{Id: gen.Uuid(id.Bytes), Status: gen.BulkItemResultStatusFailed, Code: ptr("not_found")}
	}
	destChecked := map[pgtype.UUID]bool{}
	for _, id := range ids_ {
		n, ok := byID[id]
		if !ok {
			notFound(id)
			continue
		}
		d, err := ev.at(n.ProjectID, n.Path)
		if err != nil {
			return gen.BulkResult{}, mapErr(err)
		}
		if !d.Visible() || !filesCanAct(kind, d) {
			notFound(id)
			continue
		}
		if kind != filesBulkDelete {
			dp := destProj
			if !dp.Valid {
				dp = n.ProjectID
			}
			dd, err := ev.at(dp, destPath)
			if err != nil {
				return gen.BulkResult{}, mapErr(err)
			}
			if !dd.Visible() { // the destination itself is not visible: 404 for the request
				return gen.BulkResult{}, s.authz.deny(ctx, "destination")
			}
			destChecked[dp] = true
			need := authz.PermUpload
			if n.Kind == "dir" {
				need = authz.PermCreateDirs
			}
			if !dd.Has(need) {
				notFound(id)
				continue
			}
		}
		allowed = append(allowed, id)
	}

	var corr string
	if len(allowed) > 0 {
		a := filesActor(ctx)
		var res files.BulkResult
		switch kind {
		case filesBulkDelete:
			res = svc.Delete(ctx, a, allowed)
		case filesBulkMove:
			mr.NodeIDs = allowed
			res = svc.Move(ctx, a, mr)
		default:
			mr.NodeIDs = allowed
			res = svc.Copy(ctx, a, mr)
		}
		corr = res.CorrelationID
		for _, r := range res.Results {
			results[r.ID] = s.filesItem(ctx, svc, ev, r, kind)
		}
	}
	if corr == "" {
		corr = ids.New()
	}
	cid, err := ids.Parse(corr)
	if err != nil {
		cid = ids.NewUUID()
	}
	out := gen.BulkResult{CorrelationId: gen.Uuid(cid.Bytes), Results: make([]gen.BulkItemResult, 0, len(ids_))}
	for _, id := range ids_ {
		out.Results = append(out.Results, results[id])
	}
	return out, nil
}

func (s *Server) filesItem(ctx context.Context, svc *files.Service, ev *filesEval, r files.ItemResult, kind filesBulkKind) gen.BulkItemResult {
	it := gen.BulkItemResult{Id: gen.Uuid(r.ID.Bytes), Status: gen.BulkItemResultStatus(r.Status)}
	if r.Code != "" {
		it.Code = ptr(r.Code)
	}
	if r.Status == "failed" && r.Code == "" {
		it.Code = ptr(files.Code(r.Err))
	}
	if r.TrashItemID.Valid {
		it.TrashItemId = filesUUIDPtr(r.TrashItemID)
	}
	if r.Node != nil && r.Status == "ok" {
		if kind != filesBulkDelete {
			action := "moved"
			if kind == filesBulkCopy {
				action = "created"
			}
			filesTouch(ctx, svc, r.Node.ID, action)
		}
		if gn, err := s.filesOneNode(ctx, svc, *r.Node); err == nil {
			it.Node = &gn
		}
	}
	return it
}

// MoveNodes implements POST /node-operations/move.
func (s *Server) MoveNodes(ctx context.Context, req gen.MoveNodesRequestObject) (gen.MoveNodesResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if req.Body == nil {
		markDecided(ctx)
		return nil, validation("body", "required", "A request body is required")
	}
	res, err := s.filesBulk(ctx, filesBulkMove, req.Body.NodeIds, req.Body)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.MoveNodes200JSONResponse(res), nil
}

// CopyNodes implements POST /node-operations/copy.
func (s *Server) CopyNodes(ctx context.Context, req gen.CopyNodesRequestObject) (gen.CopyNodesResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if req.Body == nil {
		markDecided(ctx)
		return nil, validation("body", "required", "A request body is required")
	}
	res, err := s.filesBulk(ctx, filesBulkCopy, req.Body.NodeIds, req.Body)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.CopyNodes200JSONResponse(res), nil
}

// DeleteNodes implements POST /node-operations/delete.
func (s *Server) DeleteNodes(ctx context.Context, req gen.DeleteNodesRequestObject) (gen.DeleteNodesResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if req.Body == nil {
		markDecided(ctx)
		return nil, validation("body", "required", "A request body is required")
	}
	res, err := s.filesBulk(ctx, filesBulkDelete, req.Body.NodeIds, nil)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.DeleteNodes200JSONResponse(res), nil
}

// ---------------------------------------------------------------- jobs

func filesJob(j sqlc.AppJob) gen.Job {
	out := gen.Job{Id: gen.Uuid(j.ID.Bytes), Kind: gen.JobKind(j.Kind), State: gen.JobState(j.State), CreatedAt: j.CreatedAt.Time.UTC()}
	out.Progress.ItemsDone, out.Progress.ItemsTotal = int(j.ItemsDone), int(j.ItemsTotal)
	if j.BytesDone.Valid {
		out.Progress.BytesDone = ptr(j.BytesDone.Int64)
	}
	if j.BytesTotal.Valid {
		out.Progress.BytesTotal = ptr(j.BytesTotal.Int64)
	}
	if j.Error.Valid {
		out.Error = ptr(j.Error.String)
	}
	if j.FinishedAt.Valid {
		out.FinishedAt = ptr(j.FinishedAt.Time.UTC())
	}
	if len(j.Result) > 0 {
		var br gen.BulkResult
		if json.Unmarshal(j.Result, &br) == nil {
			out.Result = &br
		}
	}
	return out
}

// GetJob implements GET /jobs/{job_id}: the owner only, 404 for everyone else.
func (s *Server) GetJob(ctx context.Context, req gen.GetJobRequestObject) (gen.GetJobResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireSession(ctx); err != nil {
		return nil, err
	}
	uid, err := filesCallerID(ctx)
	if err != nil {
		return nil, err
	}
	j, err := s.q.FilesGetJob(ctx, sqlc.FilesGetJobParams{ID: filesPG(req.JobId), OwnerID: uid})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, s.authz.deny(ctx, "job")
		}
		return nil, mapErr(err)
	}
	return gen.GetJob200JSONResponse(filesJob(j)), nil
}

// CancelJob implements DELETE /jobs/{job_id}: the owner only. A queued job is
// cancelled at once, a running one is flagged for its worker; a finished job is
// returned unchanged.
func (s *Server) CancelJob(ctx context.Context, req gen.CancelJobRequestObject) (gen.CancelJobResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireSession(ctx); err != nil {
		return nil, err
	}
	uid, err := filesCallerID(ctx)
	if err != nil {
		return nil, err
	}
	prm := sqlc.FilesCancelJobParams{ID: filesPG(req.JobId), OwnerID: uid}
	j, err := s.q.FilesCancelJob(ctx, prm)
	if errors.Is(err, pgx.ErrNoRows) { // missing, someone else's, or already finished
		j, err = s.q.FilesGetJob(ctx, sqlc.FilesGetJobParams{ID: prm.ID, OwnerID: uid})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, s.authz.deny(ctx, "job")
		}
	}
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.CancelJob202JSONResponse(filesJob(j)), nil
}
