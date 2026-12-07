// SPDX-License-Identifier: AGPL-3.0-only

package store_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
	"github.com/paulmataruso/easyftp/internal/store/storetest"
)

var ctx = context.Background()

func mustUser(t *testing.T, q *sqlc.Queries, p sqlc.CreateUserParams) sqlc.AppUser {
	t.Helper()
	u, err := q.CreateUser(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func newClient(t *testing.T, q *sqlc.Queries, code string) pgtype.UUID {
	t.Helper()
	id := ids.NewUUID()
	_, err := q.CreateClient(ctx, sqlc.CreateClientParams{ID: id, Name: "Client " + code, Code: code,
		AllowedProtocols: []string{}, SharingEnabled: true, UploadRequestsEnabled: true})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func userParams(kind, name string, client pgtype.UUID, role string) sqlc.CreateUserParams {
	p := sqlc.CreateUserParams{ID: ids.NewUUID(), Kind: kind, Username: name, DisplayName: name, Status: "active",
		AllowedProtocols: []string{}, SecurityStamp: ids.NewUUID(), ClientID: client}
	if role != "" {
		p.ClientRole = pgtype.Text{String: role, Valid: true}
	}
	return p
}

func TestPortalAdminAndMasterUniqueness(t *testing.T) {
	pool := storetest.Pool(t)
	q := store.Queries(pool)

	if _, err := q.CreateUser(ctx, userParams("admin", "admin-one", pgtype.UUID{}, "")); err != nil {
		t.Fatal(err)
	}
	_, err := q.CreateUser(ctx, userParams("admin", "admin-two", pgtype.UUID{}, ""))
	if !errors.Is(err, store.ErrPortalAdminTaken) || !errors.Is(err, store.ErrConflict) {
		t.Fatalf("second admin: want ErrPortalAdminTaken, got %v", err)
	}
	var pe *pgconn.PgError
	if !errors.As(err, &pe) || pe.ConstraintName != "one_portal_admin" {
		t.Fatalf("driver error not preserved: %v", err)
	}

	c1, c2 := newClient(t, q, "c1"), newClient(t, q, "c2")
	m1, err := q.CreateUser(ctx, userParams("client", "master-1", c1, "master"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateUser(ctx, userParams("client", "master-1b", c1, "master")); !errors.Is(err, store.ErrMasterExists) {
		t.Fatalf("second master: %v", err)
	}
	if _, err := q.CreateUser(ctx, userParams("client", "master-2", c2, "master")); err != nil {
		t.Fatalf("master in another client: %v", err)
	}
	// A deactivated master frees the slot.
	if _, err := q.SetUserStatus(ctx, sqlc.SetUserStatusParams{ID: m1.ID, Status: "deactivated", SecurityStamp: ids.NewUUID()}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateUser(ctx, userParams("client", "master-1c", c1, "master")); err != nil {
		t.Fatalf("replacement master: %v", err)
	}
	got, err := q.GetClientMaster(ctx, c1)
	if err != nil || got.Username != "master-1c" {
		t.Fatalf("GetClientMaster: %v %v", got.Username, err)
	}

	// Other uniqueness: username (citext), client code, not-found mapping, FK.
	if _, err := q.CreateUser(ctx, userParams("client", "MASTER-2", c2, "member")); !errors.Is(err, store.ErrUsernameTaken) {
		t.Fatalf("citext username: %v", err)
	}
	_, err = q.CreateClient(ctx, sqlc.CreateClientParams{ID: ids.NewUUID(), Name: "dup", Code: "C1", AllowedProtocols: []string{}})
	if !errors.Is(err, store.ErrCodeTaken) {
		t.Fatalf("client code: %v", err)
	}
	if _, err := q.GetUser(ctx, ids.NewUUID()); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("not found: %v", err)
	}
	if _, err := q.CreateUser(ctx, userParams("client", "orphan", ids.NewUUID(), "member")); !errors.Is(err, store.ErrReferenced) {
		t.Fatalf("fk: %v", err)
	}
	bad := userParams("client", "bad-role", c2, "member")
	bad.ClientRole = pgtype.Text{String: "boss", Valid: true}
	if _, err := q.CreateUser(ctx, bad); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("check: %v", err)
	}
}

func TestGrantUniquenessAndRevoke(t *testing.T) {
	pool := storetest.Pool(t)
	q := store.Queries(pool)
	c := newClient(t, q, "g")
	admin := mustUser(t, q, userParams("admin", "adm", pgtype.UUID{}, ""))
	p := ids.NewUUID()
	if _, err := q.CreateProject(ctx, sqlc.CreateProjectParams{ID: p, Code: "P1", Name: "P", PrimaryClientID: c, SharingEnabled: true, StorageKey: ids.NewUUID()}); err != nil {
		t.Fatal(err)
	}
	mk := func() (sqlc.AppProjectGrant, error) {
		return q.CreateProjectGrant(ctx, sqlc.CreateProjectGrantParams{ID: ids.NewUUID(), ProjectID: p, PrincipalType: "client",
			PrincipalID: c, Profile: "read_only", CanShare: true, CreatedBy: admin.ID})
	}
	g, err := mk()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mk(); !errors.Is(err, store.ErrGrantExists) {
		t.Fatalf("duplicate active grant: %v", err)
	}
	n, err := q.CountGrantAffectedUsers(ctx, g.ID)
	if err != nil || n != 0 {
		t.Fatalf("affected users: %d %v", n, err)
	}
	if _, err := q.RevokeProjectGrant(ctx, sqlc.RevokeProjectGrantParams{ID: g.ID, ProjectID: p, RevokedBy: admin.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.RevokeProjectGrant(ctx, sqlc.RevokeProjectGrantParams{ID: g.ID, ProjectID: p, RevokedBy: admin.ID}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("double revoke: %v", err)
	}
	if _, err := mk(); err != nil { // a revoked grant frees the slot
		t.Fatalf("re-grant after revoke: %v", err)
	}
	all, _ := q.ListProjectGrants(ctx, sqlc.ListProjectGrantsParams{ProjectID: p, IncludeRevoked: true})
	active, _ := q.ListProjectGrants(ctx, sqlc.ListProjectGrantsParams{ProjectID: p})
	if len(all) != 2 || len(active) != 1 || !active[0].IsActive {
		t.Fatalf("revoked/active listing: %d %d", len(all), len(active))
	}
}

func TestPagination(t *testing.T) {
	pool := storetest.Pool(t)
	s := store.New(pool)
	q := s.Q
	const total = 23
	var want []string
	for i := 0; i < total; i++ {
		id := newClient(t, q, fmt.Sprintf("pg-%02d", i))
		want = append(want, ids.String(id))
	}
	if _, err := q.CreateClient(ctx, sqlc.CreateClientParams{ID: ids.NewUUID(), Name: "Needle & 100%", Code: "needle", AllowedProtocols: []string{}}); err != nil {
		t.Fatal(err)
	}

	var got []string
	cursor, pages := "", 0
	for {
		pg, err := s.ListClients(ctx, q, store.ClientFilter{PageParams: store.PageParams{Cursor: cursor, Limit: 10}, Q: "pg-"})
		if err != nil {
			t.Fatal(err)
		}
		pages++
		for _, r := range pg.Items {
			got = append(got, ids.String(r.ID))
		}
		if pg.NextCursor == "" {
			break
		}
		cursor = pg.NextCursor
	}
	if pages != 3 || len(got) != total {
		t.Fatalf("pages=%d items=%d", pages, len(got))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order mismatch at %d (UUIDv7 creation order expected)", i)
		}
	}
	// Exactly one full page has no next cursor; limit clamps; bad cursors are rejected.
	pg, _ := s.ListClients(ctx, q, store.ClientFilter{PageParams: store.PageParams{Limit: total}, Q: "pg-"})
	if len(pg.Items) != total || pg.NextCursor != "" {
		t.Fatalf("exact page: %d %q", len(pg.Items), pg.NextCursor)
	}
	if _, err := s.ListClients(ctx, q, store.ClientFilter{PageParams: store.PageParams{Cursor: "!!"}}); !errors.Is(err, store.ErrBadCursor) {
		t.Fatalf("bad cursor: %v", err)
	}
	// LIKE metacharacters in q are literal.
	pg, _ = s.ListClients(ctx, q, store.ClientFilter{Q: "100%"})
	if len(pg.Items) != 1 {
		t.Fatalf("escaped search: %d", len(pg.Items))
	}
	pg, _ = s.ListClients(ctx, q, store.ClientFilter{Q: "%"})
	if len(pg.Items) != 1 {
		t.Fatalf("bare %% must match literally: %d", len(pg.Items))
	}
}

func TestClientListCounts(t *testing.T) {
	pool := storetest.Pool(t)
	s := store.New(pool)
	q := s.Q
	c := newClient(t, q, "counts")
	m, _ := q.CreateUser(ctx, func() sqlc.CreateUserParams {
		p := userParams("client", "cmaster", c, "master")
		p.Status = "invited"
		return p
	}())
	mem := userParams("client", "cmember", c, "member")
	mem.MemberAccessMode = pgtype.Text{String: "selected", Valid: true}
	if _, err := q.CreateUser(ctx, mem); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		p := ids.NewUUID()
		if _, err := q.CreateProject(ctx, sqlc.CreateProjectParams{ID: p, Code: fmt.Sprintf("CP%d", i), Name: "x", PrimaryClientID: c, SharingEnabled: true, StorageKey: ids.NewUUID()}); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, "INSERT INTO app.project_usage (project_id, live_bytes) VALUES ($1, 100)", p); err != nil {
			t.Fatal(err)
		}
	}
	pg, err := s.ListClients(ctx, q, store.ClientFilter{})
	if err != nil || len(pg.Items) != 1 {
		t.Fatal(err, len(pg.Items))
	}
	r := pg.Items[0]
	if r.PeopleCount != 2 || r.ProjectCount != 2 || r.StorageBytes != 200 || !r.InvitationPending || r.MasterID != m.ID {
		t.Fatalf("counts: %+v", r)
	}
}

func TestProjectsListAndMine(t *testing.T) {
	pool := storetest.Pool(t)
	s := store.New(pool)
	q := s.Q
	c := newClient(t, q, "mine")
	adm := mustUser(t, q, userParams("admin", "adm2", pgtype.UUID{}, ""))
	master := mustUser(t, q, userParams("client", "master2", c, "master"))
	var pids []pgtype.UUID
	for i := 0; i < 3; i++ {
		p := ids.NewUUID()
		pids = append(pids, p)
		if _, err := q.CreateProject(ctx, sqlc.CreateProjectParams{ID: p, Code: fmt.Sprintf("M%d", i), Name: fmt.Sprintf("Mine %d", i), PrimaryClientID: c, SharingEnabled: true, StorageKey: ids.NewUUID()}); err != nil {
			t.Fatal(err)
		}
	}
	// Grant the client access to two of the three.
	for _, p := range pids[:2] {
		if _, err := q.CreateProjectGrant(ctx, sqlc.CreateProjectGrantParams{ID: ids.NewUUID(), ProjectID: p, PrincipalType: "client", PrincipalID: c, Profile: "full", CanShare: true, CreatedBy: adm.ID}); err != nil {
			t.Fatal(err)
		}
	}
	mine, err := s.ListMyProjects(ctx, q, master.ID, "", store.PageParams{})
	if err != nil || len(mine.Items) != 2 {
		t.Fatalf("mine: %v %d", err, len(mine.Items))
	}
	all, _ := s.ListProjects(ctx, q, store.ProjectFilter{})
	if len(all.Items) != 3 {
		t.Fatalf("all: %d", len(all.Items))
	}
	// Soft delete hides from the default list; archive/unarchive transitions.
	if _, err := q.ArchiveProject(ctx, sqlc.ArchiveProjectParams{ID: pids[0]}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.ArchiveProject(ctx, sqlc.ArchiveProjectParams{ID: pids[0]}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("archive twice: %v", err)
	}
	if _, err := q.UnarchiveProject(ctx, pids[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := q.MarkProjectDeleted(ctx, pids[2]); err != nil {
		t.Fatal(err)
	}
	all, _ = s.ListProjects(ctx, q, store.ProjectFilter{})
	del, _ := s.ListProjects(ctx, q, store.ProjectFilter{Status: "deleted"})
	if len(all.Items) != 2 || len(del.Items) != 1 {
		t.Fatalf("after delete: %d %d", len(all.Items), len(del.Items))
	}
}

func TestPinsAndPrefs(t *testing.T) {
	pool := storetest.Pool(t)
	s := store.New(pool)
	q := s.Q
	u := mustUser(t, q, userParams("admin", "pinner", pgtype.UUID{}, ""))
	var ps []pgtype.UUID
	for i := 0; i < 9; i++ {
		p := ids.NewUUID()
		ps = append(ps, p)
		if _, err := q.CreateProject(ctx, sqlc.CreateProjectParams{ID: p, Code: fmt.Sprintf("PIN%d", i), Name: "p", SharingEnabled: true, StorageKey: ids.NewUUID()}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 8; i++ {
		pin, err := s.PinProject(ctx, q, u.ID, ps[i])
		if err != nil || int(pin.Position) != i {
			t.Fatalf("pin %d: %v %d", i, err, pin.Position)
		}
	}
	if _, err := s.PinProject(ctx, q, u.ID, ps[8]); !errors.Is(err, store.ErrPinLimit) {
		t.Fatalf("9th pin: %v", err)
	}
	if pin, err := s.PinProject(ctx, q, u.ID, ps[3]); err != nil || pin.Position != 3 {
		t.Fatalf("idempotent pin: %v", err)
	}
	if n, _ := q.UnpinProject(ctx, sqlc.UnpinProjectParams{UserID: u.ID, ProjectID: ps[2]}); n != 1 {
		t.Fatal("unpin")
	}
	if pin, err := s.PinProject(ctx, q, u.ID, ps[8]); err != nil || pin.Position != 2 {
		t.Fatalf("reuses freed slot: %v %d", err, pin.Position)
	}
	np, err := q.UpsertNotificationPreferences(ctx, sqlc.UpsertNotificationPreferencesParams{UserID: u.ID, EmailOnShareDownload: false,
		EmailOnUploadRequestReceived: true, EmailOnQuotaWarning: true, EmailOnMalwareDetected: false})
	if err != nil || np.EmailOnShareDownload || !np.EmailOnNewIpLogin {
		t.Fatalf("prefs: %+v %v", np, err)
	}
}

func TestAuthAndSettings(t *testing.T) {
	pool := storetest.Pool(t)
	q := store.Queries(pool)
	u := mustUser(t, q, userParams("admin", "authy", pgtype.UUID{}, ""))
	now := time.Now()
	ts := func(d time.Duration) pgtype.Timestamptz { return pgtype.Timestamptz{Time: now.Add(d), Valid: true} }

	hash := []byte("hash-of-cookie-0123456789abcdef")
	sess, err := q.CreateSession(ctx, sqlc.CreateSessionParams{ID: ids.NewUUID(), UserID: u.ID, TokenHash: hash,
		CsrfSecret: []byte("csrf"), SecurityStamp: u.SecurityStamp, IdleExpiresAt: ts(time.Hour), AbsoluteExpiresAt: ts(12 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.GetSessionByTokenHash(ctx, hash); err != nil {
		t.Fatalf("valid session: %v", err)
	}
	// Rotating the security stamp invalidates the session.
	if _, err := q.SetUserStatus(ctx, sqlc.SetUserStatusParams{ID: u.ID, Status: "active", SecurityStamp: ids.NewUUID()}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.GetSessionByTokenHash(ctx, hash); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("stale stamp: %v", err)
	}
	if n, err := q.RevokeSession(ctx, sqlc.RevokeSessionParams{ID: sess.ID, UserID: u.ID, Reason: pgtype.Text{String: "test", Valid: true}}); err != nil || n != 1 {
		t.Fatalf("revoke: %d %v", n, err)
	}

	// One-time tokens are single use.
	th := []byte("token-hash")
	if _, err := q.CreateOneTimeToken(ctx, sqlc.CreateOneTimeTokenParams{ID: ids.NewUUID(), UserID: u.ID, Purpose: "invite", TokenHash: th, ExpiresAt: ts(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.ConsumeOneTimeToken(ctx, sqlc.ConsumeOneTimeTokenParams{TokenHash: th, Purpose: "invite"}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.ConsumeOneTimeToken(ctx, sqlc.ConsumeOneTimeTokenParams{TokenHash: th, Purpose: "invite"}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("token reuse: %v", err)
	}

	// Throttle counters and lockout.
	w := ts(-time.Minute)
	for i := 1; i <= 3; i++ {
		n, err := q.RecordThrottleFailure(ctx, sqlc.RecordThrottleFailureParams{Scope: "ip", Key: "1.2.3.4", WindowStart: w})
		if err != nil || int(n) != i {
			t.Fatalf("throttle %d: %d %v", i, n, err)
		}
	}
	if sum, _ := q.SumThrottleFailures(ctx, sqlc.SumThrottleFailuresParams{Scope: "ip", Key: "1.2.3.4", Since: ts(-time.Hour)}); sum != 3 {
		t.Fatalf("sum %d", sum)
	}
	var row sqlc.RecordLoginFailureRow
	for i := 0; i < 3; i++ {
		row, err = q.RecordLoginFailure(ctx, sqlc.RecordLoginFailureParams{ID: u.ID, Threshold: 3, LockFor: pgtype.Interval{Microseconds: int64(15 * time.Minute / time.Microsecond), Valid: true}})
		if err != nil {
			t.Fatal(err)
		}
	}
	if row.FailedLoginCount != 3 || !row.LockedUntil.Valid {
		t.Fatalf("lockout: %+v", row)
	}

	// Settings: optimistic concurrency.
	set, err := q.InsertSettingsSection(ctx, sqlc.InsertSettingsSectionParams{Section: "upload", Value: []byte(`{"a":1}`)})
	if err != nil || set.Version != 1 {
		t.Fatal(err)
	}
	if _, err := q.InsertSettingsSection(ctx, sqlc.InsertSettingsSectionParams{Section: "upload", Value: []byte(`{}`)}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("dup section: %v", err)
	}
	if s2, err := q.UpdateSettingsSection(ctx, sqlc.UpdateSettingsSectionParams{Section: "upload", Value: []byte(`{"a":2}`), ExpectedVersion: 1}); err != nil || s2.Version != 2 {
		t.Fatal(err)
	}
	if _, err := q.UpdateSettingsSection(ctx, sqlc.UpdateSettingsSectionParams{Section: "upload", Value: []byte(`{}`), ExpectedVersion: 1}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("stale version should match no row: %v", err)
	}
	if on, _ := q.GlobalSharingEnabled(ctx); !on {
		t.Fatal("sharing defaults on")
	}

	// Branding draft -> publish bumps the published version.
	if _, err := q.UpsertBrandingState(ctx, sqlc.UpsertBrandingStateParams{State: "draft", CompanyName: "Acme", BrandColor: "#112233"}); err != nil {
		t.Fatal(err)
	}
	for want := int32(1); want <= 2; want++ {
		b, err := q.PublishBranding(ctx, pgtype.UUID{})
		if err != nil || b.Version != want || b.CompanyName != "Acme" {
			t.Fatalf("publish %d: %+v %v", want, b, err)
		}
	}
}

func TestWithTx(t *testing.T) {
	pool := storetest.Pool(t)
	s := store.New(pool)
	boom := errors.New("boom")

	// Rollback: the mutation vanishes when the "audit" half fails.
	id := ids.NewUUID()
	err := s.WithTx(ctx, func(q *sqlc.Queries) error {
		if _, err := q.CreateClient(ctx, sqlc.CreateClientParams{ID: id, Name: "tx", Code: "tx", AllowedProtocols: []string{}}); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err: %v", err)
	}
	if _, err := s.Q.GetClient(ctx, id); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("not rolled back: %v", err)
	}
	// Commit.
	if err := s.WithTx(ctx, func(q *sqlc.Queries) error {
		_, err := q.CreateClient(ctx, sqlc.CreateClientParams{ID: id, Name: "tx", Code: "tx", AllowedProtocols: []string{}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Q.GetClient(ctx, id); err != nil {
		t.Fatal(err)
	}
	// Constraint violations inside a tx are classified.
	err = s.WithTx(ctx, func(q *sqlc.Queries) error {
		_, err := q.CreateClient(ctx, sqlc.CreateClientParams{ID: ids.NewUUID(), Name: "x", Code: "tx", AllowedProtocols: []string{}})
		return err
	})
	if !errors.Is(err, store.ErrCodeTaken) {
		t.Fatalf("in-tx violation: %v", err)
	}

	// Serialization retry: two serializable transactions with a write skew; one is retried and both finish.
	if _, err := pool.Exec(ctx, "INSERT INTO app.settings (section, value, version, updated_at) VALUES ('skew_a','{}',1,now()),('skew_b','{}',1,now())"); err != nil {
		t.Fatal(err)
	}
	attempts := make(chan int, 16)
	ready := make(chan struct{}, 2)
	proceed := make(chan struct{})
	run := func(read, write string) error {
		first := true
		return store.WithTxOptions(ctx, pool, pgx.TxOptions{IsoLevel: pgx.Serializable}, func(tx pgx.Tx) error {
			attempts <- 1
			var n int
			if err := tx.QueryRow(ctx, "SELECT count(*) FROM app.settings WHERE section = $1", read).Scan(&n); err != nil {
				return err
			}
			if first {
				first = false
				ready <- struct{}{}
				<-proceed
			}
			_, err := tx.Exec(ctx, "UPDATE app.settings SET version = version + 1 WHERE section = $1", write)
			return err
		})
	}
	errc := make(chan error, 2)
	go func() { errc <- run("skew_a", "skew_b") }()
	go func() { errc <- run("skew_b", "skew_a") }()
	<-ready
	<-ready
	close(proceed)
	for i := 0; i < 2; i++ {
		if err := <-errc; err != nil {
			t.Fatalf("tx %d: %v", i, err)
		}
	}
	if len(attempts) < 3 {
		t.Fatalf("expected a retry (>=3 attempts), got %d", len(attempts))
	}
}
