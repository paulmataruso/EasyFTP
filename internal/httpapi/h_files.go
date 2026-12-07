// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/paulmataruso/easyftp/internal/audit/killswitch"
	"github.com/paulmataruso/easyftp/internal/audit/writer"
	"github.com/paulmataruso/easyftp/internal/auditlog"
	"github.com/paulmataruso/easyftp/internal/authn"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/files/paths"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/preview"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// This file holds the shared toolkit of the files handlers (h_files_*.go) and
// the browse operations: listNodes, getNodeByPath, getNode, createFolder,
// renameNode, checkNames. The storage core (internal/files) does no
// authorization: every handler authorizes first, then calls the service.

// ---------------------------------------------------------------- plumbing

// filesSvc returns the storage service or 503 `unavailable`. It records an
// authorization decision first so the guard does not turn the 503 into a 500.
func (s *Server) filesSvc(ctx context.Context) (*files.Service, error) {
	if s.d.Ext.Files == nil {
		markDecided(ctx)
		return nil, unavailable()
	}
	return s.d.Ext.Files, nil
}

// filesKill answers 503 audit_unavailable while the audit kill switch is tripped
// (every file mutation and download is refused).
func (s *Server) filesKill() error {
	if s.d.Kill != nil && killswitch.Ready(s.d.Kill) != nil {
		return &ProblemError{Status: http.StatusServiceUnavailable, Code: "audit_unavailable", RetryAfterSeconds: 5}
	}
	return nil
}

// filesActor is the storage-core actor of the request.
func filesActor(ctx context.Context) files.Actor {
	r := auditlog.FromContext(ctx)
	a := files.Actor{Source: "web", IP: r.IP, UserAgent: r.UserAgent, SessionRef: r.SessionID, RequestID: r.RequestID}
	if r.Actor != nil {
		a.UserID, a.Username, a.Role = r.Actor.UserID, r.Actor.Username, r.Actor.Role
		if a.Role == "" {
			a.Role = r.Actor.Kind
		}
	}
	return a
}

// nameRuleDetail is the plain-language reason for a rejected name or path ("" = use the generic one).
func nameRuleDetail(rule string) string {
	switch rule {
	case paths.RuleTooLong:
		return fmt.Sprintf("Names can be up to %d characters.", paths.MaxNameBytes)
	case paths.RulePathTooLong:
		return "That path is too long. Use shorter folder or file names."
	case paths.RuleTooDeep:
		return fmt.Sprintf("Folders can be nested up to %d levels deep.", paths.MaxDepth)
	case paths.RuleEmpty:
		return "Enter a name."
	case paths.RuleTrailing, paths.RuleLeadingSpace:
		return "Names can't start with a space or end with a space or a dot."
	}
	return ""
}

// filesErr maps storage-core errors to problems.
func filesErr(err error) error {
	if err == nil {
		return nil
	}
	var pe *ProblemError
	if errors.As(err, &pe) {
		return err
	}
	if errors.Is(err, writer.ErrStore) || errors.Is(err, writer.ErrInvalidEvent) || errors.Is(err, writer.ErrNoTx) {
		return &ProblemError{Status: http.StatusServiceUnavailable, Code: "audit_unavailable", RetryAfterSeconds: 5}
	}
	switch files.Code(err) {
	case files.CodeNotFound:
		return errNotFound()
	case files.CodeNameConflict:
		return &ProblemError{Status: http.StatusConflict, Code: "name_conflict"}
	case files.CodeNameInvalid:
		p := &ProblemError{Status: http.StatusBadRequest, Code: "name_invalid"}
		var ne *paths.NameError
		if errors.As(err, &ne) {
			p.Metadata = map[string]any{"rule": ne.Rule}
			p.Detail = nameRuleDetail(ne.Rule)
		}
		return p
	case files.CodeParentMissing:
		return &ProblemError{Status: http.StatusConflict, Code: files.CodeParentMissing}
	case files.CodeNotFolder, files.CodeInvalidRequest:
		return &ProblemError{Status: http.StatusBadRequest, Code: "validation_failed", Detail: "The request is not valid for this item"}
	case files.CodeInvalidMove:
		return &ProblemError{Status: http.StatusConflict, Code: files.CodeInvalidMove}
	case files.CodeSymlink:
		return &ProblemError{Status: http.StatusBadRequest, Code: files.CodeSymlink}
	case files.CodeScanHold:
		return &ProblemError{Status: http.StatusConflict, Code: "scan_pending"}
	}
	return mapErr(err)
}

