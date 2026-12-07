// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/auditlog"
	"github.com/paulmataruso/easyftp/internal/authn"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
	"github.com/paulmataruso/easyftp/internal/store/storetest"
)

const testOrigin = "http://easyftp.test"

// toggleWriter delegates to the real PGWriter and fails on demand.
type toggleWriter struct {
	inner auditlog.Writer
	fail  atomic.Bool
	spy   func(ctx context.Context, tx pgx.Tx, ev *audit.Event)
}

func (w *toggleWriter) Write(ctx context.Context, tx pgx.Tx, ev *audit.Event) error {
	if w.spy != nil {
		w.spy(ctx, tx, ev)
	}
	if w.fail.Load() {
		return context.DeadlineExceeded
	}
	return w.inner.Write(ctx, tx, ev)
}

type env struct {
	t      *testing.T
	pool   *pgxpool.Pool
	app    *App
	h      http.Handler
	writer *toggleWriter
	hasher *authn.Hasher
	tokens *authn.TokenService
}

type envOpt func(*Deps, *Options)

func newEnv(t *testing.T, tlsMode string, opts ...envOpt) *env {
	t.Helper()
	pool := storetest.Pool(t)
	if _, err := pool.Exec(context.Background(), "DELETE FROM app.email_outbox"); err != nil {
		t.Fatal(err)
	}
	hasher := authn.NewHasher(authn.Params{MemoryKiB: 64, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}, 8)
	csrf, err := authn.NewCSRF(bytes.Repeat([]byte("k"), 32), testOrigin)
	if err != nil {
		t.Fatal(err)
	}
	w := &toggleWriter{inner: auditlog.NewPGWriter()}
	d := Deps{DB: pool, TLSMode: tlsMode, PublicURL: testOrigin, Hasher: hasher, Policy: authn.DefaultPolicy(), CSRF: csrf,
		Audit: w, GuardEnforce: true}
	o := Options{TLSMode: tlsMode}
	for _, f := range opts {
		f(&d, &o)
	}
	app := NewApp(d)
	o.API = app.API
	o.Middlewares, o.StrictMiddlewares = app.Middlewares, app.StrictMiddlewares
	setEmailConfigured(t, pool, true)
	return &env{t: t, pool: pool, app: app, h: NewHandler(o), writer: w, hasher: hasher, tokens: app.API.tokens}
}

type userSpec struct {
	username, password string
	kind               string
	mustChange         bool
	status             string
	email              string
	noPassword         bool
}

// createUser inserts a user (admin, or staff/client are not needed here).
func (e *env) createUser(s userSpec) string {
	e.t.Helper()
	if s.kind == "" {
		s.kind = "admin"
	}
	if s.status == "" {
		s.status = "active"
	}
	hash := pgtype.Text{}
	if !s.noPassword {
		h, err := e.hasher.Hash(context.Background(), s.password)
		if err != nil {
			e.t.Fatal(err)
		}
		hash = pgtype.Text{String: h, Valid: true}
	}
	email := pgtype.Text{}
	if s.email != "" {
		email = pgtype.Text{String: s.email, Valid: true}
	}
	id := ids.NewUUID()
	role := pgtype.UUID{}
	if s.kind == "staff" {
		role = ids.NewUUID()
		if _, err := store.Queries(e.pool).CreateStaffRole(context.Background(), sqlc.CreateStaffRoleParams{ID: role, Name: "role-" + s.username, Capabilities: []string{}}); err != nil {
			e.t.Fatal(err)
		}
	}
	_, err := store.Queries(e.pool).CreateUser(context.Background(), sqlc.CreateUserParams{
		ID: id, Kind: s.kind, Username: s.username, Email: email, DisplayName: strings.ToUpper(s.username[:1]) + s.username[1:], Status: s.status, StaffRoleID: role,
		PasswordHash: hash, MustChangePassword: s.mustChange, AllowedProtocols: []string{}, SecurityStamp: ids.NewUUID(),
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return ids.String(id)
}

func (e *env) count(query string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *env) auditCount(eventType, userID string) int {
	return e.count(`SELECT count(*) FROM audit.events WHERE event_type=$1 AND (actor_user_id=$2 OR object_id=$2)`, eventType, mustPG(userID))
}

func mustPG(s string) pgtype.UUID { return ids.MustParse(s) }

// client is a cookie-and-CSRF-aware test client.
type client struct {
	t      *testing.T
	h      http.Handler
	cookie *http.Cookie
	csrf   string
	ip     string
	origin string
}

func (e *env) client() *client {
	return &client{t: e.t, h: e.h, ip: "192.0.2.10", origin: testOrigin}
}

func (c *client) do(method, path string, body any, hdr ...string) *httptest.ResponseRecorder {
	c.t.Helper()
	var rd *strings.Reader
	switch b := body.(type) {
	case nil:
		rd = strings.NewReader("")
	case string:
		rd = strings.NewReader(b)
	default:
		j, _ := json.Marshal(b)
		rd = strings.NewReader(string(j))
	}
	req := httptest.NewRequest(method, "/api/v1"+path, rd)
	req.RemoteAddr = c.ip + ":4000"
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.origin != "" {
		req.Header.Set("Origin", c.origin)
	}
	if c.csrf != "" {
		req.Header.Set("X-CSRF-Token", c.csrf)
	}
	if c.cookie != nil {
		req.AddCookie(&http.Cookie{Name: c.cookie.Name, Value: c.cookie.Value})
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	c.h.ServeHTTP(rec, req)
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == "ef_session" || ck.Name == "__Host-ef_session" {
			if ck.MaxAge < 0 || ck.Value == "" {
				c.cookie, c.csrf = nil, ""
			} else {
				c.cookie = ck
			}
		}
	}
	return rec
}

func (c *client) login(username, password string) *httptest.ResponseRecorder {
	rec := c.do("POST", "/auth/login", gen.LoginRequest{Username: username, Password: password})
	if rec.Code == 200 {
		var info gen.SessionInfo
		if err := json.Unmarshal(rec.Body.Bytes(), &info); err != nil {
			c.t.Fatal(err)
		}
		c.csrf = info.CsrfToken
	}
	return rec
}

func problemOf(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var p map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatalf("not json: %d %s", rec.Code, rec.Body)
	}
	return p
}

func expect(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status %d, want %d: %s", rec.Code, status, rec.Body)
	}
	if code != "" {
		if p := problemOf(t, rec); p["code"] != code {
			t.Fatalf("code %v, want %s: %s", p["code"], code, rec.Body)
		}
	}
}

func pgText(s string) pgtype.Text { return pgtype.Text{String: s, Valid: true} }

// setEmailConfigured stores (or removes) a sendable SMTP configuration. newEnv
// turns it on, because most flows under test send invitations.
func setEmailConfigured(t *testing.T, pool *pgxpool.Pool, on bool) {
	t.Helper()
	q := `DELETE FROM app.settings WHERE section = 'email'`
	if on {
		q = `INSERT INTO app.settings (section, value, version, updated_at)
VALUES ('email', '{"enabled":true,"smtp_host":"smtp.example.test","smtp_port":587,"smtp_security":"starttls","from_address":"ef@example.test"}', 1, now())
ON CONFLICT (section) DO UPDATE SET value = EXCLUDED.value`
	}
	if _, err := pool.Exec(context.Background(), q); err != nil {
		t.Fatal(err)
	}
}
