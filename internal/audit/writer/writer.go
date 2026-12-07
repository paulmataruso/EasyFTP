// SPDX-License-Identifier: AGPL-3.0-only

// Package writer is audit Pattern A: it inserts a prepared audit.Event inside
// the caller's database transaction, so the event commits together with the
// mutation it describes, or not at all (audit-system.md section 4.1).
//
// Write takes a pgx.Tx, never a pool, so an audit write outside a transaction
// does not compile. Any failure aborts the caller's transaction: the writer
// rolls it back before returning, so a caller that ignores the error and
// commits anyway still cannot persist the mutation (Commit then fails with
// pgx.ErrTxClosed). That is the fail-closed guarantee.
package writer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/paulmataruso/easyftp/internal/audit"
)

// Typed errors. Use errors.Is.
var (
	// ErrInvalidEvent: the event failed catalogue validation or canonicalisation.
	ErrInvalidEvent = errors.New("audit: invalid event")
	// ErrStore: the audit store rejected or failed the insert.
	ErrStore = errors.New("audit: store failure")
	// ErrNoTx: Write was called without a transaction.
	ErrNoTx = errors.New("audit: writer requires a transaction")
)

// Error wraps the underlying cause with one of the sentinel kinds.
type Error struct {
	Kind      error // ErrInvalidEvent, ErrStore or ErrNoTx
	EventType string
	Err       error
}

func (e *Error) Error() string {
	if e.Err == nil {
		return fmt.Sprintf("%v (%s)", e.Kind, e.EventType)
	}
	return fmt.Sprintf("%v (%s): %v", e.Kind, e.EventType, e.Err)
}
func (e *Error) Unwrap() []error { return []error{e.Kind, e.Err} }

const insertSQL = `INSERT INTO audit.events (
  id, occurred_at, content_hash, event_type, category, outcome, severity,
  actor_type, actor_user_id, actor_username, actor_kind, actor_role, client_id, project_id,
  object_type, object_id, object_name, object_path, target_path, previous_value, new_value,
  source, source_ip, user_agent, session_ref, request_id, correlation_id, transfer_id,
  failure_reason, metadata, schema_version)
VALUES ($1::uuid, $2, $3, $4, $5, $6, $7,
  $8, $9::uuid, $10, $11, $12, $13::uuid, $14::uuid,
  $15, $16::uuid, $17, $18, $19, $20::jsonb, $21::jsonb,
  $22, $23::inet, $24, $25, $26, $27::uuid, $28::uuid,
  $29, $30::jsonb, $31)
RETURNING recorded_at`

func nz(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func jb(m map[string]any) (any, error) {
	if m == nil {
		return nil, nil
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

// Write prepares (normalises, redacts, validates, hashes) and inserts ev in
// tx. ev.ID is generated (UUIDv7) when empty and OccurredAt defaults to now.
// On success ev.RecordedAt is set from the database clock. On any error the
// transaction is rolled back (see package doc) and a *Error is returned.
func Write(ctx context.Context, tx pgx.Tx, ev *audit.Event) error {
	if tx == nil {
		return &Error{Kind: ErrNoTx}
	}
	if ev == nil {
		_ = tx.Rollback(context.WithoutCancel(ctx))
		return &Error{Kind: ErrInvalidEvent, Err: errors.New("nil event")}
	}
	fail := func(kind error, err error) error {
		// Abort the caller's transaction. The rollback error is irrelevant: the
		// transaction may already be aborted by the server.
		_ = tx.Rollback(context.WithoutCancel(ctx))
		return &Error{Kind: kind, EventType: ev.EventType, Err: err}
	}
	if ev.ID == "" {
		ev.ID = audit.NewUUIDv7(time.Now())
	}
	if ev.OccurredAt.IsZero() {
		ev.OccurredAt = time.Now()
	}
	if err := ev.Prepare(); err != nil {
		return fail(ErrInvalidEvent, err)
	}
	pv, err := jb(ev.PreviousValue)
	if err != nil {
		return fail(ErrInvalidEvent, err)
	}
	nv, err := jb(ev.NewValue)
	if err != nil {
		return fail(ErrInvalidEvent, err)
	}
	md, err := jb(ev.Metadata)
	if err != nil {
		return fail(ErrInvalidEvent, err)
	}
	var ip any
	if ev.SourceIP.IsValid() {
		ip = ev.SourceIP.String()
	}
	var recorded time.Time
	err = tx.QueryRow(ctx, insertSQL,
		ev.ID, ev.OccurredAt, ev.ContentHash, ev.EventType, ev.Category, string(ev.Outcome), string(ev.Severity),
		string(ev.ActorType), nz(ev.ActorUserID), nz(ev.ActorUsername), nz(ev.ActorKind), nz(ev.ActorRole), nz(ev.ClientID), nz(ev.ProjectID),
		nz(ev.ObjectType), nz(ev.ObjectID), nz(ev.ObjectName), nz(ev.ObjectPath), nz(ev.TargetPath), pv, nv,
		string(ev.Source), ip, nz(ev.UserAgent), nz(ev.SessionRef), nz(ev.RequestID), nz(ev.CorrelationID), nz(ev.TransferID),
		nz(ev.FailureReason), md, ev.SchemaVer).Scan(&recorded)
	if err != nil {
		return fail(ErrStore, err)
	}
	ev.RecordedAt = recorded.UTC()
	return nil
}

// WriteAll writes several events (e.g. a parent and its per-item events) in
// order; the first failure aborts the transaction.
func WriteAll(ctx context.Context, tx pgx.Tx, evs ...*audit.Event) error {
	for _, ev := range evs {
		if err := Write(ctx, tx, ev); err != nil {
			return err
		}
	}
	return nil
}

// Beginner starts transactions (*pgxpool.Pool satisfies it).
type Beginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Record writes ev in its own short transaction. It is for events that
// describe no other database mutation (worker and system events). Request
// handlers and services must use Write inside the mutation's transaction.
func Record(ctx context.Context, db Beginner, ev *audit.Event) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return &Error{Kind: ErrStore, EventType: ev.EventType, Err: err}
	}
	if err := Write(ctx, tx, ev); err != nil { // Write already rolled back
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return &Error{Kind: ErrStore, EventType: ev.EventType, Err: err}
	}
	return nil
}
