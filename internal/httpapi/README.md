# internal/httpapi: writing a handler

Request pipeline (outermost first): request id, real client IP (X-Forwarded-For only from `EASYFTP_TRUSTED_PROXIES`), body limit (1 MiB JSON, 10 MiB multipart), session load, Origin + CSRF (unsafe methods; public operations keep only the Origin check), JSON-only content type. Then, inside the typed layer, the **guard**: 401 for a non-public operation without a session, 403 `password_change_required` while `must_change_password` is set (only getSession, logout, changePassword pass), and after the handler returns it asserts an authorization decision was recorded; otherwise it logs an error and answers 500 `authz_not_enforced` (501 stubs exempt). Wiring: `httpapi.NewApp(Deps)` gives `API`, `Middlewares`, `StrictMiddlewares` for `Options`.

## 1. Add the method

Add a method on `*Server` in a new `h_<area>.go` with the generated signature (it takes over from `gen.Unimplemented`). Start with `if s.core == nil { return nil, gen.ErrNotImplemented }`.

## 2. Authorize FIRST (every path records a decision)

| x-authz | Call |
|---|---|
| `public` | `Public(ctx)` (add `s.publicLimit(...)` for rate limiting) |
| session (any signed-in user) | `p, err := s.requireSession(ctx)` (always scope data to `p.User`) |
| capability X | `subj, err := s.requireCapability(ctx, authz.CapX)` |
| project permission P | `d, err := s.authz.RequireProject(ctx, projectID, path, authz.PermP)` (or `ForProject` then inspect `d`) |
| client master team.* | `subj, err := s.requireClientScope(ctx, clientIDFromSession, authz.CapTeamX)`; the client id comes from the session subject (`s.subject(ctx)`), never the request (I8) |
| step-up | after the capability check: `s.requireStepUp(ctx)` (403 `reauth_required`) |

Every denial is a 404 `not_found` (and a rate-limited `security.access.denied` event). 403 is only for `reauth_required` and `password_change_required`. Return the error as is.

## 3. Mutate and audit in ONE transaction (Pattern A)

```go
err = s.tx(ctx, func(tx pgx.Tx) error {
    q := store.Queries(tx)                       // typed queries, classified errors
    row, err := q.DoThing(ctx, params)
    if err != nil { return err }
    return s.writeAudit(ctx, tx, auditlog.New(ctx, "project.updated", audit.OutcomeSuccess,
        auditlog.Project(id), auditlog.Client(cid), auditlog.Object("project", id, name)))
})
if err != nil { return nil, mapErr(err) }
s.prop.UserChanged(id)   // side effects (SFTPGo propagation, email) AFTER commit, never in fn: fn may be retried
```

`auditlog.New` fills actor, IP, UA, request id, session id, channel=web; the event must satisfy the catalogue (`audit.Lookup`: required fields, allowed metadata keys, reason for non-success). Any audit failure rolls the transaction back and becomes 503 `audit_unavailable`. Events with no business mutation (failed login) use `auditlog.Standalone`. Bind other stores to the tx (`authnstore.NewSessions(tx)`); email goes to `app.email_outbox` in the same tx (`s.outbox`).

## 4. Map errors

`mapErr(err)` handles audit failure (503), authz/store not found (404), unique violations (`username_taken`, `email_taken`, `code_taken`, `grant_exists`, ...), serialization failure and `authn.ErrBusy` (503). Validation problems: `validation(field, code, msg)` or `&ProblemError{Status: 400, Code: "validation_failed", Errors: ...}`. Anything unmapped becomes 500 `internal_error` without leaking text. Return `*ProblemError` as the error value; use typed 2xx response objects for success.

Tests: see `auth_harness_test.go` (`newEnv`, `createUser`, cookie/CSRF-aware `client`, `toggleWriter` to force audit failures) and `TestGuardEveryOperation`, which pushes every spec operation through the stack.
