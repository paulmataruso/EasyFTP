// SPDX-License-Identifier: AGPL-3.0-only

package files

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/files/paths"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// Node is an index row.
type Node = sqlc.AppFileNode

// Pagination limits of listings.
const (
	DefaultPageSize = 100
	MaxPageSize     = 500
)

// ListParams selects one folder page. ParentID invalid = project root.
type ListParams struct {
	ProjectID pgtype.UUID
	ParentID  pgtype.UUID
	SortBy    string // name (default), size, modified; folders always first
	Desc      bool
	Cursor    string
	Limit     int
}

// Listing is a page of children.
type Listing struct {
	Items      []Node
	NextCursor string
	Totals     sqlc.ChildTotalsRow
	Parent     *Node // nil for the project root
}

func decodeOffset(cur string) int32 {
	b, err := base64.RawURLEncoding.DecodeString(cur)
	if err != nil {
		return 0
	}
	n, err := strconv.Atoi(string(b))
	if err != nil || n < 0 {
		return 0
	}
	return int32(n)
}

func encodeOffset(n int32) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.Itoa(int(n))))
}

func pageSize(limit int) int32 {
	switch {
	case limit <= 0:
		return DefaultPageSize
	case limit > MaxPageSize:
		return MaxPageSize
	}
	return int32(limit)
}

func page(rows []Node, off, size int32) ([]Node, string) {
	if int32(len(rows)) > size {
		return rows[:size], encodeOffset(off + size)
	}
	return rows, ""
}

// List returns the children of a folder, sorted and keyset-paginated (the
// cursor is opaque, see list.go).
func (s *Service) List(ctx context.Context, p ListParams) (*Listing, error) {
	q := sqlc.New(s.DB)
	l := &Listing{}
	if p.ParentID.Valid {
		par, err := q.GetNode(ctx, p.ParentID)
		if err != nil || par.ProjectID != p.ProjectID || par.Kind != "dir" {
			return nil, &Error{Code: CodeNotFound, Msg: "folder"}
		}
		l.Parent = &par
	}
	switch p.SortBy {
	case "size", "modified":
	default:
		p.SortBy = "name"
	}
	size := pageSize(p.Limit)
	var cur *listCursor
	if c, ok := decodeCursor(p.Cursor, p.SortBy, p.Desc); ok && p.Cursor != "" {
		cur = &c
	}
	rows, err := listChildren(ctx, s.DB, p.ProjectID, p.ParentID, p.SortBy, p.Desc, cur, size+1)
	if err != nil {
		return nil, err
	}
	l.Items = rows
	if int32(len(rows)) > size {
		l.Items = rows[:size]
		l.NextCursor = encodeCursor(cursorOf(l.Items[size-1], p.SortBy, p.Desc))
	}
	if p.ParentID.Valid {
		l.Totals, err = q.ChildTotals(ctx, sqlc.ChildTotalsParams{ProjectID: p.ProjectID, ParentID: p.ParentID})
	} else {
		var r sqlc.ChildTotalsRootRow
		r, err = q.ChildTotalsRoot(ctx, p.ProjectID)
		l.Totals = sqlc.ChildTotalsRow(r)
	}
	if err != nil {
		return nil, err
	}
	return l, nil
}

// Get returns a node by id (ErrNotFound when absent).
func (s *Service) Get(ctx context.Context, id pgtype.UUID) (Node, error) {
	n, err := sqlc.New(s.DB).GetNode(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Node{}, &Error{Code: CodeNotFound, Msg: "node"}
	}
	return n, err
}

