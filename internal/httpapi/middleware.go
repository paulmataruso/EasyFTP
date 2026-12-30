// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/paulmataruso/easyftp/internal/auditlog"
	"github.com/paulmataruso/easyftp/internal/authn"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
)

type ctxKey int

const (
	keyDecision ctxKey = iota
	keyClientIP
	keySubject
	keyOfficeAuth // Authorization header of Document Server requests (h_office.go)
)

// ---------------------------------------------------------------- op meta

var (
	opsByPattern = map[string]gen.OpMeta{} // "POST /api/v1/auth/login"
	opsByStrict  = map[string]gen.OpMeta{} // "Login" (strict middleware operation name)
)

func init() {
	for _, m := range gen.OpsMeta {
		opsByPattern[m.Method+" /api/v1"+m.Path] = m
		opsByStrict[strings.ToUpper(m.OperationID[:1])+m.OperationID[1:]] = m
	}
}

// opIsPublic reports whether the spec marks the operation `public`.
func opIsPublic(m gen.OpMeta) bool {
	return len(m.Authz) > 0 && strings.HasPrefix(strings.TrimSpace(m.Authz[0]), "public")
}

func opOf(r *http.Request) (gen.OpMeta, bool) {
	m, ok := opsByPattern[r.Pattern]
	return m, ok
}

// ------------------------------------------------------------- request id

func validRequestID(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
		default:
			return false
		}
	}
	return true
}

// requestID accepts a sane client-supplied X-Request-Id or makes one, and
// echoes it on the response and on the request (WriteProblem reads it).
func (c *core) requestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-Id")
		if !validRequestID(id) {
			id = ids.New()
		}
		r.Header.Set("X-Request-Id", id)
		w.Header().Set("X-Request-Id", id)
		next.ServeHTTP(w, r)
	})
}

// ------------------------------------------------------------ real client IP

// ClientIP derives the caller's address: the TCP peer, or, when the peer is a
// trusted proxy, the right-most X-Forwarded-For entry that is not itself a
// trusted proxy (a left-most value is attacker controlled).
func ClientIP(r *http.Request, trusted []netip.Prefix) netip.Addr {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	var remote netip.Addr
	if err == nil {
		remote = peer.Addr().Unmap()
	} else if a, err := netip.ParseAddr(r.RemoteAddr); err == nil {
		remote = a.Unmap()
	}
	isTrusted := func(a netip.Addr) bool {
		for _, p := range trusted {
			if p.Contains(a) {
				return true
			}
		}
		return false
	}
	if !remote.IsValid() || !isTrusted(remote) {
		return remote
	}
	var hops []string
	for _, h := range r.Header.Values("X-Forwarded-For") {
		hops = append(hops, strings.Split(h, ",")...)
	}
	for i := len(hops) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			return remote // malformed chain: do not guess
		}
		a = a.Unmap()
		if !isTrusted(a) {
			return a
		}
	}
	return remote
}

func (c *core) realIP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := ClientIP(r, c.d.TrustedProxies)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), keyClientIP, ip)))
	})
}

func clientIPFrom(ctx context.Context) netip.Addr {
	a, _ := ctx.Value(keyClientIP).(netip.Addr)
	return a
}

// -------------------------------------------------------------- body limit

const multipartLimit = 10 << 20

// bodyLimit caps request bodies; an overrun surfaces as 413 payload_too_large.
func (c *core) bodyLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limit := c.d.MaxBodyBytes
		if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
			limit = multipartLimit
		} else if strings.HasPrefix(r.URL.Path, officeCallbackPrefix) {
			limit = officeCallbackLimit // carries the edit history of a session
		}
		if r.ContentLength > limit {
			WriteProblem(w, r, &ProblemError{Status: http.StatusRequestEntityTooLarge, Code: "payload_too_large"})
			return
		}
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, limit)
		}
		next.ServeHTTP(w, r)
	})
}

// ------------------------------------------------------------ session load

