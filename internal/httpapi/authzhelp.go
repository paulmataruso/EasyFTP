// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/auditlog"
	"github.com/paulmataruso/easyftp/internal/authn"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
)

// errNotFound is the one response for every denial (invariant I3).
func errNotFound() *ProblemError {
	return &ProblemError{Status: http.StatusNotFound, Code: "not_found"}
}

func errUnauthenticated() *ProblemError {
	return &ProblemError{Status: http.StatusUnauthorized, Code: "unauthenticated"}
}

// subjectCache loads the authz.Subject of the signed-in user once per request.
type subjectCache struct {
	userID string
	once   sync.Once
	subj   authz.Subject
	err    error
}

// subject returns the caller's authz.Subject (user, staff capabilities, client).
func (c *core) subject(ctx context.Context) (authz.Subject, error) {
	sc, ok := ctx.Value(keySubject).(*subjectCache)
	if !ok {
		return authz.Subject{}, errUnauthenticated()
	}
	sc.once.Do(func() { sc.subj, sc.err = c.loadSubject(ctx, sc.userID) })
	return sc.subj, sc.err
}

func (c *core) loadSubject(ctx context.Context, userID string) (authz.Subject, error) {
	id, err := ids.Parse(userID)
	if err != nil {
		return authz.Subject{}, errNotFound()
	}
	row, err := c.q.GetUserWithRole(ctx, id)
	if err != nil {
		return authz.Subject{}, err
	}
	u := authz.User{
		ID: ids.String(row.ID), DisplayName: row.DisplayName, Kind: authz.UserKind(row.Kind), Status: authz.UserStatus(row.Status),
	}
	for _, cp := range row.StaffCapabilities {
		u.Capabilities = append(u.Capabilities, authz.Capability(cp))
	}
	s := authz.Subject{User: u}
	if row.ClientID.Valid {
		u.ClientID = ids.String(row.ClientID)
		u.ClientRole = authz.ClientRole(row.ClientRole.String)
		u.MemberAccessMode = authz.MemberAccessMode(row.MemberAccessMode.String)
		cl, err := c.q.GetClient(ctx, row.ClientID)
		if err != nil {
			return authz.Subject{}, err
		}
		s.Client = &authz.Client{ID: ids.String(cl.ID), Name: cl.Name, Status: authz.ClientStatus(cl.Status)}
		s.User = u
	}
	return s, nil
}

// authzHelper is the shared authorization toolkit for handlers (see README).
// Every method records an authorization decision for the guard, whether it
// allows or denies. Denials are always the 404 not_found problem.
type authzHelper struct {
	c *core
	a authz.Authorizer
}

// deny logs security.access.denied (rate limited per user) and returns the
// uniform 404.
func (h *authzHelper) deny(ctx context.Context, rule string) error {
	if u, ok := authn.UserFromContext(ctx); ok {
		if allowed, _ := h.c.denials.allow(u.ID, 10, time.Minute); allowed {
			ev := auditlog.New(ctx, "security.access.denied", audit.OutcomeDenied,
				auditlog.Reason("not_permitted"), auditlog.Meta("rule", rule))
			// Best effort: a denial must not turn into a 503 and the 404 must not vary.
			if err := auditlog.Standalone(ctx, h.c.d.DB, h.c.d.Audit, ev); err != nil {
				h.c.logger().Warn("denial audit failed", "err", err)
			}
		}
	}
	return errNotFound()
}

// ForProject evaluates the caller's effective permissions at (project, path)
// (permissions.md section 3.4). The project must be visible to the caller,
// else 404; check specific permissions on the returned Decision with
// RequireProject or d.Has / d.Require.
func (h *authzHelper) ForProject(ctx context.Context, projectID, path string) (authz.Decision, error) {
	markDecided(ctx)
	u, ok := authn.UserFromContext(ctx)
	if !ok {
		return authz.Decision{}, errUnauthenticated()
	}
	d, err := h.a.Effective(ctx, u.ID, projectID, path, h.c.now())
	if err != nil {
		return authz.Decision{}, err
	}
	if !d.Visible() {
		return authz.Decision{}, h.deny(ctx, "project")
	}
	return d, nil
}