// GetByPath resolves a project-relative path. The path is structurally validated
// (no traversal, NUL, ...) but not subjected to the name rules, so nodes with
// non-portable names created through protocols stay reachable. The exact path is
// tried first, then its NFC form (an NFD request finds the NFC row).
func (s *Service) GetByPath(ctx context.Context, projectID pgtype.UUID, path string) (Node, error) {
	cp, err := paths.CleanRaw(path)
	if err != nil {
		return Node{}, err
	}
	q := sqlc.New(s.DB)
	n, err := q.GetNodeByPath(ctx, sqlc.GetNodeByPathParams{ProjectID: projectID, Path: cp})
	if errors.Is(err, pgx.ErrNoRows) {
		if nfc := paths.NFC(cp); nfc != cp {
			n, err = q.GetNodeByPath(ctx, sqlc.GetNodeByPathParams{ProjectID: projectID, Path: nfc})
		}
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return Node{}, &Error{Code: CodeNotFound, Msg: "path"}
	}
	return n, err
}

// Breadcrumbs returns the ancestors of n from the project root down, excluding n.
func (s *Service) Breadcrumbs(ctx context.Context, n Node) ([]Node, error) {
	segs := paths.Segments(n.Path)
	if len(segs) <= 1 {
		return nil, nil
	}
	var ps []string
	for i := 1; i < len(segs); i++ {
		ps = append(ps, "/"+strings.Join(segs[:i], "/"))
	}
	rows, err := sqlc.New(s.DB).ListNodesByPaths(ctx, sqlc.ListNodesByPathsParams{ProjectID: n.ProjectID, Paths: ps})
	if err != nil {
		return nil, err
	}
	byPath := map[string]Node{}
	for _, r := range rows {
		byPath[r.Path] = r
	}
	out := make([]Node, 0, len(ps))
	for _, p := range ps {
		if r, ok := byPath[p]; ok {
			out = append(out, r)
		}
	}
	return out, nil
}

// Search finds nodes of a project by name substring.
func (s *Service) Search(ctx context.Context, projectID pgtype.UUID, q, cursor string, limit int) ([]Node, string, error) {
	size, off := pageSize(limit), decodeOffset(cursor)
	rows, err := sqlc.New(s.DB).SearchNodes(ctx, sqlc.SearchNodesParams{ProjectID: projectID, Q: q, Off: off, Lim: size + 1})
	if err != nil {
		return nil, "", err
	}
	items, next := page(rows, off, size)
	return items, next, nil
}

// OpenFile opens a file node's content for download (read-only, no symlinks).
// It does not check the scan gate or permissions; callers do (scan.Gate).
func (s *Service) OpenFile(ctx context.Context, id pgtype.UUID) (*os.File, Node, error) {
	q := sqlc.New(s.DB)
	n, err := s.Get(ctx, id)
	if err != nil {
		return nil, n, err
	}
	if n.Kind != "file" {
		return nil, n, &Error{Code: CodeInvalidRequest, Msg: "not a file"}
	}
	p, err := s.projectQ(ctx, q, n.ProjectID)
	if err != nil {
		return nil, n, err
	}
	f, err := s.FS.Open(liveRel(p.Key, n.Path))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, n, &Error{Code: CodeNotFound, Msg: "file missing on disk"}
		}
		return nil, n, err
	}
	return f, n, nil
}

// Star and unstar are personal bookmarks (no audit event).
func (s *Service) Star(ctx context.Context, user, node pgtype.UUID) error {
	return sqlc.New(s.DB).StarNode(ctx, sqlc.StarNodeParams{UserID: user, NodeID: node})
}

// Unstar removes a bookmark.
func (s *Service) Unstar(ctx context.Context, user, node pgtype.UUID) error {
	return sqlc.New(s.DB).UnstarNode(ctx, sqlc.UnstarNodeParams{UserID: user, NodeID: node})
}

// StarredAmong returns the subset of ids starred by user.
func (s *Service) StarredAmong(ctx context.Context, user pgtype.UUID, nodeIDs []pgtype.UUID) (map[pgtype.UUID]bool, error) {
	rows, err := sqlc.New(s.DB).StarredAmong(ctx, sqlc.StarredAmongParams{UserID: user, Ids: nodeIDs})
	if err != nil {
		return nil, err
	}
	out := make(map[pgtype.UUID]bool, len(rows))
	for _, r := range rows {
		out[r] = true
	}
	return out, nil
}

