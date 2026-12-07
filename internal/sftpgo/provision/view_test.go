// SPDX-License-Identifier: AGPL-3.0-only

package provision_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/sftpgo/provision"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
	"github.com/paulmataruso/easyftp/internal/store/storetest"
)

type countDB struct {
	sqlc.DBTX
	n atomic.Int64 // statements that reach the database
}

func (c *countDB) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	c.n.Add(1)
	return c.DBTX.QueryRow(ctx, sql, args...)
}
func (c *countDB) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	c.n.Add(1)
	return c.DBTX.Exec(ctx, sql, args...)
}
func (c *countDB) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	c.n.Add(1)
	return c.DBTX.Query(ctx, sql, args...)
}

type fixture struct {
	client, admin, master, member pgtype.UUID
	projects                      []pgtype.UUID // 6 projects, all granted to the client
	grants                        []pgtype.UUID
}

func seed(t *testing.T, q *sqlc.Queries) fixture {
	t.Helper()
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var f fixture
	f.client = ids.NewUUID()
	_, err := q.CreateClient(ctx, sqlc.CreateClientParams{ID: f.client, Name: "Harbor", Code: "harbor",
		AllowedProtocols: []string{"sftp"}, SharingEnabled: true, UploadRequestsEnabled: true})
	must(err)
	user := func(kind, name, role, mode string, client pgtype.UUID) pgtype.UUID {
		id := ids.NewUUID()
		p := sqlc.CreateUserParams{ID: id, Kind: kind, Username: name, DisplayName: name, Status: "active",
			AllowedProtocols: []string{"sftp"}, SecurityStamp: ids.NewUUID(), ClientID: client}
		if role != "" {
			p.ClientRole = pgtype.Text{String: role, Valid: true}
		}
		if mode != "" {
			p.MemberAccessMode = pgtype.Text{String: mode, Valid: true}
		}
		_, err := q.CreateUser(ctx, p)
		must(err)
		return id
	}
	f.admin = user("admin", "root-admin", "", "", pgtype.UUID{})
	f.master = user("client", "the-master", "master", "", f.client)
	f.member = user("client", "the-member", "member", "selected", f.client)
	for i, code := range []string{"p1", "p2", "p3", "p4", "p5", "p6"} {
		id := ids.NewUUID()
		_, err := q.CreateProject(ctx, sqlc.CreateProjectParams{ID: id, Code: code, Name: "Project " + code,
			PrimaryClientID: f.client, SharingEnabled: true, StorageKey: ids.NewUUID()})
		must(err)
		g := ids.NewUUID()
		_, err = q.CreateProjectGrant(ctx, sqlc.CreateProjectGrantParams{ID: g, ProjectID: id, PrincipalType: "client",
			PrincipalID: f.client, Profile: "contributor", CreatedBy: f.admin})
		must(err)
		f.projects, f.grants = append(f.projects, id), append(f.grants, g)
		if i < 2 { // the member was selected for p1 and p2 only
			_, err = q.UpsertMemberAccess(ctx, sqlc.UpsertMemberAccessParams{UserID: f.member, ProjectID: id,
				Profile: "read_only", CreatedBy: f.master})
			must(err)
		}
	}
	return f
}

func names(a *provision.Account) []string {
	var out []string
	for _, p := range a.Input.Projects {
		out = append(out, p.Code)
	}
	return out
}

// A 'selected' member is a candidate only for the projects the master picked,
// the master sees all of the client's projects, and a repeated build is served
// from the view with no snapshot or candidate statements.
func TestBuilderFiltersCandidatesAndCaches(t *testing.T) {
	pool := storetest.Pool(t)
	q := store.Queries(pool)
	f := seed(t, q)
	db := &countDB{DBTX: pool}
	b := provision.NewBuilder(db)
	ctx := context.Background()

	m, err := b.ByUsername(ctx, "the-member")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(names(m), ","); got != "p1,p2" {
		t.Fatalf("member projects %q, want p1,p2", got)
	}
	ma, err := b.ByUsername(ctx, "the-master")
	if err != nil {
		t.Fatal(err)
	}
	if len(ma.Input.Projects) != 6 {
		t.Fatalf("master projects %d, want 6", len(ma.Input.Projects))
	}

	before := db.n.Load()
	for i := 0; i < 5; i++ {
		if _, err := b.ByUsername(ctx, "the-master"); err != nil {
			t.Fatal(err)
		}
	}
	if per := (db.n.Load() - before) / 5; per > 3 {
		t.Fatalf("a cached build should take at most 3 statements (user, revision, ...), took %d", per)
	}

	// Revoke one of the master's grants: the very next build must drop that project.
	if _, err := q.RevokeProjectGrant(ctx, sqlc.RevokeProjectGrantParams{ID: f.grants[2], ProjectID: f.projects[2], RevokedBy: f.admin}); err != nil {
		t.Fatal(err)
	}
	ma, err = b.ByUsername(ctx, "the-master")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(names(ma), ","); got != "p1,p2,p4,p5,p6" {
		t.Fatalf("after revoke the cached view served %q", got)
	}
	// A user change (suspension) is picked up too.
	if _, err := q.SetUserStatus(ctx, sqlc.SetUserStatusParams{ID: f.master, Status: "suspended", SecurityStamp: ids.NewUUID()}); err != nil {
		t.Fatal(err)
	}
	ma, err = b.ByUsername(ctx, "the-master")
	if err != nil {
		t.Fatal(err)
	}
	if ma.Active() || len(ma.Input.Projects) != 0 {
		t.Fatalf("suspended user still active with %d projects", len(ma.Input.Projects))
	}
}

// Protocol-scope ip rules apply only while protocol_ip_allowlist_enabled is on,
// and a change of the switch or of the rules is seen by the very next build.
func TestProtocolIPAllowlistSwitch(t *testing.T) {
	pool := storetest.Pool(t)
	seed(t, store.Queries(pool))
	b := provision.NewBuilder(pool)
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	allowed := func(ip string) bool {
		t.Helper()
		a, err := b.ByUsername(ctx, "the-master")
		if err != nil {
			t.Fatal(err)
		}
		return a.IPAllowed(ip)
	}
	exec(`INSERT INTO app.ip_rules (id, cidr, action, scope) VALUES ($1, '10.0.0.0/8', 'allow', 'protocols')`, ids.NewUUID())
	exec(`INSERT INTO app.ip_rules (id, cidr, action, scope) VALUES ($1, '203.0.113.0/24', 'deny', 'all')`, ids.NewUUID())
	// Rules stored, switch never written: ignored.
	if !allowed("192.0.2.1") || !allowed("203.0.113.5") {
		t.Fatal("rules enforced with the switch off")
	}
	exec(`INSERT INTO app.settings (section, value, version, updated_at) VALUES ('security', '{"protocol_ip_allowlist_enabled": true}', 1, now())`)
	if allowed("192.0.2.1") || allowed("203.0.113.5") || !allowed("10.2.3.4") {
		t.Fatal("rules not enforced after the switch was turned on")
	}
	exec(`DELETE FROM app.ip_rules WHERE action='allow'`)
	if !allowed("192.0.2.1") || allowed("203.0.113.5") {
		t.Fatal("with no allow rules only the deny rules should apply")
	}
	exec(`UPDATE app.settings SET value='{"protocol_ip_allowlist_enabled": false}', version=2 WHERE section='security'`)
	if !allowed("203.0.113.5") {
		t.Fatal("rules enforced after the switch was turned off")
	}
}
