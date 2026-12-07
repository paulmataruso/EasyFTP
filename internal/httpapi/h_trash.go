// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgtype"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/paulmataruso/easyftp/internal/audit/writer"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/files/paths"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

const upMaxBulk = 500

// upPerms evaluates (and caches) the caller's permissions at a project folder.
type upPerms struct {
	c    *core
	user string
	m    map[string]authz.PermSet
}

func (c *core) upNewPerms(user string) *upPerms {
	return &upPerms{c: c, user: user, m: map[string]authz.PermSet{}}
}

// at returns the permissions at dir of project pid ("/" form); a store error is returned.
func (p *upPerms) at(ctx context.Context, pid pgtype.UUID, dir string) (authz.PermSet, error) {
	k := ids.String(pid) + "|" + dir
	if v, ok := p.m[k]; ok {
		return v, nil
	}
	d, err := p.c.authz.a.Effective(ctx, p.user, ids.String(pid), dir, p.c.now())
	if err != nil {
		return 0, err
	}
	p.m[k] = d.Permissions
	return d.Permissions, nil
}

func upDirOf(p string) string { d, _ := paths.Split(p); return d }

// ListTrash implements GET /trash.
func (s *Server) ListTrash(ctx context.Context, req gen.ListTrashRequestObject) (gen.ListTrashResponseObject, error) {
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
	all := authz.Can(subj, authz.CapFilesAccessAll)
	limit := 50
	if req.Params.Limit != nil {
		limit = *req.Params.Limit
	}
	if limit < 1 || limit > 200 {
		return nil, validation("limit", "out_of_range", "limit must be between 1 and 200")
	}
	var after sqlc.UploadsListTrashParams
	after.Lim = int32(limit)
	if !all {
		after.UserID = ids.MustParse(p.User.ID)
	}
	if req.Params.ProjectId != nil {
		pid := pgtype.UUID{Bytes: *req.Params.ProjectId, Valid: true}
		if _, err := s.authz.ForProject(ctx, ids.String(pid), "/"); err != nil {
			return nil, err
		}
		after.ProjectID = pid
	}
	if req.Params.Cursor != nil && *req.Params.Cursor != "" {
		at, id, err := upDecodeCursor(*req.Params.Cursor)
		if err != nil {
			return nil, err
		}
		after.AfterAt, after.AfterID = at, id
	}
	perms := s.upNewPerms(p.User.ID)
	var rows []sqlc.UploadsListTrashRow
	more := false
fetch:
	for iter := 0; iter < 20; iter++ {
		batch := after
		batch.Lim = int32(limit*2 + 1)
		got, err := s.q.UploadsListTrash(ctx, batch)
		if err != nil {
			return nil, mapErr(err)
		}
		for _, r := range got {
			if !all {
				ps, err := perms.at(ctx, r.ProjectID, upDirOf(r.OriginalPath))
				if err != nil {
					return nil, mapErr(err)
				}
				if !ps.Has(authz.PermDelete) {
					continue
				}
			}
			if len(rows) == limit {
				more = true
				break fetch
			}
			rows = append(rows, r)
		}
		if len(got) < int(batch.Lim) {
			break
		}
		last := got[len(got)-1]
		after.AfterAt, after.AfterID = last.DeletedAt, last.ID
	}
	page := gen.TrashItemPage{Items: []gen.TrashItem{}}
	for _, r := range rows {
		it := gen.TrashItem{
			CanRestore: true, DeletedAt: upTS(r.DeletedAt), Id: upUUID(r.ID), Kind: gen.NodeKind(r.Kind), Name: pathBase(r.OriginalPath),
			OriginalPath: r.OriginalPath, PurgeAfter: upTS(r.PurgeAfter),
			Project: gen.ProjectRef{Id: upUUID(r.ProjectID), Name: r.ProjectName},
		}
		code := r.ProjectCode
		it.Project.Code = &code
		if r.SizeBytes.Valid && r.Kind == "file" {
			v := r.SizeBytes.Int64
			it.SizeBytes = &v
		}
		if r.CorrelationID.Valid {
			cid := openapi_types.UUID(r.CorrelationID.Bytes)
			it.CorrelationId = &cid
		}
		if r.ChildCount > 1 {
			n := int(r.ChildCount)
			it.ChildItemCount = &n
		}
		if r.DeletedBy.Valid {
			un := r.DeletedByUsername.String
			it.DeletedBy = &gen.UserRef{Id: upUUID(r.DeletedBy), DisplayName: r.DeletedByName.String, Username: &un}
		}
		if r.DeletedVia.Valid {
			it.DeletedVia = upChannel(r.DeletedVia.String)
		}
		page.Items = append(page.Items, it)
	}
	if more && len(rows) > 0 {
		last := rows[len(rows)-1]
		cur := upEncodeCursor(last.DeletedAt.Time, last.ID)
		page.NextCursor = &cur
	}
	return gen.ListTrash200JSONResponse(page), nil
}

