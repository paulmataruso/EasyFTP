// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// Stars, recents and search: personal and cross-project listings. Every item
// is re-authorized on read: the query is scoped to projects the caller may
// list, and rows hidden by folder rules are dropped.

// StarNode implements PUT /nodes/{node_id}/star.
func (s *Server) StarNode(ctx context.Context, req gen.StarNodeRequestObject) (gen.StarNodeResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	svc, n, _, err := s.filesLoadNode(ctx, req.NodeId, authz.PermList)
	if err != nil {
		return nil, err
	}
	uid, err := filesCallerID(ctx)
	if err != nil {
		return nil, err
	}
	if err := svc.Star(ctx, uid, n.ID); err != nil {
		return nil, mapErr(store.MapError(err))
	}
	return gen.StarNode204Response{}, nil
}

// UnstarNode implements DELETE /nodes/{node_id}/star.
func (s *Server) UnstarNode(ctx context.Context, req gen.UnstarNodeRequestObject) (gen.UnstarNodeResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	svc, n, _, err := s.filesLoadNode(ctx, req.NodeId, authz.PermList)
	if err != nil {
		return nil, err
	}
	uid, err := filesCallerID(ctx)
	if err != nil {
		return nil, err
	}
	if err := svc.Unstar(ctx, uid, n.ID); err != nil {
		return nil, mapErr(store.MapError(err))
	}
	return gen.UnstarNode204Response{}, nil
}

func filesCallerID(ctx context.Context) (pgtype.UUID, error) {
	p, ok := ctx.Value(keySubject).(*subjectCache)
	if !ok {
		return pgtype.UUID{}, errUnauthenticated()
	}
	id, err := ids.Parse(p.userID)
	if err != nil {
		return pgtype.UUID{}, errNotFound()
	}
	return id, nil
}

// filesScope is the set of projects the caller may list in, optionally
// narrowed to one project (which must then be authorized, else 404).
func (s *Server) filesScope(ctx context.Context, ev *filesEval, filter *openapi_types.UUID) ([]pgtype.UUID, error) {
	if filter != nil {
		pid := filesPG(*filter)
		if _, err := s.authz.RequireProject(ctx, ids.String(pid), "/", authz.PermList); err != nil {
			return nil, err
		}
		return []pgtype.UUID{pid}, nil
	}
	subj, err := s.subject(ctx)
	if err != nil {
		return nil, mapErr(err)
	}
	every := authz.Can(subj, authz.CapFilesAccessAll)
	uid, err := filesCallerID(ctx)
	if err != nil {
		return nil, err
	}
	cands, err := s.q.FilesCandidateProjects(ctx, sqlc.FilesCandidateProjectsParams{Every: every, UserID: uid})
	if err != nil {
		return nil, mapErr(err)
	}
	if every {
		return cands, nil
	}
	out := make([]pgtype.UUID, 0, len(cands))
	for _, pid := range cands {
		ok, err := ev.has(pid, "/", authz.PermList)
		if err != nil {
			return nil, mapErr(err)
		}
		if ok {
			out = append(out, pid)
		}
	}
	return out, nil
}

func filesPageSize(l *int) int32 {
	if l == nil || *l <= 0 {
		return files.DefaultPageSize
	}
	if *l > files.MaxPageSize {
		return files.MaxPageSize
	}
	return int32(*l)
}

func filesTSCursor(c *string) (pgtype.Timestamptz, pgtype.UUID, error) {
	if c == nil || *c == "" {
		return pgtype.Timestamptz{}, pgtype.UUID{}, nil
	}
	k, id, err := filesDecCursor(*c)
	if err != nil {
		return pgtype.Timestamptz{}, pgtype.UUID{}, validation("cursor", "invalid", "The cursor is not valid")
	}
	us, err := strconv.ParseInt(k, 10, 64)
	if err != nil {
		return pgtype.Timestamptz{}, pgtype.UUID{}, validation("cursor", "invalid", "The cursor is not valid")
	}
	return pgtype.Timestamptz{Time: time.UnixMicro(us).UTC(), Valid: true}, id, nil
}

func filesTSKey(t pgtype.Timestamptz) string { return strconv.FormatInt(t.Time.UnixMicro(), 10) }