func filesPG(u openapi_types.UUID) pgtype.UUID { return pgtype.UUID{Bytes: u, Valid: true} }

func filesPGPtr(u *openapi_types.UUID) pgtype.UUID {
	if u == nil {
		return pgtype.UUID{}
	}
	return filesPG(*u)
}

func filesUUIDPtr(u pgtype.UUID) *openapi_types.UUID {
	if !u.Valid {
		return nil
	}
	v := openapi_types.UUID(u.Bytes)
	return &v
}

// filesDenyNode records a decision and answers the uniform 404 for a node that
// is missing or not permitted.
func (s *Server) filesDenyNode(ctx context.Context) error {
	markDecided(ctx)
	return s.authz.deny(ctx, "node")
}

// filesLoadNode loads a node and authorizes the caller on it (project
// permission need at the node's path). Missing and denied are both 404.
func (s *Server) filesLoadNode(ctx context.Context, id openapi_types.UUID, need authz.PermSet) (*files.Service, files.Node, authz.Decision, error) {
	svc, err := s.filesSvc(ctx)
	if err != nil {
		return nil, files.Node{}, authz.Decision{}, err
	}
	n, err := svc.Get(ctx, filesPG(id))
	if err != nil {
		if files.Code(err) == files.CodeNotFound {
			return nil, files.Node{}, authz.Decision{}, s.filesDenyNode(ctx)
		}
		markDecided(ctx)
		return nil, files.Node{}, authz.Decision{}, filesErr(err)
	}
	d, err := s.authz.RequireProject(ctx, ids.String(n.ProjectID), n.Path, need)
	if err != nil {
		return nil, files.Node{}, authz.Decision{}, err
	}
	return svc, n, d, nil
}

// filesEval evaluates the caller's permissions at many paths with one
// snapshot per project. It records no decision: callers have already
// authorized (RequireProject or requireSession).
type filesEval struct {
	s     *Server
	ctx   context.Context
	uid   string
	now   time.Time
	snaps map[pgtype.UUID]*authz.Snapshot
	miss  map[pgtype.UUID]bool
}

func (s *Server) filesEvaluator(ctx context.Context) (*filesEval, error) {
	u, ok := authn.UserFromContext(ctx)
	if !ok {
		return nil, errUnauthenticated()
	}
	return &filesEval{s: s, ctx: ctx, uid: u.ID, now: s.now(), snaps: map[pgtype.UUID]*authz.Snapshot{}, miss: map[pgtype.UUID]bool{}}, nil
}

// at is the Decision at (project, path); an unknown project is an empty one.
func (e *filesEval) at(pid pgtype.UUID, p string) (authz.Decision, error) {
	if e.miss[pid] {
		return authz.Decision{}, nil
	}
	snap := e.snaps[pid]
	if snap == nil {
		sn, err := e.s.authz.a.Store.LoadSnapshot(e.ctx, e.uid, ids.String(pid))
		if err != nil {
			if errors.Is(err, authz.ErrNotFound) {
				e.miss[pid] = true
				return authz.Decision{}, nil
			}
			return authz.Decision{}, err
		}
		snap = &sn
		e.snaps[pid] = snap
	}
	return authz.Evaluate(*snap, p, e.now), nil
}

// has reports whether the caller holds need at (project, path).
func (e *filesEval) has(pid pgtype.UUID, p string, need authz.PermSet) (bool, error) {
	d, err := e.at(pid, p)
	if err != nil {
		return false, err
	}
	return d.Has(need), nil
}

func filesPerms(d authz.Decision) []gen.Permission {
	names := d.Permissions.Names()
	out := make([]gen.Permission, 0, len(names))
	for _, n := range names {
		out = append(out, gen.Permission(n))
	}
	return out
}

// ---------------------------------------------------------------- node mapping

// filesMapper turns index rows into API nodes with the caller's permissions,
// star flag, attribution and the scan-gate state. Build one per request.
type filesMapper struct {
	s       *Server
	ctx     context.Context
	svc     *files.Service
	ev      *filesEval
	uid     pgtype.UUID
	users   map[pgtype.UUID]gen.UserRef
	starred map[pgtype.UUID]bool
	proj    map[pgtype.UUID]gen.ProjectRef
}

