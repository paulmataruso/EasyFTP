// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
)

// The admin Projects and Clients lists show when each was last active: the
// newest audit event about it, or nothing when there is none. Setup itself
// records client events (master invitations), so clients are compared by time.
func TestAdminListsLastActivity(t *testing.T) {
	u := uploadsSetup(t)
	before := time.Now().Add(-time.Second) // the database clock may trail ours slightly
	time.Sleep(1100 * time.Millisecond)
	if _, err := u.svc.CreateFolder(context.Background(), u.adminActor(), u.pFull.ID, pgtype.UUID{}, "Drawings"); err != nil {
		t.Fatal(err)
	}

	projects := usersDecode[gen.ProjectSummaryPage](t, mustOK(t, u.admin.do("GET", "/admin/projects?limit=100", nil), 200))
	got := map[string]*gen.DateTimeOrNull{}
	for _, p := range projects.Items {
		got[p.Name] = p.LastActivityAt
	}
	if got["Project full"] == nil {
		t.Fatal("Project full: no last activity after a folder was created")
	}
	if got["Project ro"] != nil {
		t.Fatalf("Project ro: last activity %v without any event", got["Project ro"])
	}

	clients := usersDecode[gen.ClientSummaryPage](t, mustOK(t, u.admin.do("GET", "/admin/clients?limit=100", nil), 200))
	byName := map[string]*gen.DateTimeOrNull{}
	for _, c := range clients.Items {
		byName[c.Name] = c.LastActivityAt
	}
	if a := byName["Acme"]; a == nil || a.Before(before.Add(time.Second)) {
		t.Fatalf("Acme: last activity %v, want the folder creation in its project", a)
	}
	if b := byName["Birch"]; b != nil && !b.Before(before.Add(time.Second)) {
		t.Fatalf("Birch: last activity %v moved without activity of its own", b)
	}
}

func TestInvitationsWaitingWording(t *testing.T) {
	for n, want := range map[int64]string{1: "1 invitation is waiting to be accepted", 3: "3 invitations are waiting to be accepted"} {
		if got := invitationsWaiting(n); got != want {
			t.Fatalf("%d: %q", n, got)
		}
	}
}
