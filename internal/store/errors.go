// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// Sentinel errors. Match with errors.Is; the concrete error is an *Error that
// also carries the constraint name and unwraps to the driver error.
var (
	ErrNotFound         = errors.New("store: not found")
	ErrConflict         = errors.New("store: conflict")                    // any other unique violation
	ErrReferenced       = errors.New("store: referenced")                  // foreign key violation
	ErrInvalid          = errors.New("store: invalid value")               // check / not-null violation
	ErrPortalAdminTaken = errors.New("store: portal admin already exists") // one_portal_admin
	ErrMasterExists     = errors.New("store: client already has a master") // one_master_per_client
	ErrUsernameTaken    = errors.New("store: username taken")
	ErrEmailTaken       = errors.New("store: email taken")
	ErrCodeTaken        = errors.New("store: code taken") // clients.code, projects.code
	ErrGrantExists      = errors.New("store: active grant already exists")
	ErrRoleNameTaken    = errors.New("store: staff role name taken")
	ErrFolderRuleExists = errors.New("store: folder rule already exists")
	ErrPinPositionTaken = errors.New("store: pin position taken")
	ErrPinLimit         = errors.New("store: pin limit reached")
	ErrSerialization    = errors.New("store: serialization failure") // 40001 / 40P01 after retries
)

// constraintErrors maps unique-index / constraint names to sentinels.
var constraintErrors = map[string]error{
	"one_portal_admin":                     ErrPortalAdminTaken,
	"one_master_per_client":                ErrMasterExists,
	"users_username_key":                   ErrUsernameTaken,
	"users_email_key":                      ErrEmailTaken,
	"clients_code_key":                     ErrCodeTaken,
	"projects_code_key":                    ErrCodeTaken,
	"project_grants_one_active":            ErrGrantExists,
	"staff_roles_name_key":                 ErrRoleNameTaken,
	"pinned_projects_user_id_position_key": ErrPinPositionTaken,
}

// Error is a classified database error.
type Error struct {
	Kind       error  // one of the sentinels above
	Constraint string // violated constraint or index, if any
	Cause      error
}

func (e *Error) Error() string {
	if e.Constraint != "" {
		return e.Kind.Error() + " (" + e.Constraint + ")"
	}
	return e.Kind.Error()
}
func (e *Error) Unwrap() error { return e.Cause }

// Is matches the sentinel, and ErrConflict for every unique-violation kind.
func (e *Error) Is(target error) bool {
	if target == e.Kind {
		return true
	}
	if target == ErrConflict {
		_, named := constraintErrors[e.Constraint]
		return named || e.Kind == ErrFolderRuleExists
	}
	return false
}

// MapError classifies err. nil stays nil; unknown errors pass through.
func MapError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return &Error{Kind: ErrNotFound, Cause: err}
	}
	var pe *pgconn.PgError
	if !errors.As(err, &pe) {
		return err
	}
	switch pe.Code {
	case "23505":
		kind := ErrConflict
		if k, ok := constraintErrors[pe.ConstraintName]; ok {
			kind = k
		} else if pe.TableName == "folder_rules" {
			kind = ErrFolderRuleExists
		}
		return &Error{Kind: kind, Constraint: pe.ConstraintName, Cause: err}
	case "23503":
		return &Error{Kind: ErrReferenced, Constraint: pe.ConstraintName, Cause: err}
	case "23502", "23514", "22P02", "22001", "22003":
		return &Error{Kind: ErrInvalid, Constraint: pe.ConstraintName, Cause: err}
	case "40001", "40P01":
		return &Error{Kind: ErrSerialization, Cause: err}
	}
	return err
}

func isRetryable(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && (pe.Code == "40001" || pe.Code == "40P01")
}

// mapDB wraps a DBTX so every sqlc query returns classified errors.
type mapDB struct{ db sqlc.DBTX }

func (m mapDB) Exec(ctx context.Context, sql string, args ...interface{}) (pgconn.CommandTag, error) {
	tag, err := m.db.Exec(ctx, sql, args...)
	return tag, MapError(err)
}

func (m mapDB) Query(ctx context.Context, sql string, args ...interface{}) (pgx.Rows, error) {
	rows, err := m.db.Query(ctx, sql, args...)
	return rows, MapError(err)
}

func (m mapDB) QueryRow(ctx context.Context, sql string, args ...interface{}) pgx.Row {
	return mapRow{m.db.QueryRow(ctx, sql, args...)}
}

type mapRow struct{ pgx.Row }

func (r mapRow) Scan(dest ...any) error { return MapError(r.Row.Scan(dest...)) }

// Queries returns the generated query set bound to db (a pool, connection or
// pgx.Tx) with error classification applied to every call.
func Queries(db sqlc.DBTX) *sqlc.Queries { return sqlc.New(mapDB{db}) }