// RequireProject is ForProject plus a permission check; a visible project
// lacking the permission is also 404.
func (h *authzHelper) RequireProject(ctx context.Context, projectID, path string, need authz.PermSet) (authz.Decision, error) {
	d, err := h.ForProject(ctx, projectID, path)
	if err != nil {
		return d, err
	}
	if !d.Has(need) {
		return authz.Decision{}, h.deny(ctx, "project_permission")
	}
	return d, nil
}

// Principal is the authenticated caller.
type Principal struct {
	User    *authn.User
	Session *authn.Session
}

// requireSession records the decision for operations that any signed-in user
// may call ("session (any signed-in user)") and returns the caller.
func (c *core) requireSession(ctx context.Context) (Principal, error) {
	markDecided(ctx)
	u, ok := authn.UserFromContext(ctx)
	s, ok2 := authn.SessionFromContext(ctx)
	if !ok || !ok2 {
		return Principal{}, errUnauthenticated()
	}
	return Principal{User: u, Session: s}, nil
}

// requireCapability checks a company capability (authz.Can); a caller without
// it gets 404. Returns the subject for further scope checks.
func (c *core) requireCapability(ctx context.Context, cp authz.Capability) (authz.Subject, error) {
	markDecided(ctx)
	if _, ok := authn.UserFromContext(ctx); !ok {
		return authz.Subject{}, errUnauthenticated()
	}
	subj, err := c.subject(ctx)
	if err != nil {
		return authz.Subject{}, err
	}
	if !authz.Can(subj, cp) {
		return authz.Subject{}, c.authz.deny(ctx, "capability:"+string(cp))
	}
	return subj, nil
}

// requireClientScope checks that the caller is an active client user of
// clientID (invariant I8: clientID must come from the session, never from the
// request; pass subject.Client.ID when you have no other source) and, if cp
// is non-empty, holds that team capability. Anything else is 404.
func (c *core) requireClientScope(ctx context.Context, clientID string, cp authz.Capability) (authz.Subject, error) {
	markDecided(ctx)
	if _, ok := authn.UserFromContext(ctx); !ok {
		return authz.Subject{}, errUnauthenticated()
	}
	subj, err := c.subject(ctx)
	if err != nil {
		return authz.Subject{}, err
	}
	if !subj.Active() || subj.User.Kind != authz.KindClient || subj.Client == nil || subj.Client.ID != clientID ||
		(cp != "" && !authz.Can(subj, cp)) {
		return authz.Subject{}, c.authz.deny(ctx, "client_scope")
	}
	return subj, nil
}

// reauthWindow is how long a successful reauth satisfies step-up.
const reauthWindow = 5 * time.Minute

// requireStepUp returns 403 reauth_required unless the session reauthenticated
// within the window. Call it after the capability check.
func (c *core) requireStepUp(ctx context.Context) error {
	s, ok := authn.SessionFromContext(ctx)
	if !ok {
		return errUnauthenticated()
	}
	if until, ok := c.reauth.get(s.ID); !ok || !c.now().Before(until) {
		return &ProblemError{Status: http.StatusForbidden, Code: "reauth_required"}
	}
	return nil
}

// reauthStore holds reauth_valid_until per session. app.sessions has no such
// column yet (needs a migration), so it lives in process memory: a restart
// only forces one more password prompt.
type reauthStore struct {
	mu sync.Mutex
	m  map[string]time.Time
}

func newReauthStore() *reauthStore { return &reauthStore{m: map[string]time.Time{}} }

func (r *reauthStore) get(sessionID string) (time.Time, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	t, ok := r.m[sessionID]
	return t, ok
}

func (r *reauthStore) set(sessionID string, until time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.m) > 10000 {
		now := time.Now()
		for k, v := range r.m {
			if now.After(v) {
				delete(r.m, k)
			}
		}
	}
	r.m[sessionID] = until
}

func (r *reauthStore) drop(sessionID string) {
	r.mu.Lock()
	delete(r.m, sessionID)
	r.mu.Unlock()
}
