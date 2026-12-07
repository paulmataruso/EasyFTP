// SPDX-License-Identifier: AGPL-3.0-only

// Package store is EasyFTP's typed data-access layer. SQL lives in
// internal/store/queries and is compiled by sqlc into internal/store/sqlc;
// this package adds error classification, keyset pagination, transactions
// and the paginated list repositories.
package store

import (
	"context"
	"github.com/jackc/pgx/v5"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// Store bundles a pool with pool-bound queries. For mutations that must be
// atomic with an audit row, use WithTx and Queries(tx) instead.
type Store struct {
	DB TxBeginnerDBTX
	Q  *sqlc.Queries
}

// TxBeginnerDBTX is what a *pgxpool.Pool provides.
type TxBeginnerDBTX interface {
	TxBeginner
	sqlc.DBTX
}

// New builds a Store on a pool.
func New(db TxBeginnerDBTX) *Store { return &Store{DB: db, Q: Queries(db)} }

// WithTx runs fn in a retried transaction; see the package-level WithTx.
func (s *Store) WithTx(ctx context.Context, fn func(q *sqlc.Queries) error) error {
	return WithTx(ctx, s.DB, func(tx pgx.Tx) error { return fn(Queries(tx)) })
}

// ClientFilter, UserFilter, ProjectFilter are the list filters of the admin endpoints.
type (
	ClientFilter struct {
		PageParams
		Q, Status string
	}
	UserFilter struct {
		PageParams
		Q, Kind, Status string
		ClientID        pgtype.UUID
	}
	ProjectFilter struct {
		PageParams
		Q, Status string
		ClientID  pgtype.UUID
	}
)

func (s *Store) ListClients(ctx context.Context, q *sqlc.Queries, f ClientFilter) (Page[sqlc.ListClientsRow], error) {
	after, err := f.After()
	if err != nil {
		return Page[sqlc.ListClientsRow]{}, err
	}
	rows, err := q.ListClients(ctx, sqlc.ListClientsParams{After: after, Status: Text(f.Status), Q: Like(f.Q), Lim: f.Lim()})
	if err != nil {
		return Page[sqlc.ListClientsRow]{}, err
	}
	return NewPage(rows, f.PageParams, func(r sqlc.ListClientsRow) pgtype.UUID { return r.ID }), nil
}

func (s *Store) ListUsers(ctx context.Context, q *sqlc.Queries, f UserFilter) (Page[sqlc.ListUsersRow], error) {
	after, err := f.After()
	if err != nil {
		return Page[sqlc.ListUsersRow]{}, err
	}
	rows, err := q.ListUsers(ctx, sqlc.ListUsersParams{After: after, Kind: Text(f.Kind), ClientID: f.ClientID,
		Status: Text(f.Status), Q: Like(f.Q), Lim: f.Lim()})
	if err != nil {
		return Page[sqlc.ListUsersRow]{}, err
	}
	return NewPage(rows, f.PageParams, func(r sqlc.ListUsersRow) pgtype.UUID { return r.ID }), nil
}

func (s *Store) ListProjects(ctx context.Context, q *sqlc.Queries, f ProjectFilter) (Page[sqlc.ListProjectsRow], error) {
	after, err := f.After()
	if err != nil {
		return Page[sqlc.ListProjectsRow]{}, err
	}
	rows, err := q.ListProjects(ctx, sqlc.ListProjectsParams{After: after, Status: Text(f.Status), ClientID: f.ClientID,
		Q: Like(f.Q), Lim: f.Lim()})
	if err != nil {
		return Page[sqlc.ListProjectsRow]{}, err
	}
	return NewPage(rows, f.PageParams, func(r sqlc.ListProjectsRow) pgtype.UUID { return r.ID }), nil
}

// ListMyProjects pages the projects a user reaches through grants or member access.
func (s *Store) ListMyProjects(ctx context.Context, q *sqlc.Queries, user pgtype.UUID, search string, p PageParams) (Page[sqlc.ListMyProjectsRow], error) {
	after, err := p.After()
	if err != nil {
		return Page[sqlc.ListMyProjectsRow]{}, err
	}
	rows, err := q.ListMyProjects(ctx, sqlc.ListMyProjectsParams{UserID: user, After: after, Q: Like(search), Lim: p.Lim()})
	if err != nil {
		return Page[sqlc.ListMyProjectsRow]{}, err
	}
	return NewPage(rows, p, func(r sqlc.ListMyProjectsRow) pgtype.UUID { return r.ID }), nil
}

// ListTeamMembers pages one client's users (team.* endpoints).
func (s *Store) ListTeamMembers(ctx context.Context, q *sqlc.Queries, client pgtype.UUID, search string, p PageParams) (Page[sqlc.ListClientTeamMembersRow], error) {
	after, err := p.After()
	if err != nil {
		return Page[sqlc.ListClientTeamMembersRow]{}, err
	}
	rows, err := q.ListClientTeamMembers(ctx, sqlc.ListClientTeamMembersParams{ClientID: client, After: after, Q: Like(search), Lim: p.Lim()})
	if err != nil {
		return Page[sqlc.ListClientTeamMembersRow]{}, err
	}
	return NewPage(rows, p, func(r sqlc.ListClientTeamMembersRow) pgtype.UUID { return r.ID }), nil
}

// PinProject pins a project for a user (idempotent). ErrPinLimit when 8 are pinned.
func (s *Store) PinProject(ctx context.Context, q *sqlc.Queries, user, project pgtype.UUID) (sqlc.AppPinnedProject, error) {
	if cur, err := q.GetPinnedProject(ctx, sqlc.GetPinnedProjectParams{UserID: user, ProjectID: project}); err == nil {
		return cur, nil
	}
	pos, err := q.NextPinPosition(ctx, user)
	if err != nil {
		return sqlc.AppPinnedProject{}, err
	}
	if pos < 0 {
		return sqlc.AppPinnedProject{}, &Error{Kind: ErrPinLimit}
	}
	return q.PinProject(ctx, sqlc.PinProjectParams{UserID: user, ProjectID: project, Position: pos})
}