// loadSession resolves the cookie into the context (user, session, audit
// request context). It never rejects: the guard answers 401 where needed.
func (c *core) loadSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		req := auditlog.Request{IP: clientIPFrom(ctx), UserAgent: truncate(r.UserAgent(), 512),
			RequestID: r.Header.Get("X-Request-Id"), Source: "web"}
		if tok := c.cookies.Token(r); tok != "" {
			s, u, err := c.sessions.Validate(ctx, tok)
			switch {
			case err == nil:
				w.Header().Set("Cache-Control", "no-store")
				ctx = authn.WithSession(ctx, s, u)
				req.SessionID = s.ID
				req.Actor = &auditlog.Actor{UserID: u.ID, Username: u.Username, Kind: u.Kind}
				ctx = context.WithValue(ctx, keySubject, &subjectCache{userID: u.ID})
			case errors.Is(err, authn.ErrNoSession), errors.Is(err, authn.ErrSessionExpired), errors.Is(err, authn.ErrSessionRevoked):
				http.SetCookie(w, c.cookies.Clear())
			default:
				c.logger().Error("session validation failed", "err", err)
				WriteProblem(w, r, &ProblemError{Status: http.StatusServiceUnavailable, Code: "service_unavailable", RetryAfterSeconds: 5})
				return
			}
		}
		next.ServeHTTP(w, r.WithContext(auditlog.WithRequest(ctx, req)))
	})
}

func truncate(s string, n int) string {
	if len(s) > n {
		return strings.ToValidUTF8(s[:n], "")
	}
	return s
}

// -------------------------------------------------------- origin and CSRF

// originAndCSRF enforces, on unsafe methods: the strict Origin check (every
// operation, signed in or not), then the X-CSRF-Token for operations that
// need a session. Public operations (login, forgot/reset, accept, the public
// share POSTs, password check) skip the token but keep the Origin check. A
// request without a session passes through to the guard, which answers 401.
func (c *core) originAndCSRF(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if authn.SafeMethod(r.Method) {
			next.ServeHTTP(w, r)
			return
		}
		// The Document Server is not a browser: it sends no Origin and has no session.
		// Its callback is authenticated by its JWT and a signed link instead.
		if m, ok := opOf(r); ok && m.OperationID == "officeCallback" {
			next.ServeHTTP(w, r)
			return
		}
		if want := c.d.CSRF.PublicOrigin; want != "" && r.Header.Get("Origin") != want {
			WriteProblem(w, r, &ProblemError{Status: http.StatusForbidden, Code: "origin_invalid"})
			return
		}
		if m, ok := opOf(r); ok && opIsPublic(m) {
			next.ServeHTTP(w, r)
			return
		}
		if s, ok := authn.SessionFromContext(r.Context()); ok {
			if !c.d.CSRF.Verify(s, r.Header.Get(authn.CSRFHeader)) {
				WriteProblem(w, r, &ProblemError{Status: http.StatusForbidden, Code: "csrf_invalid"})
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// -------------------------------------------------------------- json only

// jsonOnly requires application/json on writes that carry a body
// (multipart/form-data only for branding assets).
func (c *core) jsonOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !authn.SafeMethod(r.Method) && (r.ContentLength != 0) {
			mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			ok := err == nil && mt == "application/json"
			if !ok && err == nil && mt == "multipart/form-data" && strings.Contains(r.Pattern, "branding") {
				ok = true
			}
			if !ok {
				WriteProblem(w, r, &ProblemError{Status: http.StatusUnsupportedMediaType, Code: "unsupported_media_type"})
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// ----------------------------------------------------------- rate limiter

// limiter is a small in-memory sliding-window counter for the public
// endpoints and denial logging. It is per process, which is enough for the
// single-instance deployment; durable limits live in app.auth_throttle.
type limiter struct {
	mu sync.Mutex
	m  map[string][]time.Time
}

func newLimiter() *limiter { return &limiter{m: map[string][]time.Time{}} }

// allow records a hit and reports whether it is within n per window. When
// refused, retry is the time until the oldest hit leaves the window.
func (l *limiter) allow(key string, n int, window time.Duration) (ok bool, retry time.Duration) {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.m) > 20000 {
		for k, v := range l.m {
			if len(v) == 0 || now.Sub(v[len(v)-1]) > window {
				delete(l.m, k)
			}
		}
	}
	hits := l.m[key]
	i := 0
	for i < len(hits) && now.Sub(hits[i]) > window {
		i++
	}
	hits = hits[i:]
	if len(hits) >= n {
		l.m[key] = hits
		return false, window - now.Sub(hits[0])
	}
	l.m[key] = append(hits, now)
	return true, 0
}