// ListStarred pages a user's starred nodes (projectID invalid = all projects; the
// caller filters by authorised projects).
func (s *Service) ListStarred(ctx context.Context, user, projectID pgtype.UUID, cursor string, limit int) ([]Node, string, error) {
	size, off := pageSize(limit), decodeOffset(cursor)
	rows, err := sqlc.New(s.DB).ListStarredNodes(ctx, sqlc.ListStarredNodesParams{UserID: user, ProjectID: projectID, Off: off, Lim: size + 1})
	if err != nil {
		return nil, "", err
	}
	items, next := page(rows, off, size)
	return items, next, nil
}

// TouchRecent records that user opened/uploaded/changed a node (listRecent).
func (s *Service) TouchRecent(ctx context.Context, user, node pgtype.UUID, action string) error {
	return sqlc.New(s.DB).UpsertRecent(ctx, sqlc.UpsertRecentParams{UserID: user, NodeID: node, Action: pgtype.Text{String: action, Valid: true}})
}

// ListRecent pages a user's recent nodes, newest first.
func (s *Service) ListRecent(ctx context.Context, user, projectID pgtype.UUID, cursor string, limit int) ([]Node, string, error) {
	size, off := pageSize(limit), decodeOffset(cursor)
	rows, err := sqlc.New(s.DB).ListRecentNodes(ctx, sqlc.ListRecentNodesParams{UserID: user, ProjectID: projectID, Off: off, Lim: size + 1})
	if err != nil {
		return nil, "", err
	}
	items, next := page(rows, off, size)
	return items, next, nil
}

// NameCheckResult is the conflict report for one proposed upload name.
type NameCheckResult struct {
	Name       string // as submitted
	Normalized string // NFC form (empty when invalid)
	Valid      bool
	Problem    string // paths rule when invalid
	Exists     bool
	ExistingID pgtype.UUID
	Kind       string // existing node kind
	Collision  string // exact | case (differs only by case/normalisation)
	KeepBoth   string // the first free "name (n).ext"
}

// NameCheck reports, for each proposed name in a folder, whether it is valid and
// whether it collides (case-insensitively, after NFC) with an existing sibling.
func (s *Service) NameCheck(ctx context.Context, projectID, parentID pgtype.UUID, names []string) ([]NameCheckResult, error) {
	q := sqlc.New(s.DB)
	if parentID.Valid {
		par, err := q.GetNode(ctx, parentID)
		if err != nil || par.ProjectID != projectID || par.Kind != "dir" {
			return nil, &Error{Code: CodeNotFound, Msg: "folder"}
		}
	}
	out := make([]NameCheckResult, 0, len(names))
	for _, nm := range names {
		r := NameCheckResult{Name: nm}
		v, err := paths.ValidateName(nm)
		if err != nil {
			var ne *paths.NameError
			if errors.As(err, &ne) {
				r.Problem = ne.Rule
			}
			out = append(out, r)
			continue
		}
		r.Valid, r.Normalized = true, v
		rows, err := q.FindSiblingsByFold(ctx, sqlc.FindSiblingsByFoldParams{ProjectID: projectID, ParentID: parentID, NameFold: paths.FoldKey(v)})
		if err != nil {
			return nil, err
		}
		if len(rows) > 0 {
			r.Exists, r.ExistingID, r.Kind, r.Collision = true, rows[0].ID, rows[0].Kind, "case"
			for _, x := range rows {
				if x.Name == v {
					r.ExistingID, r.Kind, r.Collision = x.ID, x.Kind, "exact"
				}
			}
			for i := 1; i < 10000; i++ {
				cand := paths.KeepBothName(v, i)
				c, err := q.FindSiblingsByFold(ctx, sqlc.FindSiblingsByFoldParams{ProjectID: projectID, ParentID: parentID, NameFold: paths.FoldKey(cand)})
				if err != nil {
					return nil, err
				}
				if len(c) == 0 {
					r.KeepBoth = cand
					break
				}
			}
		}
		out = append(out, r)
	}
	return out, nil
}

