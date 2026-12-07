// SPDX-License-Identifier: AGPL-3.0-only

// Package e2e tests the audit pipeline against a real PostgreSQL. Set
// EASYFTP_TEST_DATABASE_URL to a superuser URL of a server prepared like
// deploy/postgres/initdb/01-roles.sh (roles easyftp_owner/app/worker/readonly
// exist), e.g. postgres://postgres:x@127.0.0.1:55437/postgres?sslmode=disable.
// Every test gets its own scratch database.
package e2e

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/audit/writer"
	"github.com/paulmataruso/easyftp/internal/migrations"
)

var dbSeq atomic.Int64

type env struct {
	t      *testing.T
	ctx    context.Context
	dbName string
	super  *pgxpool.Pool
	owner  *pgxpool.Pool
	app    *pgxpool.Pool
	work   *pgxpool.Pool
	key    ed25519.PrivateKey
	pub    ed25519.PublicKey
	url    func(user string) string
}

func superURL(t *testing.T) string {
	u := os.Getenv("EASYFTP_TEST_DATABASE_URL")
	if u == "" {
		t.Skip("EASYFTP_TEST_DATABASE_URL not set")
	}
	return u
}

func withUser(raw, user, pw, db string) string {
	u, err := url.Parse(raw)
	if err != nil {
		panic(err)
	}
	u.User = url.UserPassword(user, pw)
	u.Path = "/" + db
	return u.String()
}

const testPW = "e2e-test-password"

// newScratchDB creates an empty database owned by easyftp_owner.
func newScratchDB(t *testing.T) (string, func(string) string, *pgxpool.Pool) {
	t.Helper()
	raw := superURL(t)
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(admin.Close)
	for _, r := range []string{"easyftp_owner", "easyftp_app", "easyftp_worker", "easyftp_readonly"} {
		if _, err := admin.Exec(ctx, fmt.Sprintf(`ALTER ROLE %s PASSWORD '%s'`, r, testPW)); err != nil {
			t.Fatalf("roles must exist (see 01-roles.sh): %v", err)
		}
	}
	name := fmt.Sprintf("ef_e2e_%d_%d", os.Getpid(), dbSeq.Add(1))
	if _, err := admin.Exec(ctx, `CREATE DATABASE `+name+` OWNER easyftp_owner`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(context.Background(), `DROP DATABASE IF EXISTS `+name+` WITH (FORCE)`) })
	urlFor := func(user string) string {
		if user == "super" {
			return withUser(raw, mustUser(raw), mustPW(raw), name)
		}
		return withUser(raw, user, testPW, name)
	}
	super, err := pgxpool.New(ctx, urlFor("super"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(super.Close)
	for _, ext := range []string{"citext", "pg_trgm", "btree_gist"} {
		if _, err := super.Exec(ctx, `CREATE EXTENSION IF NOT EXISTS `+ext); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := super.Exec(ctx, `GRANT USAGE ON SCHEMA public TO easyftp_owner, easyftp_app, easyftp_worker, easyftp_readonly; GRANT CREATE ON SCHEMA public TO easyftp_owner`); err != nil {
		t.Fatal(err)
	}
	return name, urlFor, super
}

func mustUser(raw string) string { u, _ := url.Parse(raw); return u.User.Username() }
func mustPW(raw string) string   { u, _ := url.Parse(raw); p, _ := u.User.Password(); return p }

func openSQL(t *testing.T, dsn string) *sql.DB {
	d, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func newEnv(t *testing.T) *env {
	t.Helper()
	name, urlFor, super := newScratchDB(t)
	ctx := context.Background()
	r, err := migrations.New(openSQL(t, urlFor("easyftp_owner")))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Up(ctx); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	pool := func(user string, conns int32) *pgxpool.Pool {
		cfg, err := pgxpool.ParseConfig(urlFor(user))
		if err != nil {
			t.Fatal(err)
		}
		cfg.MaxConns = conns
		p, err := pgxpool.NewWithConfig(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(p.Close)
		return p
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return &env{t: t, ctx: ctx, dbName: name, super: super, owner: pool("easyftp_owner", 4), app: pool("easyftp_app", 64),
		work: pool("easyftp_worker", 8), key: priv, pub: pub, url: urlFor}
}

// ev builds a valid system event.
func ev() *audit.Event {
	e := writer.SystemEvent("system.startup", "worker")
	e.Metadata = map[string]any{"transport": "http"}
	return e
}

func (e *env) write(n int) {
	e.t.Helper()
	for i := 0; i < n; i++ {
		x := ev()
		x.Metadata["count"] = i
		if err := writer.Record(e.ctx, e.app, x); err != nil {
			e.t.Fatal(err)
		}
	}
}

func (e *env) scalar(pool *pgxpool.Pool, q string, args ...any) (v int64) {
	e.t.Helper()
	if err := pool.QueryRow(e.ctx, q, args...).Scan(&v); err != nil {
		e.t.Fatal(err)
	}
	return v
}

func isPgCode(err error, code string) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "SQLSTATE "+code)
}

func within(t *testing.T, d time.Duration, f func() bool, msg string) {
	t.Helper()
	dl := time.Now().Add(d)
	for time.Now().Before(dl) {
		if f() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("timeout: " + msg)
}

var _ = pgx.ErrNoRows

func pgxpoolFor(ctx context.Context, dsn string) (*pgxpool.Pool, error) { return pgxpool.New(ctx, dsn) }

func newKey(t *testing.T) ed25519.PrivateKey {
	_, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}
