// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"

	"github.com/paulmataruso/easyftp/internal/authn"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
)

// decisionRec records whether a handler made an explicit authorization
// decision. The guard plants one in the context; Public, requireSession,
// requireCapability, requireClientScope and authz.ForProject set it.
type decisionRec struct{ made atomic.Bool }

func markDecided(ctx context.Context) {
	if d, ok := ctx.Value(keyDecision).(*decisionRec); ok {
		d.made.Store(true)
	}
}

// Public records that the handler is deliberately unauthenticated. Handlers
// of operations whose x-authz is `public` must call it first.
func Public(ctx context.Context) { markDecided(ctx) }

// allowedWhileMustChange are the operations a user with must_change_password
// may call (api.md section 1.3).
var allowedWhileMustChange = map[string]bool{"GetSession": true, "Logout": true, "ChangePassword": true}

// guard is the authorization enforcement StrictMiddleware:
//
//  1. a non-public operation without a session is 401 unauthenticated;
//  2. while must_change_password is set, a signed-in caller may use only
//     getSession, logout and changePassword (403 password_change_required);
//  3. after the handler returns, an explicit authorization decision must
//     have been recorded, else the response is withheld (500
//     authz_not_enforced) and an error is logged, so no route can skip authz.
//
// 501 stubs are exempt from (3).
func (c *core) guard(next gen.StrictHandlerFunc, opName string) gen.StrictHandlerFunc {
	meta, known := opsByStrict[opName]
	public := known && opIsPublic(meta)
	return func(ctx context.Context, w http.ResponseWriter, r *http.Request, req any) (any, error) {
		rec := &decisionRec{}
		ctx = context.WithValue(ctx, keyDecision, rec)
		if !public {
			u, ok := authn.UserFromContext(ctx)
			if !ok {
				return nil, &ProblemError{Status: http.StatusUnauthorized, Code: "unauthenticated"}
			}
			if u.MustChangePassword && !allowedWhileMustChange[opName] {
				return nil, &ProblemError{Status: http.StatusForbidden, Code: "password_change_required"}
			}
		}
		resp, err := next(ctx, w, r, req)
		if errors.Is(err, gen.ErrNotImplemented) {
			return resp, err
		}
		if !rec.made.Load() {
			c.logger().Error("handler returned without an authorization decision",
				"operation", opName, "method", r.Method, "path", logPath(r.URL.Path))
			if c.d.GuardEnforce {
				return nil, &ProblemError{Status: http.StatusInternalServerError, Code: "authz_not_enforced"}
			}
		}
		return resp, err
	}
}