// filesLocated maps a row to the node plus its location and project.
func (m *filesMapper) located(n files.Node) (gen.Node, gen.ProjectRef, string, bool, error) {
	gn, ok, err := m.node(n)
	if err != nil || !ok {
		return gn, gen.ProjectRef{}, "", false, err
	}
	pr, err := m.projectRef(n.ProjectID)
	if err != nil {
		return gn, pr, "", false, err
	}
	return gn, pr, filesLocation(n.Path), true, nil
}

// ListStarred implements GET /starred.
func (s *Server) ListStarred(ctx context.Context, req gen.ListStarredRequestObject) (gen.ListStarredResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireSession(ctx); err != nil {
		return nil, err
	}
	svc, err := s.filesSvc(ctx)
	if err != nil {
		return nil, err
	}
	ev, err := s.filesEvaluator(ctx)
	if err != nil {
		return nil, err
	}
	scope, err := s.filesScope(ctx, ev, req.Params.ProjectId)
	if err != nil {
		return nil, err
	}
	ts, afterID, err := filesTSCursor(req.Params.Cursor)
	if err != nil {
		return nil, err
	}
	uid, err := filesCallerID(ctx)
	if err != nil {
		return nil, err
	}
	size := filesPageSize(req.Params.Limit)
	rows, err := sqlc.New(svc.DB).FilesListStarred(ctx, sqlc.FilesListStarredParams{UserID: uid, ProjectIds: scope, AfterTs: ts, AfterID: afterID, Lim: size + 1})
	if err != nil {
		return nil, mapErr(store.MapError(err))
	}
	next := ""
	if int32(len(rows)) > size {
		rows = rows[:size]
		last := rows[len(rows)-1]
		next = filesEncCursor(filesTSKey(last.StarredAt), last.AppFileNode.ID)
	}
	nodes := make([]files.Node, len(rows))
	for i, r := range rows {
		nodes[i] = r.AppFileNode
	}
	m, err := s.filesMapper(ctx, svc, ev)
	if err != nil {
		return nil, err
	}
	if err := m.prepare(nodes); err != nil {
		return nil, mapErr(err)
	}
	out := gen.StarredItemPage{Items: make([]gen.StarredItem, 0, len(rows))}
	for _, r := range rows {
		gn, pr, loc, ok, err := m.located(r.AppFileNode)
		if err != nil {
			return nil, mapErr(err)
		}
		if !ok {
			continue
		}
		it := gen.StarredItem{Node: gn, Project: pr, Location: loc}
		if r.StarredAt.Valid {
			it.StarredAt = ptr(r.StarredAt.Time.UTC())
		}
		out.Items = append(out.Items, it)
	}
	if next != "" {
		out.NextCursor = &next
	}
	return gen.ListStarred200JSONResponse(out), nil
}

func filesRecentAction(a pgtype.Text) gen.RecentItemAction {
	switch strings.ToLower(a.String) {
	case "upload", "uploaded":
		return gen.RecentItemActionUploaded
	case "create", "created":
		return gen.RecentItemActionCreated
	case "rename", "renamed":
		return gen.RecentItemActionRenamed
	case "move", "moved":
		return gen.RecentItemActionMoved
	case "restore", "restored":
		return gen.RecentItemActionRestored
	}
	return gen.RecentItemActionModified
}