func (s *Server) filesMapper(ctx context.Context, svc *files.Service, ev *filesEval) (*filesMapper, error) {
	u, ok := authn.UserFromContext(ctx)
	if !ok {
		return nil, errUnauthenticated()
	}
	uid, err := ids.Parse(u.ID)
	if err != nil {
		return nil, errNotFound()
	}
	return &filesMapper{s: s, ctx: ctx, svc: svc, ev: ev, uid: uid, users: map[pgtype.UUID]gen.UserRef{},
		starred: map[pgtype.UUID]bool{}, proj: map[pgtype.UUID]gen.ProjectRef{}}, nil
}

// prepare batch-loads users and stars for ns.
func (m *filesMapper) prepare(ns []files.Node) error {
	var uids, nids []pgtype.UUID
	seen := map[pgtype.UUID]bool{}
	for _, n := range ns {
		nids = append(nids, n.ID)
		for _, u := range []pgtype.UUID{n.CreatedBy, n.ModifiedBy} {
			if u.Valid && !seen[u] {
				if _, ok := m.users[u]; !ok {
					seen[u] = true
					uids = append(uids, u)
				}
			}
		}
	}
	if len(uids) > 0 {
		rows, err := sqlc.New(m.svc.DB).FilesUserRefs(m.ctx, uids)
		if err != nil {
			return err
		}
		for _, r := range rows {
			ref := gen.UserRef{Id: gen.Uuid(r.ID.Bytes), DisplayName: r.DisplayName}
			ref.Username = ptr(r.Username)
			m.users[r.ID] = ref
		}
	}
	if len(nids) > 0 {
		st, err := m.svc.StarredAmong(m.ctx, m.uid, nids)
		if err != nil {
			return err
		}
		for k, v := range st {
			m.starred[k] = v
		}
	}
	return nil
}

func (m *filesMapper) userRef(u pgtype.UUID) *gen.UserRef {
	if !u.Valid {
		return nil
	}
	if r, ok := m.users[u]; ok {
		return &r
	}
	return nil
}

func (m *filesMapper) projectRef(pid pgtype.UUID) (gen.ProjectRef, error) {
	if r, ok := m.proj[pid]; ok {
		return r, nil
	}
	p, err := m.s.q.GetProject(m.ctx, pid)
	if err != nil {
		return gen.ProjectRef{}, err
	}
	r := gen.ProjectRef{Id: gen.Uuid(p.ID.Bytes), Name: p.Name}
	if p.Code != "" {
		r.Code = ptr(p.Code)
	}
	m.proj[pid] = r
	return r, nil
}

// blocked is the download-blocked reason of a file for the caller (D9).
func (m *filesMapper) blocked(n files.Node) *gen.NodeDownloadBlockedReason {
	if n.Kind != "file" || m.s.d.Ext.Scan == nil {
		return nil
	}
	switch n.ScanStatus {
	case "pending", "error", "infected":
	default:
		return nil
	}
	dec, err := m.s.d.Ext.Scan.CheckNode(m.ctx, n)
	if err != nil || dec.Allowed || dec.Reason == "" {
		return nil
	}
	r := gen.NodeDownloadBlockedReason(dec.Reason)
	return &r
}

// node maps one row; ok is false when the caller has no visibility of it
// (hidden by a folder rule), in which case it must be omitted.
func (m *filesMapper) node(n files.Node) (gen.Node, bool, error) {
	d, err := m.ev.at(n.ProjectID, n.Path)
	if err != nil {
		return gen.Node{}, false, err
	}
	if !d.Has(authz.PermList) {
		return gen.Node{}, false, nil
	}
	return m.nodeWith(n, d), true, nil
}

