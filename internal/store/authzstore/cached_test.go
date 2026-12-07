// SPDX-License-Identifier: AGPL-3.0-only

package authzstore_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/authzstore"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
	"github.com/paulmataruso/easyftp/internal/store/storetest"
)

// countDB counts the snapshot loads that reach the database.
type countDB struct {
	sqlc.DBTX
	loads atomic.Int64
}

func (c *countDB) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if strings.Contains(sql, "name: LoadAuthzSnapshot ") {
		c.loads.Add(1)
	}
	return c.DBTX.QueryRow(ctx, sql, args...)
}
func (c *countDB) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	return c.DBTX.Exec(ctx, sql, args...)
}
func (c *countDB) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return c.DBTX.Query(ctx, sql, args...)
}

func TestCachedServesHitsAndNeverServesARevokedGrant(t *testing.T) {
	pool := storetest.Pool(t)
	q := store.Queries(pool)
	w := seed(t, q)
	db := &countDB{DBTX: pool}
	c := authzstore.NewCached(db)
	ctx := context.Background()
	u, p := ids.String(w.master), ids.String(w.project)
	allowed := func() bool {
		t.Helper()
		snap, err := c.LoadSnapshot(ctx, u, p)
		if err != nil {
			t.Fatal(err)
		}
		return authz.Evaluate(snap, "/", time.Now()).Has(authz.PermUpload)
	}

	for range 3 { // every call must run: no short-circuiting
		if !allowed() {
			t.Fatal("master must be able to upload through the client grant")
		}
	}
	if n := db.loads.Load(); n != 1 {
		t.Fatalf("3 calls with no change must be 1 database load, got %d", n)
	}

	// Revoke the client grant: the revision moves with the commit, the next call reloads and denies.
	snap, _ := c.LoadSnapshot(ctx, u, p)
	var gid string
	for _, g := range snap.Grants {
		if g.PrincipalType == authz.PrincipalClient {
			gid = g.ID
		}
	}
	id, err := ids.Parse(gid)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.RevokeProjectGrant(ctx, sqlc.RevokeProjectGrantParams{ID: id, ProjectID: w.project, RevokedBy: w.admin}); err != nil {
		t.Fatal(err)
	}
	if allowed() {
		t.Fatal("a revoked grant was served from the cache after the revision changed")
	}
	if n := db.loads.Load(); n != 2 {
		t.Fatalf("revocation must force exactly one reload, loads=%d", n)
	}
}

func TestAccessRevisionMovesOnAccessChangesNotOnLogins(t *testing.T) {
	pool := storetest.Pool(t)
	q := store.Queries(pool)
	w := seed(t, q)
	ctx := context.Background()
	rev := func() int64 {
		t.Helper()
		r, err := authzstore.New(pool).Revision(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r0 := rev()
	if err := q.RecordLoginSuccess(ctx, w.master); err != nil {
		t.Fatal(err)
	}
	if rev() != r0 {
		t.Fatal("a login must not move the access revision")
	}
	if _, err := q.SetUserProtocols(ctx, sqlc.SetUserProtocolsParams{ID: w.master, AllowedProtocols: []string{"sftp"}}); err != nil {
		t.Fatal(err)
	}
	r1 := rev()
	if r1 <= r0 {
		t.Fatal("changing a user's protocols must move the access revision")
	}
	if _, err := q.CreateFolderRule(ctx, sqlc.CreateFolderRuleParams{ID: ids.NewUUID(), ProjectID: w.project,
		Path: "/x", Audience: "clients", Allowed: []string{"list"}, CreatedBy: w.admin}); err != nil {
		t.Fatal(err)
	}
	if rev() <= r1 {
		t.Fatal("a folder rule must move the access revision")
	}
}

func TestLoadSnapshotsBatchMatchesSingle(t *testing.T) {
	pool := storetest.Pool(t)
	w := seed(t, store.Queries(pool))
	s := authzstore.New(pool)
	ctx := context.Background()
	for _, u := range []string{ids.String(w.master), ids.String(w.memberSel), ids.String(w.staffDirect)} {
		one, err := s.LoadSnapshot(ctx, u, ids.String(w.project))
		if err != nil {
			t.Fatal(err)
		}
		many, err := s.LoadSnapshots(ctx, u, []string{ids.String(w.project), ids.New()})
		if err != nil {
			t.Fatal(err)
		}
		if len(many) != 1 {
			t.Fatalf("batch returned %d snapshots, want 1 (unknown project absent)", len(many))
		}
		now := time.Now()
		if a, b := authz.Evaluate(one, "/", now).Permissions, authz.Evaluate(many[ids.String(w.project)], "/", now).Permissions; a != b {
			t.Fatalf("batch %v != single %v", b, a)
		}
	}
}
