// SPDX-License-Identifier: AGPL-3.0-only

package authn

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
)

type ctxKey int

const (
	ctxSession ctxKey = iota
	ctxUser
)

// SessionFromContext returns the session loaded by LoadSession.
func SessionFromContext(ctx context.Context) (*Session, bool) {
	s, ok := ctx.Value(ctxSession).(*Session)
	return s, ok && s != nil
}

// UserFromContext returns the authenticated user loaded by LoadSession.
func UserFromContext(ctx context.Context) (*User, bool) {
	u, ok := ctx.Value(ctxUser).(*User)
	return u, ok && u != nil
}

// WithSession returns ctx carrying a session and user (also useful in tests).
func WithSession(ctx context.Context, s *Session, u *User) context.Context {
	return context.WithValue(context.WithValue(ctx, ctxSession, s), ctxUser, u)
}

// Middleware bundles the HTTP helpers. No routes are registered here.
type Middleware struct {
	Sessions *SessionManager
	Cookies  CookieConfig
	CSRF     *CSRF
	// OnUnauthorized / OnForbidden override the default JSON responses.
	OnUnauthorized http.HandlerFunc
	OnForbidden    http.HandlerFunc
}

func writeErr(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
}

func (m *Middleware) unauthorized(w http.ResponseWriter, r *http.Request) {
	if m.OnUnauthorized != nil {
		m.OnUnauthorized(w, r)
		return
	}
	writeErr(w, http.StatusUnauthorized, "unauthenticated")
}

func (m *Middleware) forbidden(w http.ResponseWriter, r *http.Request) {
	if m.OnForbidden != nil {
		m.OnForbidden(w, r)
		return
	}
	writeErr(w, http.StatusForbidden, "csrf")
}

// LoadSession resolves the session cookie, if any, into the request context.
// It never rejects; pair with RequireAuth. Dead cookies are cleared, and
// responses are marked no-store.
func (m *Middleware) LoadSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if tok := m.Cookies.Token(r); tok != "" {
			s, u, err := m.Sessions.Validate(r.Context(), tok)
			switch {
			case err == nil:
				w.Header().Set("Cache-Control", "no-store")
				r = r.WithContext(WithSession(r.Context(), s, u))
			case errors.Is(err, ErrNoSession), errors.Is(err, ErrSessionExpired), errors.Is(err, ErrSessionRevoked):
				http.SetCookie(w, m.Cookies.Clear())
			default:
				writeErr(w, http.StatusServiceUnavailable, "unavailable")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// RequireAuth rejects requests without a loaded session with 401.
func (m *Middleware) RequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := SessionFromContext(r.Context()); !ok {
			m.unauthorized(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireCSRF enforces the CSRF token (and Origin) on state-changing methods.
// It must run after LoadSession; with no session it answers 401.
func (m *Middleware) RequireCSRF(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if SafeMethod(r.Method) {
			next.ServeHTTP(w, r)
			return
		}
		s, ok := SessionFromContext(r.Context())
		if !ok {
			m.unauthorized(w, r)
			return
		}
		if err := m.CSRF.Check(s, r); err != nil {
			m.forbidden(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