func (m *filesMapper) nodeWith(n files.Node, d authz.Decision) gen.Node {
	out := gen.Node{
		Id: gen.Uuid(n.ID.Bytes), Kind: gen.NodeKind(n.Kind), Name: n.Name, Path: n.Path,
		ProjectId: gen.Uuid(n.ProjectID.Bytes), ParentId: filesUUIDPtr(n.ParentID),
		ModifiedAt: n.ModifiedAt.Time.UTC(), Permissions: filesPerms(d),
		CreatedBy: m.userRef(n.CreatedBy), ModifiedBy: m.userRef(n.ModifiedBy),
		Starred: ptr(m.starred[n.ID]), DownloadBlockedReason: m.blocked(n),
	}
	if n.CreatedAt.Valid {
		out.CreatedAt = ptr(n.CreatedAt.Time.UTC())
	}
	if n.ModifiedVia.Valid && n.ModifiedVia.String != "" {
		ch := teamChannel(n.ModifiedVia.String)
		out.ModifiedVia = &ch
	}
	if n.NameIssue.Valid && n.NameIssue.String != "" {
		out.NameIssue = ptr(n.NameIssue.String)
	}
	if n.ScanStatus != "" {
		out.ScanStatus = ptr(gen.ScanStatus(n.ScanStatus))
	}
	if n.Kind == "file" {
		if n.SizeBytes.Valid {
			out.SizeBytes = ptr(n.SizeBytes.Int64)
		}
		if n.MimeType.Valid && n.MimeType.String != "" {
			out.MimeType = ptr(n.MimeType.String)
		}
		if len(n.Sha256) > 0 {
			out.Sha256 = ptr(hex.EncodeToString(n.Sha256))
		}
		out.PreviewKind = ptr(gen.NodePreviewKind(preview.Kind(n.MimeType.String, n.Name)))
		out.VersionCount = ptr(int(n.VersionNo))
	} else if c, err := sqlc.New(m.svc.DB).CountChildren(m.ctx, n.ID); err == nil {
		out.ChildCount = ptr(int(c))
	}
	return out
}

func (m *filesMapper) crumbs(n files.Node) ([]gen.NodeCrumb, error) {
	bs, err := m.svc.Breadcrumbs(m.ctx, n)
	if err != nil {
		return nil, err
	}
	out := make([]gen.NodeCrumb, 0, len(bs))
	for _, b := range bs {
		out = append(out, gen.NodeCrumb{Id: gen.Uuid(b.ID.Bytes), Name: b.Name})
	}
	return out, nil
}

func filesDetail(n gen.Node, crumbs []gen.NodeCrumb, p gen.ProjectRef) gen.NodeDetail {
	d := gen.NodeDetail{
		Breadcrumbs: crumbs, ChildCount: n.ChildCount, CreatedAt: n.CreatedAt, CreatedBy: n.CreatedBy,
		Id: n.Id, Kind: n.Kind, MimeType: n.MimeType, ModifiedAt: n.ModifiedAt, ModifiedBy: n.ModifiedBy,
		ModifiedVia: n.ModifiedVia, Name: n.Name, NameIssue: n.NameIssue, ParentId: n.ParentId, Path: n.Path,
		Permissions: n.Permissions, Project: p, ProjectId: n.ProjectId, ScanStatus: n.ScanStatus, Sha256: n.Sha256,
		SizeBytes: n.SizeBytes, Starred: n.Starred, VersionCount: n.VersionCount,
	}
	if n.DownloadBlockedReason != nil {
		r := gen.NodeDetailDownloadBlockedReason(*n.DownloadBlockedReason)
		d.DownloadBlockedReason = &r
	}
	if n.PreviewKind != nil {
		k := gen.NodeDetailPreviewKind(*n.PreviewKind)
		d.PreviewKind = &k
	}
	return d
}

// filesLocation is the parent path as display text ("A > B"); empty at the root.
func filesLocation(nodePath string) string {
	dir := path.Dir(nodePath)
	if dir == "/" || dir == "." {
		return ""
	}
	return strings.ReplaceAll(strings.TrimPrefix(dir, "/"), "/", " > ")
}

// filesNodeDetail renders the full detail of an authorized node.
func (s *Server) filesNodeDetail(ctx context.Context, svc *files.Service, n files.Node, d authz.Decision) (gen.NodeDetail, error) {
	ev, err := s.filesEvaluator(ctx)
	if err != nil {
		return gen.NodeDetail{}, err
	}
	m, err := s.filesMapper(ctx, svc, ev)
	if err != nil {
		return gen.NodeDetail{}, err
	}
	if err := m.prepare([]files.Node{n}); err != nil {
		return gen.NodeDetail{}, err
	}
	crumbs, err := m.crumbs(n)
	if err != nil {
		return gen.NodeDetail{}, err
	}
	pr, err := m.projectRef(n.ProjectID)
	if err != nil {
		return gen.NodeDetail{}, err
	}
	return filesDetail(m.nodeWith(n, d), crumbs, pr), nil
}

// ---------------------------------------------------------------- browse