func pathBase(p string) string { _, n := paths.Split(p); return n }

// RestoreTrashItems implements POST /trash/restore.
func (s *Server) RestoreTrashItems(ctx context.Context, req gen.RestoreTrashItemsRequestObject) (gen.RestoreTrashItemsResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	p, err := s.requireSession(ctx)
	if err != nil {
		return nil, err
	}
	svc, err := s.upFiles()
	if err != nil {
		return nil, err
	}
	if err := s.upKill(); err != nil {
		return nil, err
	}
	b := req.Body
	if b == nil {
		return nil, validation("body", "required", "A body is required")
	}
	if len(b.ItemIds) == 0 || len(b.ItemIds) > upMaxBulk {
		return nil, validation("item_ids", "out_of_range", "between 1 and 500 items are required")
	}
	opts := files.RestoreOpts{Conflict: files.ConflictFail}
	need := authz.PermDelete
	if b.Conflict != nil {
		switch *b.Conflict {
		case gen.TrashRestoreRequestConflictKeepBoth:
			opts.Conflict = files.ConflictKeepBoth
		case gen.TrashRestoreRequestConflictReplace:
			opts.Conflict = files.ConflictReplace
			need |= authz.PermOverwrite
		case gen.TrashRestoreRequestConflictFail:
		default:
			return nil, validation("conflict", "invalid", "must be fail, keep_both or replace")
		}
	}
	perms := s.upNewPerms(p.User.ID)
	var destProject pgtype.UUID
	var destDir string
	if b.DestinationFolderId != nil {
		d, err := svc.Get(ctx, pgtype.UUID{Bytes: *b.DestinationFolderId, Valid: true})
		if err != nil || d.Kind != "dir" {
			return nil, errNotFound()
		}
		if b.DestinationProjectId != nil && *b.DestinationProjectId != upUUID(d.ProjectID) {
			return nil, errNotFound()
		}
		ps, err := perms.at(ctx, d.ProjectID, d.Path)
		if err != nil {
			return nil, mapErr(err)
		}
		if !ps.Has(authz.PermUpload) {
			return nil, s.authz.deny(ctx, "restore_destination")
		}
		opts.DestFolderID, destProject, destDir = d.ID, d.ProjectID, d.Path
	}
	_ = destDir

	type slot struct {
		id  pgtype.UUID
		res *files.ItemResult
		ok  bool
	}
	slots := make([]slot, 0, len(b.ItemIds))
	var todo []pgtype.UUID
	seen := map[pgtype.UUID]bool{}
	add := func(id pgtype.UUID) {
		if !seen[id] {
			seen[id] = true
			todo = append(todo, id)
		}
	}
	for _, raw := range b.ItemIds {
		id := pgtype.UUID{Bytes: raw, Valid: true}
		sl := slot{id: id}
		it, err := svc.GetTrashItem(ctx, id)
		allowed := false
		if err == nil && !it.RestoredAt.Valid && !it.PurgedAt.Valid {
			ps, perr := perms.at(ctx, it.ProjectID, upDirOf(it.OriginalPath))
			if perr != nil {
				return nil, mapErr(perr)
			}
			allowed = ps.Has(need) && (!destProject.Valid || destProject == it.ProjectID)
		}
		if !allowed {
			// Items the caller cannot see always report not_found.
			sl.res = &files.ItemResult{ID: id, Status: "failed", Code: files.CodeNotFound}
		} else {
			add(id)
			sl.ok = true
			if it.Kind == "dir" && it.CorrelationID.Valid && !opts.DestFolderID.Valid {
				// A protocol folder delete: the items deleted below it go with it.
				kids, err := s.q.UploadsTrashDescendants(ctx, sqlc.UploadsTrashDescendantsParams{
					CorrelationID: it.CorrelationID, ProjectID: it.ProjectID, Prefix: it.OriginalPath})
				if err != nil {
					return nil, mapErr(err)
				}
				for _, k := range kids {
					add(k)
				}
			}
		}
		slots = append(slots, sl)
	}
	a := upActor(ctx)
	var bulk files.BulkResult
	if len(todo) > 0 {
		bulk = svc.Restore(ctx, a, todo, opts)
	} else {
		bulk.CorrelationID = ids.New()
	}
	byID := map[pgtype.UUID]files.ItemResult{}
	for _, r := range bulk.Results {
		var we *writer.Error
		if errors.As(r.Err, &we) {
			return nil, upErr(r.Err) // audit store failure: fail closed for the whole request
		}
		byID[r.ID] = r
	}
	users := s.upNewUsers()
	out := gen.BulkResult{CorrelationId: mustUUID2(bulk.CorrelationID), Results: []gen.BulkItemResult{}}
	emit := func(id pgtype.UUID, r files.ItemResult) error {
		bi := gen.BulkItemResult{Id: upUUID(id), Status: gen.BulkItemResultStatus(r.Status)}
		if r.Code != "" {
			c := r.Code
			bi.Code = &c
		}
		if r.Node != nil {
			users.load(ctx, r.Node.CreatedBy, r.Node.ModifiedBy)
			ps, err := perms.at(ctx, r.Node.ProjectID, upDirOf(r.Node.Path))
			if err != nil {
				return err
			}
			n := upNodeDTO(*r.Node, ps, users)
			bi.Node = &n
		}
		out.Results = append(out.Results, bi)
		return nil
	}
	for _, sl := range slots {
		r := byID[sl.id]
		if !sl.ok {
			r = *sl.res
		} else if r.ID == (pgtype.UUID{}) {
			r = files.ItemResult{ID: sl.id, Status: "failed", Code: files.CodeNotFound}
		}
		if err := emit(sl.id, r); err != nil {
			return nil, mapErr(err)
		}
		delete(byID, sl.id)
	}
	// Items restored together with a requested folder.
	for _, id := range todo {
		if r, ok := byID[id]; ok {
			if err := emit(id, r); err != nil {
				return nil, mapErr(err)
			}
		}
	}
	return gen.RestoreTrashItems200JSONResponse(out), nil
}

func mustUUID2(s string) gen.Uuid {
	u, _ := ids.Parse(s)
	return gen.Uuid(u.Bytes)
}

// PurgeTrashItem implements DELETE /trash/items/{trash_item_id}.
func (s *Server) PurgeTrashItem(ctx context.Context, req gen.PurgeTrashItemRequestObject) (gen.PurgeTrashItemResponseObject, error) {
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
	if err := svc.PurgeTrash(ctx, upActor(ctx), pgtype.UUID{Bytes: req.TrashItemId, Valid: true}); err != nil {
		return nil, upErr(err)
	}
	return gen.PurgeTrashItem204Response{}, nil
}
