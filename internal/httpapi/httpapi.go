// Package httpapi is the public HTTP server (port 8080).
package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/config"
	"github.com/paulmataruso/easyftp/internal/platform/httpx"
)

// Check is one readiness probe; a nil error means healthy.
type Check struct {
	Name string
	Run  func(ctx context.Context) error
}

// Options configures the public handler.
type Options struct {
	TLSMode string
	Checks  []Check
	Log     *slog.Logger
	// API implements the generated operations. Nil means the stub in which
	// everything except GET /meta answers 501 not_implemented.
	API gen.StrictServerInterface
	// Middlewares wrap every generated route at the net/http level, before
	// request decoding (request id, session, CSRF). The first one is outermost.
	Middlewares []gen.MiddlewareFunc
	// StrictMiddlewares wrap typed handlers and receive the operationId
	// (authorisation and audit lookups via gen.OpsMeta).
	StrictMiddlewares []gen.StrictMiddlewareFunc
}

// NewHandler builds the public router. Routes under /api/ that are not
// registered answer with a JSON 404 so the SPA fallback never swallows them.
func NewHandler(o Options) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", readyz(o))
	srv := &Server{tlsMode: o.TLSMode, log: o.Log}
	var api gen.StrictServerInterface = srv
	if o.API != nil {
		api = o.API
	}
	gen.HandlerWithOptions(
		gen.NewStrictHandlerWithOptions(api, o.StrictMiddlewares, gen.StrictHTTPServerOptions{
			RequestErrorHandlerFunc:  srv.requestError,
			ResponseErrorHandlerFunc: srv.responseError,
		}),
		gen.StdHTTPServerOptions{
			BaseURL:          "/api/v1",
			BaseRouter:       mux,
			Middlewares:      o.Middlewares,
			ErrorHandlerFunc: srv.requestError,
		})
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		WriteProblem(w, r, &ProblemError{Status: http.StatusNotFound, Code: "not_found"})
	})
	return securityHeaders(o.TLSMode, mux)
}

func readyz(o Options) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		type result struct {
			Status string `json:"status"`
			Error  string `json:"error,omitempty"`
		}
		checks := make(map[string]result, len(o.Checks))
		ok := true
		for _, c := range o.Checks {
			if err := c.Run(ctx); err != nil {
				ok = false
				checks[c.Name] = result{Status: "fail", Error: err.Error()}
				if o.Log != nil {
					o.Log.Warn("readiness check failed", "check", c.Name, "err", err)
				}
				continue
			}
			checks[c.Name] = result{Status: "ok"}
		}
		status, code := "ok", http.StatusOK
		if !ok {
			status, code = "unavailable", http.StatusServiceUnavailable
		}
		httpx.WriteJSON(w, code, map[string]any{"status": status, "checks": checks})
	}
}

func securityHeaders(tlsMode string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("X-Frame-Options", "DENY")
		// HSTS over plain HTTP is ignored by browsers and misleading; only
		// modes where this app is reached over TLS get it.
		if tlsMode == config.TLSAcme || tlsMode == config.TLSSelfSigned {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}