// ListNodes implements GET /projects/{project_id}/nodes.
func (s *Server) ListNodes(ctx context.Context, req gen.ListNodesRequestObject) (gen.ListNodesResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	pid := filesPG(req.ProjectId)
	if _, err := s.authz.RequireProject(ctx, ids.String(pid), "/", authz.PermList); err != nil {
		return nil, err
	}
	svc, err := s.filesSvc(ctx)
	if err != nil {
		return nil, err
	}
	pr := req.Params
	lp := files.ListParams{ProjectID: pid, ParentID: filesPGPtr(pr.ParentId)}
	if pr.Sort != nil {
		lp.SortBy = string(*pr.Sort)
	}
	lp.Desc = pr.Order != nil && *pr.Order == gen.ListNodesParamsOrderDesc
	if pr.Cursor != nil {
		lp.Cursor = *pr.Cursor
	}
	if pr.Limit != nil {
		lp.Limit = *pr.Limit
	}
	ls, err := svc.List(ctx, lp)
	if err != nil {
		return nil, filesErr(err)
	}
	ev, err := s.filesEvaluator(ctx)
	if err != nil {
		return nil, err
	}
	var parentDec authz.Decision
	if ls.Parent != nil {
		if parentDec, err = ev.at(pid, ls.Parent.Path); err != nil {
			return nil, mapErr(err)
		}
		if !parentDec.Has(authz.PermList) {
			return nil, s.authz.deny(ctx, "folder")
		}
	} else if parentDec, err = ev.at(pid, "/"); err != nil {
		return nil, mapErr(err)
	}
	m, err := s.filesMapper(ctx, svc, ev)
	if err != nil {
		return nil, err
	}
	if err := m.prepare(ls.Items); err != nil {
		return nil, mapErr(err)
	}
	out := gen.NodeListing{Items: make([]gen.Node, 0, len(ls.Items))}
	hidden := 0
	var files_, folders int
	var bytes int64
	for _, n := range ls.Items {
		gn, ok, err := m.node(n)
		if err != nil {
			return nil, mapErr(err)
		}
		if !ok {
			hidden++
			continue
		}
		out.Items = append(out.Items, gn)
		if n.Kind == "dir" {
			folders++
		} else {
			files_++
			bytes += n.SizeBytes.Int64
		}
	}
	out.Totals.Files, out.Totals.Folders, out.Totals.Bytes = int(ls.Totals.Files), int(ls.Totals.Folders), ls.Totals.Bytes
	if hidden > 0 { // do not leak the size of what folder rules hide
		out.Totals.Files, out.Totals.Folders, out.Totals.Bytes = files_, folders, bytes
	}
	if ls.NextCursor != "" {
		out.NextCursor = &ls.NextCursor
	}
	out.Parent.Permissions = filesPerms(parentDec)
	if out.Parent.Project, err = m.projectRef(pid); err != nil {
		return nil, mapErr(err)
	}
	out.Parent.Breadcrumbs = []gen.NodeCrumb{}
	if ls.Parent != nil {
		out.Parent.Id = filesUUIDPtr(ls.Parent.ID)
		out.Parent.Name = ptr(ls.Parent.Name)
		if out.Parent.Breadcrumbs, err = m.crumbs(*ls.Parent); err != nil {
			return nil, mapErr(err)
		}
	}
	return gen.ListNodes200JSONResponse(out), nil
}

// GetNodeByPath implements GET /projects/{project_id}/nodes/by-path.
func (s *Server) GetNodeByPath(ctx context.Context, req gen.GetNodeByPathRequestObject) (gen.GetNodeByPathResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	pid := filesPG(req.ProjectId)
	if _, err := s.authz.RequireProject(ctx, ids.String(pid), "/", authz.PermList); err != nil {
		return nil, err
	}
	svc, err := s.filesSvc(ctx)
	if err != nil {
		return nil, err
	}
	n, err := svc.GetByPath(ctx, pid, req.Params.Path)
	if err != nil {
		if errors.Is(err, paths.ErrInvalid) {
			return nil, validation("path", "invalid", "The path is not valid")
		}
		return nil, filesErr(err)
	}
	d, err := s.authz.RequireProject(ctx, ids.String(pid), n.Path, authz.PermList)
	if err != nil {
		return nil, err
	}
	det, err := s.filesNodeDetail(ctx, svc, n, d)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.GetNodeByPath200JSONResponse(det), nil
}

