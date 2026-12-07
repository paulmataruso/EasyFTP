// SPDX-License-Identifier: AGPL-3.0-only

package writer

import (
	"context"
	"net/netip"
	"time"

	"github.com/paulmataruso/easyftp/internal/audit"
)

// Request is the origin of an operation: who, from where, over which channel.
// Services put it in the context once (typically in HTTP middleware) and every
// event they record picks it up via NewEvent.
type Request struct {
	ActorType     audit.ActorType // default: ActorAnonymous when ActorUserID is empty, ActorUser otherwise
	ActorUserID   string
	ActorUsername string
	ActorKind     string // admin|staff|client
	ActorRole     string // portal_admin | staff:<role> | client_master | client_member
	ClientID      string
	Source        audit.Source // web|api|share|sftp|...; default "system"
	IP            netip.Addr
	UserAgent     string
	SessionRef    string // session ID, never the token
	RequestID     string
	CorrelationID string
}

type ctxKey struct{}

// WithRequest returns ctx carrying r.
func WithRequest(ctx context.Context, r Request) context.Context {
	return context.WithValue(ctx, ctxKey{}, r)
}

// RequestFrom returns the Request in ctx (zero value when absent).
func RequestFrom(ctx context.Context) Request {
	r, _ := ctx.Value(ctxKey{}).(Request)
	return r
}

// NewEvent builds an event of the given type, outcome success and the
// catalogue's default severity, populated from the request context: actor, IP,
// user agent, channel, session, request id. Callers set the object, scope,
// change and metadata fields, and may override anything. The ID is a fresh
// UUIDv7 and OccurredAt is now.
func NewEvent(ctx context.Context, eventType string) *audit.Event {
	r := RequestFrom(ctx)
	now := time.Now().UTC().Truncate(time.Microsecond)
	ev := &audit.Event{
		ID: audit.NewUUIDv7(now), OccurredAt: now, EventType: eventType,
		Outcome: audit.OutcomeSuccess, Severity: audit.SevInfo,
		ActorType: r.ActorType, ActorUserID: r.ActorUserID, ActorUsername: r.ActorUsername,
		ActorKind: r.ActorKind, ActorRole: r.ActorRole, ClientID: r.ClientID,
		Source: r.Source, SourceIP: r.IP, UserAgent: r.UserAgent, SessionRef: r.SessionRef,
		RequestID: r.RequestID, CorrelationID: r.CorrelationID,
	}
	if d, ok := audit.Lookup(eventType); ok {
		ev.Category, ev.Severity = d.Category, d.Severity
	}
	if ev.ActorType == "" {
		if ev.ActorUserID != "" {
			ev.ActorType = audit.ActorUser
		} else {
			ev.ActorType = audit.ActorAnonymous
		}
	}
	if ev.Source == "" {
		ev.Source = "system"
	}
	return ev
}

// SystemEvent builds an event attributed to the system actor from the worker
// or CLI (source defaults to "worker").
func SystemEvent(eventType string, source audit.Source) *audit.Event {
	if source == "" {
		source = "worker"
	}
	return NewEvent(WithRequest(context.Background(), Request{ActorType: audit.ActorSystem, Source: source}), eventType)
}
