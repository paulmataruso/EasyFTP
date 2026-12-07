// SPDX-License-Identifier: AGPL-3.0-only

// Package auditlog is the request-side glue for audit events: the per-request
// context every event needs (actor, IP, user agent, request id, session id,
// channel), constructors for events, and the Writer seam behind which the
// audit insert lives (audit-system.md section 4, Pattern A).
//
// A handler builds events with New, then writes them inside the same
// transaction as the mutation:
//
//	err := store.WithTx(ctx, pool, func(tx pgx.Tx) error {
//	    ... mutate via store.Queries(tx) ...
//	    return auditlog.Write(ctx, s.audit, tx, auditlog.New(ctx, "auth.logout", audit.OutcomeSuccess))
//	})
//
// Any audit failure fails the transaction and surfaces as *Error, which the
// HTTP layer renders as 503 audit_unavailable (fail closed). Events with no
// business mutation (failed logins) use Standalone, a small transaction of
// their own.
package auditlog

import (
	"context"
	"errors"
	"net/netip"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/store"
)

// Actor identifies the authenticated user behind a request.
type Actor struct {
	UserID, Username, Kind, Role, ClientID string
}

// Request is the audit-relevant context of one HTTP request.
type Request struct {
	IP        netip.Addr
	UserAgent string
	RequestID string
	SessionID string // web session id, never the token
	Source    audit.Source
	Actor     *Actor // nil until the session is loaded or a login succeeds
}

type ctxKey struct{}

// WithRequest stores r in ctx.
func WithRequest(ctx context.Context, r Request) context.Context {
	return context.WithValue(ctx, ctxKey{}, r)
}

// FromContext returns the stored Request (zero value if none).
func FromContext(ctx context.Context) Request {
	r, _ := ctx.Value(ctxKey{}).(Request)
	return r
}

// WithActor returns ctx whose Request carries actor (and optionally a session id).
func WithActor(ctx context.Context, a Actor, sessionID string) context.Context {
	r := FromContext(ctx)
	r.Actor = &a
	if sessionID != "" {
		r.SessionID = sessionID
	}
	return WithRequest(ctx, r)
}

// Option customises an event built by New.
type Option func(*audit.Event)

// Object sets the object (type, id and display name).
func Object(typ, id, name string) Option {
	return func(e *audit.Event) { e.ObjectType, e.ObjectID, e.ObjectName = typ, id, name }
}

// Client sets client_id.
func Client(id string) Option { return func(e *audit.Event) { e.ClientID = id } }

// Project sets project_id.
func Project(id string) Option { return func(e *audit.Event) { e.ProjectID = id } }

// Reason sets failure_reason (required for failure, denied and unknown outcomes).
func Reason(r string) Option { return func(e *audit.Event) { e.FailureReason = r } }

// Meta adds one metadata key (must be allowed by the catalogue).
func Meta(k string, v any) Option {
	return func(e *audit.Event) {
		if e.Metadata == nil {
			e.Metadata = map[string]any{}
		}
		e.Metadata[k] = v
	}
}

// Previous and NewValue set the before/after documents.
func Previous(m map[string]any) Option { return func(e *audit.Event) { e.PreviousValue = m } }
func NewValue(m map[string]any) Option { return func(e *audit.Event) { e.NewValue = m } }

// Correlation sets correlation_id (bulk operations).
func Correlation(id string) Option { return func(e *audit.Event) { e.CorrelationID = id } }

// As overrides the actor, for events written before the context carries one
// (a successful login, an invitation accept, a password reset).
func As(a Actor) Option {
	return func(e *audit.Event) {
		e.ActorType, e.ActorUserID, e.ActorUsername, e.ActorKind, e.ActorRole = audit.ActorUser, a.UserID, a.Username, a.Kind, a.Role
		if a.ClientID != "" && e.ClientID == "" {
			e.ClientID = a.ClientID
		}
	}
}

// Anonymous marks the actor anonymous (unauthenticated callers) and records
// the claimed username, if any.
func Anonymous(username string) Option {
	return func(e *audit.Event) {
		e.ActorType, e.ActorUserID, e.ActorKind, e.ActorRole, e.ActorUsername = audit.ActorAnonymous, "", "", "", username
	}
}

// System marks the actor as the system.
func System() Option {
	return func(e *audit.Event) {
		e.ActorType, e.ActorUserID, e.ActorUsername, e.ActorKind, e.ActorRole = audit.ActorSystem, "", "", "", ""
	}
}

// AtSource overrides the channel (cli for admin bootstrap).
func AtSource(s audit.Source) Option { return func(e *audit.Event) { e.Source = s } }

// New builds an event with the request context filled in: actor, IP, user
// agent, request id, session id and channel (web unless overridden). The
// default severity comes from the catalogue. Call Prepare (done by the
// Writer) afterwards; New does not validate.
func New(ctx context.Context, typ string, outcome audit.Outcome, opts ...Option) *audit.Event {
	r := FromContext(ctx)
	now := time.Now().UTC()
	e := &audit.Event{
		ID: audit.NewUUIDv7(now), OccurredAt: now, EventType: typ, Outcome: outcome,
		Severity: audit.SevInfo, ActorType: audit.ActorAnonymous, Source: r.Source,
		SourceIP: r.IP, UserAgent: r.UserAgent, RequestID: r.RequestID, SessionRef: r.SessionID,
	}
	if e.Source == "" {
		e.Source = "web"
	}
	if d, ok := audit.Lookup(typ); ok {
		e.Category = d.Category
		if d.Severity != "" {
			e.Severity = d.Severity
		}
	}
	if r.Actor != nil {
		As(*r.Actor)(e)
	}
	for _, o := range opts {
		o(e)
	}
	return e
}

// Writer persists an audit event inside the caller's transaction. The
// implementation prepares (validates, redacts, hashes) the event itself.
type Writer interface {
	Write(ctx context.Context, tx pgx.Tx, ev *audit.Event) error
}

// ErrUnavailable marks every audit write failure; errors.Is matches it.
var ErrUnavailable = errors.New("auditlog: audit unavailable")

// Error wraps a failed audit write. The HTTP layer maps it to 503
// audit_unavailable.
type Error struct{ Err error }

func (e *Error) Error() string        { return "audit write failed: " + e.Err.Error() }
func (e *Error) Unwrap() error        { return e.Err }
func (e *Error) Is(target error) bool { return target == ErrUnavailable }

// Write writes every event with w in tx, wrapping any failure in *Error so
// the surrounding WithTx rolls back (fail closed).
func Write(ctx context.Context, w Writer, tx pgx.Tx, evs ...*audit.Event) error {
	for _, ev := range evs {
		if err := w.Write(ctx, tx, ev); err != nil {
			return &Error{Err: err}
		}
	}
	return nil
}

// Standalone writes events in a transaction of their own, for security events
// with no business mutation (failed logins, denials).
func Standalone(ctx context.Context, pool store.TxBeginner, w Writer, evs ...*audit.Event) error {
	err := store.WithTx(ctx, pool, func(tx pgx.Tx) error { return Write(ctx, w, tx, evs...) })
	var ae *Error
	if err != nil && !errors.As(err, &ae) {
		return &Error{Err: err} // begin/commit failure: the event is not stored either
	}
	return err
}
