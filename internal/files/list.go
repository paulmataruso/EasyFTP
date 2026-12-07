// SPDX-License-Identifier: AGPL-3.0-only

package files

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// The folder listing is keyset-paginated. The cursor is opaque (base64 JSON of
// the last row's sort key); it is bound to the sort mode and direction, and an
// unusable cursor (foreign, stale or from another sort) restarts at page one.
//
// ORDER BY is always: folders first, then the sort key (NULLS LAST), then
// name_fold, then id, and matches the file_nodes_list_* indexes (migration
// 00024) so the common sorts are index range scans without a sort.

type listCursor struct {
	Sort string  `json:"s"`
	Desc bool    `json:"d"`
	Dir  bool    `json:"f"`           // last row was a folder
	Key  *string `json:"k,omitempty"` // sort key of the last row; nil = NULL
	Fold string  `json:"n"`
	ID   string  `json:"i"`
}

func encodeCursor(c listCursor) string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeCursor(s, sortBy string, desc bool) (listCursor, bool) {
	var c listCursor
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || json.Unmarshal(b, &c) != nil || c.Sort != sortBy || c.Desc != desc || c.ID == "" {
		return c, false
	}
	var id pgtype.UUID
	if id.Scan(c.ID) != nil {
		return c, false
	}
	if c.Key != nil && sortBy == "modified" {
		if _, err := time.Parse(time.RFC3339Nano, *c.Key); err != nil {
			return c, false
		}
	}
	return c, true
}

func cursorOf(n Node, sortBy string, desc bool) listCursor {
	c := listCursor{Sort: sortBy, Desc: desc, Dir: n.Kind == "dir", Fold: n.NameFold, ID: ids.String(n.ID)}
	switch sortBy {
	case "size":
		if n.SizeBytes.Valid {
			s := fmt.Sprint(n.SizeBytes.Int64)
			c.Key = &s
		}
	case "modified":
		s := n.ModifiedAt.Time.UTC().Format(time.RFC3339Nano)
		c.Key = &s
	}
	return c
}

// sortCol is one ORDER BY column.
type sortCol struct {
	expr     string
	desc     bool
	nullable bool
	cast     string
}

func listColumns(sortBy string, desc bool) []sortCol {
	cols := []sortCol{{expr: "(kind = 'dir')", desc: true, cast: "boolean"}}
	switch sortBy {
	case "size":
		cols = append(cols, sortCol{expr: "size_bytes", desc: desc, nullable: true, cast: "bigint"},
			sortCol{expr: "name_fold", cast: "text"})
	case "modified":
		cols = append(cols, sortCol{expr: "modified_at", desc: desc, cast: "timestamptz"},
			sortCol{expr: "name_fold", cast: "text"})
	default:
		cols = append(cols, sortCol{expr: "name_fold", desc: desc, cast: "text"})
	}
	return append(cols, sortCol{expr: "id", cast: "uuid"})
}

func orderBy(cols []sortCol) string {
	parts := make([]string, len(cols))
	for i, c := range cols {
		parts[i] = c.expr
		if c.desc {
			parts[i] += " DESC"
		}
		if c.nullable {
			parts[i] += " NULLS LAST"
		}
	}
	return strings.Join(parts, ", ")
}

// afterPredicate renders "row sorts strictly after the cursor row" and appends
// its bind values to args.
func afterPredicate(cols []sortCol, vals []*string, args *[]any) string {
	var rec func(i int) string
	rec = func(i int) string {
		c, v := cols[i], vals[i]
		var strict, eq string
		if v == nil { // NULL key, sorts last: nothing is strictly after it
			strict, eq = "FALSE", c.expr+" IS NULL"
		} else {
			*args = append(*args, *v)
			p := fmt.Sprintf("$%d::%s", len(*args), c.cast)
			eq = c.expr + " = " + p
			op := ">"
			if c.desc {
				op = "<"
			}
			strict = c.expr + " " + op + " " + p
			switch {
			case c.cast == "boolean": // only column that is "true first"
				if *v == "true" {
					strict = "NOT " + c.expr
				} else {
					strict = "FALSE"
				}
			case c.nullable:
				strict = "(" + strict + " OR " + c.expr + " IS NULL)"
			}
		}
		if i == len(cols)-1 {
			return strict
		}
		return "(" + strict + " OR (" + eq + " AND " + rec(i+1) + "))"
	}
	return rec(0)
}

func cursorValues(c listCursor, sortBy string) []*string {
	dir := "false"
	if c.Dir {
		dir = "true"
	}
	fold, id := c.Fold, c.ID
	switch sortBy {
	case "size", "modified":
		return []*string{&dir, c.Key, &fold, &id}
	}
	return []*string{&dir, &fold, &id}
}

const nodeColumns = `id, project_id, parent_id, kind, name, path, size_bytes, fs_mtime, fs_inode, sha256, mime_type, name_issue, scan_status, created_at, created_by, created_via, modified_at, modified_by, modified_via, indexed_at, name_fold, version_no, scan_attempts, scan_next_at, scan_signature, scanned_at`

// listChildren returns up to limit+1 children after the cursor (nil = first page).
func listChildren(ctx context.Context, db sqlc.DBTX, projectID, parentID pgtype.UUID, sortBy string, desc bool, cur *listCursor, limit int32) ([]Node, error) {
	cols := listColumns(sortBy, desc)
	args := []any{projectID}
	where := "project_id = $1 AND parent_id IS NULL"
	order := "parent_id, " + orderBy(cols) // parent_id is all NULL here; naming it lets the planner see the index order
	if parentID.Valid {
		args = append(args, parentID)
		where = "project_id = $1 AND parent_id = $2"
		order = orderBy(cols)
	}
	if cur != nil {
		where += " AND " + afterPredicate(cols, cursorValues(*cur, sortBy), &args)
	}
	args = append(args, limit)
	sql := fmt.Sprintf("SELECT %s FROM app.file_nodes WHERE %s ORDER BY %s LIMIT $%d", nodeColumns, where, order, len(args))
	rows, err := db.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Node{}
	for rows.Next() {
		var i Node
		if err := rows.Scan(&i.ID, &i.ProjectID, &i.ParentID, &i.Kind, &i.Name, &i.Path, &i.SizeBytes, &i.FsMtime, &i.FsInode,
			&i.Sha256, &i.MimeType, &i.NameIssue, &i.ScanStatus, &i.CreatedAt, &i.CreatedBy, &i.CreatedVia, &i.ModifiedAt,
			&i.ModifiedBy, &i.ModifiedVia, &i.IndexedAt, &i.NameFold, &i.VersionNo, &i.ScanAttempts, &i.ScanNextAt,
			&i.ScanSignature, &i.ScannedAt); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	return items, rows.Err()
}