// GetNode implements GET /nodes/{node_id}.
func (s *Server) GetNode(ctx context.Context, req gen.GetNodeRequestObject) (gen.GetNodeResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	svc, n, d, err := s.filesLoadNode(ctx, req.NodeId, authz.PermList)
	if err != nil {
		return nil, err
	}
	det, err := s.filesNodeDetail(ctx, svc, n, d)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.GetNode200JSONResponse(det), nil
}

// filesFolderTarget resolves a parent folder id (null = project root) of a
// project to its path and checks the caller holds need there.
func (s *Server) filesFolderTarget(ctx context.Context, svc *files.Service, pid pgtype.UUID, parent *openapi_types.UUID, need authz.PermSet) (pgtype.UUID, string, error) {
	parentPath := "/"
	var parentID pgtype.UUID
	if parent != nil {
		pn, err := svc.Get(ctx, filesPG(*parent))
		if err != nil || pn.ProjectID != pid || pn.Kind != "dir" {
			return parentID, "", s.authz.deny(ctx, "folder")
		}
		parentID, parentPath = pn.ID, pn.Path
	}
	if _, err := s.authz.RequireProject(ctx, ids.String(pid), parentPath, need); err != nil {
		return parentID, "", err
	}
	return parentID, parentPath, nil
}

// CreateFolder implements POST /projects/{project_id}/folders.
func (s *Server) CreateFolder(ctx context.Context, req gen.CreateFolderRequestObject) (gen.CreateFolderResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	pid := filesPG(req.ProjectId)
	if _, err := s.authz.RequireProject(ctx, ids.String(pid), "/", authz.PermCreateDirs); err != nil {
		return nil, err
	}
	svc, err := s.filesSvc(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A request body is required")
	}
	parentID, _, err := s.filesFolderTarget(ctx, svc, pid, req.Body.ParentNodeId, authz.PermCreateDirs)
	if err != nil {
		return nil, err
	}
	if err := s.filesKill(); err != nil {
		return nil, err
	}
	n, err := svc.CreateFolder(ctx, filesActor(ctx), pid, parentID, req.Body.Name)
	if err != nil {
		return nil, filesErr(err)
	}
	filesTouch(ctx, svc, n.ID, "created")
	out, err := s.filesOneNode(ctx, svc, n)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.CreateFolder201JSONResponse(out), nil
}

// filesTouch records a recent-items entry (best effort; never fails the request).
func filesTouch(ctx context.Context, svc *files.Service, node pgtype.UUID, action string) {
	u, ok := authn.UserFromContext(ctx)
	if !ok {
		return
	}
	uid, err := ids.Parse(u.ID)
	if err != nil {
		return
	}
	_ = svc.TouchRecent(context.WithoutCancel(ctx), uid, node, action)
}

// filesOneNode maps a single node for the caller (it must be visible to them).
func (s *Server) filesOneNode(ctx context.Context, svc *files.Service, n files.Node) (gen.Node, error) {
	ev, err := s.filesEvaluator(ctx)
	if err != nil {
		return gen.Node{}, err
	}
	m, err := s.filesMapper(ctx, svc, ev)
	if err != nil {
		return gen.Node{}, err
	}
	if err := m.prepare([]files.Node{n}); err != nil {
		return gen.Node{}, err
	}
	d, err := ev.at(n.ProjectID, n.Path)
	if err != nil {
		return gen.Node{}, err
	}
	return m.nodeWith(n, d), nil
}

// RenameNode implements POST /nodes/{node_id}/rename.
func (s *Server) RenameNode(ctx context.Context, req gen.RenameNodeRequestObject) (gen.RenameNodeResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	svc, n, _, err := s.filesLoadNode(ctx, req.NodeId, authz.PermRename)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A request body is required")
	}
	if err := s.filesKill(); err != nil {
		return nil, err
	}
	out, err := svc.Rename(ctx, filesActor(ctx), n.ID, req.Body.Name)
	if err != nil {
		return nil, filesErr(err)
	}
	filesTouch(ctx, svc, out.ID, "renamed")
	gn, err := s.filesOneNode(ctx, svc, out)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.RenameNode200JSONResponse(gn), nil
}