// ---- transaction helpers -----------------------------------------------------

// parentOf resolves a destination folder (invalid id = root) of project p.
func (c *txc) parentOf(p Project, parentID pgtype.UUID) (string, *Node, error) {
	if !parentID.Valid {
		return "/", nil, nil
	}
	par, err := c.q.GetNode(c.ctx, parentID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && par.ProjectID != p.ID) {
		return "", nil, &Error{Code: CodeNotFound, Msg: "destination folder"}
	}
	if err != nil {
		return "", nil, err
	}
	if par.Kind != "dir" {
		return "", nil, &Error{Code: CodeNotFolder, Msg: "destination is not a folder"}
	}
	return par.Path, &par, nil
}

// siblings returns index rows in a folder whose name collides case-insensitively with name.
func (c *txc) siblings(projectID, parentID pgtype.UUID, name string, exclude pgtype.UUID) ([]Node, error) {
	rows, err := c.q.FindSiblingsByFold(c.ctx, sqlc.FindSiblingsByFoldParams{ProjectID: projectID, ParentID: parentID, NameFold: paths.FoldKey(name)})
	if err != nil {
		return nil, err
	}
	out := rows[:0]
	for _, r := range rows {
		if exclude.Valid && r.ID == exclude {
			continue
		}
		out = append(out, r)
	}
	return out, nil
}

// taken reports whether name is unavailable in a folder: an indexed sibling
// (case-insensitive) or an entry of that exact name on disk.
func (c *txc) taken(p Project, parentID pgtype.UUID, parentPath, name string, exclude pgtype.UUID) (existing *Node, onDisk bool, err error) {
	rows, err := c.siblings(p.ID, parentID, name, exclude)
	if err != nil {
		return nil, false, err
	}
	if len(rows) > 0 {
		// Prefer the exact-name row when several differ only by case.
		for i := range rows {
			if rows[i].Name == name {
				return &rows[i], true, nil
			}
		}
		return &rows[0], true, nil
	}
	ok, err := c.s.FS.Exists(liveRel(p.Key, paths.Join(parentPath, name)))
	return nil, ok, err
}

// freeName finds the first name from gen(1), gen(2), ... that is not taken.
func (c *txc) freeName(p Project, parentID pgtype.UUID, parentPath string, gen func(int) string) (string, error) {
	for i := 1; i < 10000; i++ {
		cand := gen(i)
		ex, disk, err := c.taken(p, parentID, parentPath, cand, pgtype.UUID{})
		if err != nil {
			return "", err
		}
		if ex == nil && !disk {
			return cand, nil
		}
	}
	return "", errf(CodeNameConflict, "no free name")
}

type resolution struct {
	Name    string
	Replace *Node // existing file to replace (becomes a version)
	Skip    bool
}

// resolveName applies the conflict policy for placing an item called name of the
// given kind into a folder. selfID is excluded from collisions (rename, move).
func (c *txc) resolveName(p Project, parentID pgtype.UUID, parentPath, name, kind string, mode Conflict, selfID pgtype.UUID,
	gen func(int) string) (resolution, error) {
	ex, disk, err := c.taken(p, parentID, parentPath, name, selfID)
	if err != nil {
		return resolution{}, err
	}
	if ex == nil && !disk {
		return resolution{Name: name}, nil
	}
	switch mode {
	case ConflictSkip:
		return resolution{Name: name, Skip: true}, nil
	case ConflictKeepBoth:
		n, err := c.freeName(p, parentID, parentPath, gen)
		return resolution{Name: n}, err
	case ConflictReplace:
		if ex != nil && ex.Kind == "file" && kind == "file" && ex.Name == name {
			return resolution{Name: name, Replace: ex}, nil
		}
	}
	return resolution{}, &Error{Code: CodeNameConflict, Msg: name}
}

func nodeID() pgtype.UUID { return ids.NewUUID() }
