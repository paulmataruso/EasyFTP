// SPDX-License-Identifier: AGPL-3.0-only

// Package storetest holds helpers for integration tests against a real
// PostgreSQL. Tests are skipped unless EASYFTP_TEST_DATABASE_URL is set (a URL
// for a role with DML on schema app, e.g. easyftp_app, on a migrated database).
package storetest

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// EnvURL is the environment variable that enables the integration tests.
const EnvURL = "EASYFTP_TEST_DATABASE_URL"

// Pool returns a pool on the test database, or skips the test. The database is
// emptied of app data first, so never point it at real data.
func Pool(t testing.TB) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv(EnvURL)
	if url == "" {
		t.Skipf("%s not set; skipping database integration test", EnvURL)
	}
	pool, err := pgxpool.New(context.Background(), url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	// Test packages run in parallel processes against one database: serialise
	// them with a session advisory lock held on a dedicated connection.
	conn, err := pool.Acquire(context.Background())
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if _, err := conn.Exec(context.Background(), "SELECT pg_advisory_lock(7461234)"); err != nil {
		t.Fatalf("advisory lock: %v", err)
	}
	t.Cleanup(func() {
		Reset(t, pool)
		_, _ = conn.Exec(context.Background(), "SELECT pg_advisory_unlock(7461234)")
		conn.Release()
		pool.Close()
	})
	Reset(t, pool)
	return pool
}

// Reset deletes rows of the tables the store tests touch, children first.
func Reset(t testing.TB, pool *pgxpool.Pool) {
	t.Helper()
	for _, tbl := range []string{
		"pinned_projects", "notification_preferences", "client_member_access", "folder_rules",
		"project_grants", "project_usage", "projects", "sessions", "one_time_tokens", "auth_throttle",
		"branding_state", "branding_assets", "settings", "users", "staff_roles", "clients",
	} {
		if _, err := pool.Exec(context.Background(), "DELETE FROM app."+tbl); err != nil {
			t.Fatalf("reset %s: %v", tbl, err)
		}
	}
}