// CheckNames implements POST /projects/{project_id}/nodes/check-names.
func (s *Server) CheckNames(ctx context.Context, req gen.CheckNamesRequestObject) (gen.CheckNamesResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	pid := filesPG(req.ProjectId)
	if _, err := s.authz.RequireProject(ctx, ids.String(pid), "/", authz.PermUpload); err != nil {
		return nil, err
	}
	svc, err := s.filesSvc(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil || len(req.Body.Names) == 0 || len(req.Body.Names) > 1000 {
		return nil, validation("names", "invalid", "Provide between 1 and 1000 names")
	}
	parentID, parentPath, err := s.filesFolderTarget(ctx, svc, pid, req.Body.ParentNodeId, authz.PermUpload)
	if err != nil {
		return nil, err
	}
	ev, err := s.filesEvaluator(ctx)
	if err != nil {
		return nil, err
	}
	d, err := ev.at(pid, parentPath)
	if err != nil {
		return nil, mapErr(err)
	}
	rs, err := svc.NameCheck(ctx, pid, parentID, req.Body.Names)
	if err != nil {
		return nil, filesErr(err)
	}
	out := gen.CheckNamesResult{Conflicts: []struct {
		CanReplace     bool         `json:"can_replace"`
		ExistingNodeId *gen.Uuid    `json:"existing_node_id,omitempty"`
		Kind           gen.NodeKind `json:"kind"`
		Name           string       `json:"name"`
	}{}}
	var invalid []struct {
		Name string `json:"name"`
		Rule string `json:"rule"`
	}
	canList := d.Has(authz.PermList)
	for _, r := range rs {
		switch {
		case !r.Valid:
			invalid = append(invalid, struct {
				Name string `json:"name"`
				Rule string `json:"rule"`
			}{Name: r.Name, Rule: r.Problem})
		case r.Exists && canList: // upload-only callers never learn that a name exists
			c := struct {
				CanReplace     bool         `json:"can_replace"`
				ExistingNodeId *gen.Uuid    `json:"existing_node_id,omitempty"`
				Kind           gen.NodeKind `json:"kind"`
				Name           string       `json:"name"`
			}{CanReplace: d.Has(authz.PermOverwrite) && r.Kind == "file", ExistingNodeId: filesUUIDPtr(r.ExistingID),
				Kind: gen.NodeKind(r.Kind), Name: r.Name}
			out.Conflicts = append(out.Conflicts, c)
		}
	}
	if len(invalid) > 0 {
		out.Invalid = &invalid
	}
	return gen.CheckNames200JSONResponse(out), nil
}

// ---------------------------------------------------------------- IsDir

// IsDir reports whether relPath (project-relative, leading slash) of the
// project is a directory. The SFTPGo capture prober uses it to classify
// rename/copy events. It checks the filesystem (the index may lag behind a
// protocol operation) and falls back to the index.
func (s *Server) IsDir(ctx context.Context, projectID, relPath string) (bool, error) {
	svc := s.d.Ext.Files
	if svc == nil {
		return false, errors.New("files: service not configured")
	}
	pid, err := ids.Parse(projectID)
	if err != nil {
		return false, err
	}
	cp, err := paths.CleanRaw(relPath)
	if err != nil {
		return false, err
	}
	if proj, err := svc.GetProject(ctx, pid); err == nil && svc.FS != nil {
		rel := "projects/" + proj.Key + "/files" + cp
		if cp == "/" {
			rel = "projects/" + proj.Key + "/files"
		}
		if fi, err := svc.FS.Lstat(rel); err == nil {
			return fi.IsDir(), nil
		}
	}
	n, err := svc.GetByPath(ctx, pid, cp)
	if err != nil {
		if files.Code(err) == files.CodeNotFound {
			return false, nil
		}
		return false, err
	}
	return n.Kind == "dir", nil
}

// ---------------------------------------------------------------- cursors

// filesCursor is a keyset cursor: a timestamp or string key plus an id.
func filesEncCursor(key string, id pgtype.UUID) string {
	return base64.RawURLEncoding.EncodeToString([]byte(key + "\x00" + ids.String(id)))
}

func filesDecCursor(c string) (string, pgtype.UUID, error) {
	b, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return "", pgtype.UUID{}, errors.New("bad cursor")
	}
	i := strings.LastIndexByte(string(b), 0)
	if i < 0 {
		return "", pgtype.UUID{}, errors.New("bad cursor")
	}
	id, err := ids.Parse(string(b[i+1:]))
	if err != nil {
		return "", pgtype.UUID{}, errors.New("bad cursor")
	}
	return string(b[:i]), id, nil
}
