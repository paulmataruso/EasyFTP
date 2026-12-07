// SPDX-License-Identifier: AGPL-3.0-only

// Package capturetest holds helpers for the database-backed capture tests.
// Tests are skipped unless EASYFTP_TEST_DATABASE_URL is set (see storetest). If
// the schema is missing it is migrated with EASYFTP_TEST_OWNER_URL.
package capturetest

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/paulmataruso/easyftp/internal/migrations"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store/storetest"
)

// World is the seeded identity the tests act as.
type World struct {
	ClientID, UserID, ProjectID, StorageKey string
	Username                                string
}

// Pool returns a clean pool on a migrated test database, or skips.
func Pool(t testing.TB) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv(storetest.EnvURL)
	if url == "" {
		t.Skipf("%s not set", storetest.EnvURL)
	}
	if owner := os.Getenv("EASYFTP_TEST_OWNER_URL"); owner != "" {
		migrate(t, owner)
	}
	pool := storetest.Pool(t)
	for _, tbl := range []string{"protocol_ops", "witness_state", "transfers"} {
		if _, err := pool.Exec(context.Background(), "DELETE FROM app."+tbl); err != nil {
			t.Fatalf("reset %s: %v", tbl, err)
		}
	}
	return pool
}

// Seed creates a client, a client user and one project.
func Seed(t testing.TB, pool *pgxpool.Pool) World {
	t.Helper()
	ctx := context.Background()
	w := World{ClientID: ids.New(), UserID: ids.New(), ProjectID: ids.New(), StorageKey: ids.New(), Username: "alice"}
	exec := func(q string, a ...any) {
		if _, err := pool.Exec(ctx, q, a...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`INSERT INTO app.clients (id, name, code, status, allowed_protocols) VALUES ($1,'Acme','acme','active','{sftp,ftps,webdav}')`, w.ClientID)
	exec(`INSERT INTO app.users (id, kind, username, display_name, status, client_id, password_hash, allowed_protocols, client_role, security_stamp)
		VALUES ($1,'client',$2,'Alice','active',$3,'x','{sftp,ftps,webdav}','master',$4)`, w.UserID, w.Username, w.ClientID, ids.New())
	exec(`INSERT INTO app.projects (id, code, name, primary_client_id, storage_key) VALUES ($1,'2026-001','Alpha',$2,$3)`, w.ProjectID, w.ClientID, w.StorageKey)
	return w
}

// CountEvents counts audit events of a type for a session reference.
func CountEvents(t testing.TB, pool *pgxpool.Pool, eventType, session string) int {
	t.Helper()
	var n int
	err := pool.QueryRow(context.Background(), `SELECT count(*) FROM audit.events WHERE event_type = $1 AND session_ref = $2`, eventType, session).Scan(&n)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// CountBySession counts every audit event of a session reference.
func CountBySession(t testing.TB, pool *pgxpool.Pool, session string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM audit.events WHERE session_ref = $1`, session).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Sprintf is fmt.Sprintf, kept here so tests build unique session ids tersely.
func Sprintf(f string, a ...any) string { return fmt.Sprintf(f, a...) }

// migrate brings the schema up when the capture tables are missing.
func migrate(t testing.TB, ownerURL string) {
	t.Helper()
	db, err := sql.Open("pgx", ownerURL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var reg sql.NullString
	if err := db.QueryRow("SELECT to_regclass('app.protocol_ops')::text").Scan(&reg); err != nil {
		t.Fatal(err)
	}
	if reg.Valid {
		return
	}
	r, err := migrations.New(db)
	if err == nil {
		_, err = r.Up(context.Background())
	}
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
}
