// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"github.com/paulmataruso/easyftp/internal/diskfloor"
	"log/slog"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/paulmataruso/easyftp/internal/auditlog"
	"github.com/paulmataruso/easyftp/internal/authn"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/authnstore"
	"github.com/paulmataruso/easyftp/internal/store/authzstore"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// Propagator pushes identity changes to SFTPGo (provision.Propagator). Optional.
type Propagator interface {
	UserChanged(id string)
	UserSuspended(id string)
	ClientChanged(id string)
	ProjectChanged(id string)
}

type noopPropagator struct{}

func (noopPropagator) UserChanged(string)    {}
func (noopPropagator) UserSuspended(string)  {}
func (noopPropagator) ClientChanged(string)  {}
func (noopPropagator) ProjectChanged(string) {}

// Deps is everything the request pipeline and the handlers need.
type Deps struct {
	DB        store.TxBeginnerDBTX // the app pool
	TLSMode   string
	PublicURL string
	// TrustedProxies are the proxies whose X-Forwarded-For is believed
	// (Caddy in compose). Empty: the TCP peer is always the client.
	TrustedProxies []netip.Prefix
	Hasher         authn.PasswordHasher
	Policy         authn.Policy
	CSRF           *authn.CSRF
	Audit          auditlog.Writer
	Log            *slog.Logger
	Clock          authn.Clock // nil: wall clock
	// Optional overrides; zero values mean the package defaults.
	SessionCfg  *authn.SessionConfig
	ThrottleCfg *authn.ThrottleConfig
	TokenCfg    *authn.TokenConfig
	// GuardEnforce makes the authorization guard answer 500 when a handler
	// finished without recording an authorization decision. It is always
	// logged. Keep true (fail closed) everywhere; tests rely on it.
	GuardEnforce bool
	ClamAV       bool
	// Propagator may be nil (no-op). Call it after the commit, never inside the tx.
	Propagator Propagator
	// MaxBodyBytes bounds JSON request bodies (default 1 MiB).
	MaxBodyBytes int64

	// Optional services, wired in serve.go. A handler that needs one that is
	// nil answers 503 `unavailable`; it never panics. Declared in deps_ext.go.
	SFTPGo SFTPGoAdmin // live protocol sessions (dashboard, end session)
	Kill   KillSwitch  // audit kill-switch state (dashboard, audit status, mutations)
	Ext    Extensions  // later-phase services (files, scan, mail, ...)
}

// core is the state shared by the handlers (embedded in Server).
type core struct {
	d         Deps
	floor     *diskfloor.Floor // free-space floor; tests may preset it
	floorOnce sync.Once
	q         *sqlc.Queries
	users     *authnstore.Users
	sessions  *authn.SessionManager
	auth      *authn.Authenticator
	tokens    *authn.TokenService
	cookies   authn.CookieConfig
	reauth    *reauthStore
	limits    *limiter
	denials   *limiter
	// authz is the shared authorization helper for handlers.
	authz *authzHelper
	// prop is never nil.
	prop Propagator
	// minLength is the password minimum length from the security settings (0: the deployment policy).
	minLength atomic.Int32
}

// App is the wired request pipeline.
type App struct {
	// API implements the generated operations.
	API *Server
	// Middlewares and StrictMiddlewares are in execution order, outermost
	// first; pass them to Options unchanged.
	Middlewares       []gen.MiddlewareFunc
	StrictMiddlewares []gen.StrictMiddlewareFunc
}

// NewApp wires stores, authn, authz and the middleware chain.
func NewApp(d Deps) *App {
	if d.MaxBodyBytes <= 0 {
		d.MaxBodyBytes = 1 << 20
	}
	users := authnstore.NewUsers(d.DB)
	sm := authn.NewSessionManager(authnstore.NewSessions(d.DB), users)
	sm.Clock = d.Clock
	if d.SessionCfg != nil {
		sm.Cfg = *d.SessionCfg
	}
	th := authn.NewThrottle(authnstore.NewThrottle(d.DB))
	th.Clock = d.Clock
	if d.ThrottleCfg != nil {
		th.Cfg = *d.ThrottleCfg
	}
	tk := authn.NewTokenService(authnstore.NewTokens(d.DB))
	tk.Clock = d.Clock
	if d.TokenCfg != nil {
		tk.Cfg = *d.TokenCfg
	}
	c := &core{
		d: d, q: store.Queries(d.DB), users: users, sessions: sm, tokens: tk,
		auth:    &authn.Authenticator{Users: users, Hasher: d.Hasher, Throttle: th, Sessions: sm, Clock: d.Clock},
		cookies: authn.CookiesForTLSMode(d.TLSMode), reauth: newReauthStore(),
		limits: newLimiter(), denials: newLimiter(), prop: noopPropagator{},
	}
	if d.Propagator != nil {
		c.prop = d.Propagator
	}
	c.reloadRuntimeSettings(context.Background())
	srv := &Server{tlsMode: d.TLSMode, log: d.Log, core: c}
	c.authz = &authzHelper{c: c, a: authz.Authorizer{Store: authzstore.New(d.DB)}}
	a := &App{API: srv}
	a.Middlewares = []gen.MiddlewareFunc{
		c.requestID, c.realIP, c.bodyLimit, officeAuthHeader, c.loadSession, c.adminIPGate, ShareCookieMiddleware, c.originAndCSRF, c.jsonOnly,
	}
	a.StrictMiddlewares = []gen.StrictMiddlewareFunc{c.guard}
	return a
}

func (c *core) now() time.Time {
	if c.d.Clock != nil {
		return c.d.Clock()
	}
	return time.Now()
}

func (c *core) logger() *slog.Logger {
	if c.d.Log != nil {
		return c.d.Log
	}
	return slog.Default()
}

// Authenticator returns the shared credential verifier (web login and the
// SFTPGo external-auth hook use one throttle).
func (s *Server) Authenticator() *authn.Authenticator { return s.auth }
