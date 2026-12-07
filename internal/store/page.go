// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"encoding/base64"
	"errors"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/platform/ids"
)

// Pagination limits.
const (
	DefaultLimit = 50
	MaxLimit     = 200
)

// ErrBadCursor means the opaque cursor did not decode.
var ErrBadCursor = errors.New("store: invalid cursor")

// Page is one page of a keyset-paginated listing ordered by UUIDv7 id (so by
// creation time). NextCursor is empty on the last page.
type Page[T any] struct {
	Items      []T
	NextCursor string
}

// PageParams carries the cursor and limit of a list request.
type PageParams struct {
	Cursor string
	Limit  int
}

// After decodes the cursor; an empty cursor is a NULL (first page).
func (p PageParams) After() (pgtype.UUID, error) { return DecodeCursor(p.Cursor) }

// Lim is the SQL LIMIT: the page size plus one probe row.
func (p PageParams) Lim() int32 { return int32(p.size() + 1) }

func (p PageParams) size() int {
	switch {
	case p.Limit <= 0:
		return DefaultLimit
	case p.Limit > MaxLimit:
		return MaxLimit
	}
	return p.Limit
}

// EncodeCursor renders the id of the last returned row as an opaque token.
func EncodeCursor(id pgtype.UUID) string {
	return base64.RawURLEncoding.EncodeToString(id.Bytes[:])
}

// DecodeCursor reverses EncodeCursor; "" yields NULL.
func DecodeCursor(s string) (pgtype.UUID, error) {
	if s == "" {
		return pgtype.UUID{}, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || len(b) != 16 {
		return pgtype.UUID{}, ErrBadCursor
	}
	var u pgtype.UUID
	copy(u.Bytes[:], b)
	u.Valid = true
	return u, nil
}

// NewPage trims the probe row from rows (fetched with Lim) and sets NextCursor.
func NewPage[T any](rows []T, p PageParams, idOf func(T) pgtype.UUID) Page[T] {
	n := p.size()
	if len(rows) > n {
		rows = rows[:n]
		return Page[T]{Items: rows, NextCursor: EncodeCursor(idOf(rows[n-1]))}
	}
	return Page[T]{Items: rows}
}

// Text converts an optional string filter to pgtype.Text ("" = no filter).
func Text(s string) pgtype.Text { return pgtype.Text{String: s, Valid: s != ""} }

// Like escapes LIKE metacharacters in a user search term and returns it as a filter.
func Like(s string) pgtype.Text {
	if s == "" {
		return pgtype.Text{}
	}
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if c := s[i]; c == '\\' || c == '%' || c == '_' {
			out = append(out, '\\')
		}
		out = append(out, s[i])
	}
	return pgtype.Text{String: string(out), Valid: true}
}

// UUID parses s for use as a query argument.
func UUID(s string) (pgtype.UUID, error) { return ids.Parse(s) }
