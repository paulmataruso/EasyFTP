// SPDX-License-Identifier: AGPL-3.0-only

package authzstore_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/authzstore"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
	"github.com/paulmataruso/easyftp/internal/store/storetest"
)

type world struct {
	admin, staffDirect, staffExpired, staffNone, master, memberSel, memberAll, memberNone, other pgtype.UUID
	client, project                                                                              pgtype.UUID
}

func seed(t *testing.T, q *sqlc.Queries) world {
	t.Helper()
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var w world
	user := func(kind, name string, client pgtype.UUID, role, mode string, staffRole pgtype.UUID) pgtype.UUID {
		id := ids.NewUUID()
		p := sqlc.CreateUserParams{ID: id, Kind: kind, Username: name, DisplayName: name, Status: "active",
			AllowedProtocols: []string{}, SecurityStamp: ids.NewUUID(), ClientID: client, StaffRoleID: staffRole}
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
	roleID := ids.NewUUID()
	_, err := q.CreateStaffRole(ctx, sqlc.CreateStaffRoleParams{ID: roleID, Name: "Project lead",
		Capabilities: []string{"projects.view_all", "projects.manage"}})
	must(err)

	w.client = ids.NewUUID()
	_, err = q.CreateClient(ctx, sqlc.CreateClientParams{ID: w.client, Name: "Harbor Health", Code: "harbor",
		AllowedProtocols: []string{}, SharingEnabled: true, UploadRequestsEnabled: true})
	must(err)

	w.admin = user("admin", "owner-admin", pgtype.UUID{}, "", "", pgtype.UUID{})
	w.staffDirect = user("staff", "staff-direct", pgtype.UUID{}, "", "", roleID)
	w.staffExpired = user("staff", "staff-expired", pgtype.UUID{}, "", "", roleID)
	w.staffNone = user("staff", "staff-none", pgtype.UUID{}, "", "", roleID)
	w.master = user("client", "the-master", w.client, "master", "", pgtype.UUID{})
	w.memberSel = user("client", "member-sel", w.client, "member", "selected", pgtype.UUID{})
	w.memberAll = user("client", "member-all", w.client, "member", "all_client_projects", pgtype.UUID{})
	w.memberNone = user("client", "member-none", w.client, "member", "selected", pgtype.UUID{})

	w.project = ids.NewUUID()
	_, err = q.CreateProject(ctx, sqlc.CreateProjectParams{ID: w.project, Code: "2026-001", Name: "Clinic Fit-out",
		PrimaryClientID: w.client, SharingEnabled: true, StorageKey: ids.NewUUID()})
	must(err)

	grant := func(ptype string, principal pgtype.UUID, profile string, exp pgtype.Timestamptz) {
		_, err := q.CreateProjectGrant(ctx, sqlc.CreateProjectGrantParams{ID: ids.NewUUID(), ProjectID: w.project,
			PrincipalType: ptype, PrincipalID: principal, Profile: profile, CanShare: true, ExpiresAt: exp, CreatedBy: w.admin})
		must(err)
	}
	grant("client", w.client, "contributor", pgtype.Timestamptz{})
	grant("user", w.staffDirect, "full", pgtype.Timestamptz{})
	grant("user", w.staffExpired, "full", pgtype.Timestamptz{Time: time.Now().Add(-time.Hour), Valid: true})

	_, err = q.UpsertMemberAccess(ctx, sqlc.UpsertMemberAccessParams{UserID: w.memberSel, ProjectID: w.project,
		Profile: "read_only", CreatedBy: w.master})
	must(err)

	_, err = q.CreateFolderRule(ctx, sqlc.CreateFolderRuleParams{ID: ids.NewUUID(), ProjectID: w.project,
		Path: "/Contract Documents", Audience: "clients", Allowed: []string{"list", "download"}, CreatedBy: w.admin})
	must(err)
	return w
}

func TestLoadSnapshotAndEvaluate(t *testing.T) {
	pool := storetest.Pool(t)
	q := store.Queries(pool)
	w := seed(t, q)
	s := authzstore.New(pool)
	ctx := context.Background()
	now := time.Now()

	const R = authz.PermList | authz.PermDownload
	contributor := authz.PermAllFiles &^ authz.PermDelete
	cases := []struct {
		name string
		user pgtype.UUID
		path string
		want authz.PermSet
	}{
		{"admin", w.admin, "/", authz.PermAllFiles | authz.PermShare},
		{"staff with direct full grant", w.staffDirect, "/", authz.PermAllFiles | authz.PermShare},
		{"staff with expired grant", w.staffExpired, "/", 0},
		{"staff without grant", w.staffNone, "/", 0},
		{"master gets the client ceiling", w.master, "/", contributor | authz.PermShare},
		{"member selected gets member profile", w.memberSel, "/", R | authz.PermShare},
		{"member not selected", w.memberNone, "/", 0},
		{"member all projects gets ceiling", w.memberAll, "/", contributor | authz.PermShare},
		{"folder rule narrows clients (master)", w.master, "/Contract Documents/a.pdf", R},
		{"folder rule does not apply to staff", w.staffDirect, "/Contract Documents/a.pdf", authz.PermAllFiles | authz.PermShare},
		{"rule is segment-wise", w.master, "/Contract Documents 2", contributor | authz.PermShare},
	}
	for _, c := range cases {
		snap, err := s.LoadSnapshot(ctx, ids.String(c.user), ids.String(w.project))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := authz.Evaluate(snap, c.path, now).Permissions; got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}

	// Authorizer end to end, including 404-style denial for unknown ids.
	a := authz.Authorizer{Store: s}
	if err := a.Require(ctx, ids.String(w.master), ids.String(w.project), "/x", authz.PermUpload, now); err != nil {
		t.Errorf("master upload: %v", err)
	}
	if err := a.Require(ctx, ids.String(w.memberSel), ids.String(w.project), "/x", authz.PermUpload, now); !errors.Is(err, authz.ErrForbidden) {
		t.Errorf("member upload want ErrForbidden, got %v", err)
	}
	if err := a.Require(ctx, ids.String(w.memberNone), ids.String(w.project), "/x", authz.PermList, now); !errors.Is(err, authz.ErrNotFound) {
		t.Errorf("hidden project want ErrNotFound, got %v", err)
	}
	if _, err := s.LoadSnapshot(ctx, ids.New(), ids.String(w.project)); !errors.Is(err, authz.ErrNotFound) {
		t.Errorf("unknown user: %v", err)
	}
	if _, err := s.LoadSnapshot(ctx, ids.String(w.admin), ids.New()); !errors.Is(err, authz.ErrNotFound) {
		t.Errorf("unknown project: %v", err)
	}
	if _, err := s.LoadSnapshot(ctx, "not-a-uuid", ids.String(w.project)); !errors.Is(err, authz.ErrNotFound) {
		t.Errorf("malformed id: %v", err)
	}

	// Revoking the client grant and the global sharing switch take effect on the next load.
	if _, err := q.InsertSettingsSection(ctx, sqlc.InsertSettingsSectionParams{Section: "sharing", Value: []byte(`{"enabled":false}`)}); err != nil {
		t.Fatal(err)
	}
	snap, err := s.LoadSnapshot(ctx, ids.String(w.master), ids.String(w.project))
	if err != nil {
		t.Fatal(err)
	}
	if snap.SharingEnabled || authz.Evaluate(snap, "/", now).Permissions != contributor {
		t.Errorf("global sharing off: %v", authz.Evaluate(snap, "/", now).Permissions)
	}
	grants, err := q.ListProjectGrants(ctx, sqlc.ListProjectGrantsParams{ProjectID: w.project})
	if err != nil || len(grants) != 3 {
		t.Fatalf("grants: %v %d", err, len(grants))
	}
	for _, g := range grants {
		if g.PrincipalType == "client" {
			if _, err := q.RevokeProjectGrant(ctx, sqlc.RevokeProjectGrantParams{ID: g.ID, ProjectID: w.project, RevokedBy: w.admin}); err != nil {
				t.Fatal(err)
			}
		}
	}
	snap, _ = s.LoadSnapshot(ctx, ids.String(w.master), ids.String(w.project))
	if d := authz.Evaluate(snap, "/", now); d.Visible() {
		t.Errorf("revoked client grant still visible: %v", d.Permissions)
	}
}