// ListRecent implements GET /recent.
func (s *Server) ListRecent(ctx context.Context, req gen.ListRecentRequestObject) (gen.ListRecentResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireSession(ctx); err != nil {
		return nil, err
	}
	svc, err := s.filesSvc(ctx)
	if err != nil {
		return nil, err
	}
	ev, err := s.filesEvaluator(ctx)
	if err != nil {
		return nil, err
	}
	scope, err := s.filesScope(ctx, ev, req.Params.ProjectId)
	if err != nil {
		return nil, err
	}
	ts, afterID, err := filesTSCursor(req.Params.Cursor)
	if err != nil {
		return nil, err
	}
	uid, err := filesCallerID(ctx)
	if err != nil {
		return nil, err
	}
	size := filesPageSize(req.Params.Limit)
	rows, err := sqlc.New(svc.DB).FilesListRecent(ctx, sqlc.FilesListRecentParams{UserID: uid, ProjectIds: scope, AfterTs: ts, AfterID: afterID, Lim: size + 1})
	if err != nil {
		return nil, mapErr(store.MapError(err))
	}
	next := ""
	if int32(len(rows)) > size {
		rows = rows[:size]
		last := rows[len(rows)-1]
		next = filesEncCursor(filesTSKey(last.RecentAt), last.AppFileNode.ID)
	}
	nodes := make([]files.Node, len(rows))
	for i, r := range rows {
		nodes[i] = r.AppFileNode
	}
	m, err := s.filesMapper(ctx, svc, ev)
	if err != nil {
		return nil, err
	}
	if err := m.prepare(nodes); err != nil {
		return nil, mapErr(err)
	}
	out := gen.RecentItemPage{Items: make([]gen.RecentItem, 0, len(rows))}
	for _, r := range rows {
		gn, pr, loc, ok, err := m.located(r.AppFileNode)
		if err != nil {
			return nil, mapErr(err)
		}
		if !ok {
			continue
		}
		out.Items = append(out.Items, gen.RecentItem{Node: gn, Project: pr, Location: loc, At: r.RecentAt.Time.UTC(),
			Action: filesRecentAction(r.RecentAction)})
	}
	if next != "" {
		out.NextCursor = &next
	}
	return gen.ListRecent200JSONResponse(out), nil
}

// SearchNodes implements GET /search.
func (s *Server) SearchNodes(ctx context.Context, req gen.SearchNodesRequestObject) (gen.SearchNodesResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireSession(ctx); err != nil {
		return nil, err
	}
	svc, err := s.filesSvc(ctx)
	if err != nil {
		return nil, err
	}
	q := ""
	if req.Params.Q != nil {
		q = strings.TrimSpace(*req.Params.Q)
	}
	if q == "" {
		return nil, validation("q", "required", "A search term is required")
	}
	if len([]rune(q)) > 200 {
		return nil, validation("q", "too_long", "The search term is too long")
	}
	prm := sqlc.FilesSearchNodesParams{Q: strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q)}
	if req.Params.Kind != nil {
		if !req.Params.Kind.Valid() {
			return nil, validation("kind", "invalid", "Unknown kind")
		}
		prm.Kind = pgtype.Text{String: string(*req.Params.Kind), Valid: true}
	}
	if req.Params.Cursor != nil && *req.Params.Cursor != "" {
		fold, id, err := filesDecCursor(*req.Params.Cursor)
		if err != nil {
			return nil, validation("cursor", "invalid", "The cursor is not valid")
		}
		prm.AfterFold, prm.AfterID = pgtype.Text{String: fold, Valid: true}, id
	}
	ev, err := s.filesEvaluator(ctx)
	if err != nil {
		return nil, err
	}
	// Scoped by granted projects in the query itself, never post-filtered by project.
	if prm.ProjectIds, err = s.filesScope(ctx, ev, req.Params.ProjectId); err != nil {
		return nil, err
	}
	size := filesPageSize(req.Params.Limit)
	prm.Lim = size + 1
	out := gen.SearchResultPage{Items: []gen.SearchResult{}}
	if len(prm.ProjectIds) == 0 {
		return gen.SearchNodes200JSONResponse(out), nil
	}
	rows, err := sqlc.New(svc.DB).FilesSearchNodes(ctx, prm)
	if err != nil {
		return nil, mapErr(store.MapError(err))
	}
	next := ""
	if int32(len(rows)) > size {
		rows = rows[:size]
		last := rows[len(rows)-1]
		next = filesEncCursor(last.NameFold, last.ID)
	}
	m, err := s.filesMapper(ctx, svc, ev)
	if err != nil {
		return nil, err
	}
	if err := m.prepare(rows); err != nil {
		return nil, mapErr(err)
	}
	for _, r := range rows {
		gn, pr, loc, ok, err := m.located(r)
		if err != nil {
			return nil, mapErr(err)
		}
		if ok { // folder rules may still hide a row inside a granted project
			out.Items = append(out.Items, gen.SearchResult{Node: gn, Project: pr, Location: loc})
		}
	}
	if next != "" {
		out.NextCursor = &next
	}
	return gen.SearchNodes200JSONResponse(out), nil
}
