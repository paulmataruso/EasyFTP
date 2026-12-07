// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/paulmataruso/easyftp/internal/audit/killswitch"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	sftpgoclient "github.com/paulmataruso/easyftp/internal/sftpgo/client"
)

func grantsRandomID() string { return ids.String(ids.NewUUID()) }

func grantsSFTPGo(f *grantsFakeSFTPGo) grantsOpt { return func(d *Deps) { d.SFTPGo = f } }

func TestGrantsDashboard(t *testing.T) {
	fake := &grantsFakeSFTPGo{conns: []sftpgoclient.Connection{
		{Username: "alphamaster", ConnectionID: "SFTP_1", Protocol: "SFTP", RemoteAddress: "198.51.100.7:2222", ConnectionTime: time.Now().Add(-time.Minute).UnixMilli(), LastActivity: time.Now().UnixMilli(),
			ActiveTransfers: []sftpgoclient.ActiveTransfer{{OperationType: "upload", VirtualPath: "/p/a.pdf"}}},
		{Username: "ghost", ConnectionID: "SFTP_2", Protocol: "SFTP"},
	}}
	w := grantsNewWorld(t, grantsSFTPGo(fake), grantsKill(killswitch.Degraded, "lag"))
	if _, err := w.e.pool.Exec(context.Background(), `INSERT INTO app.project_usage (project_id, live_bytes, trash_bytes, versions_bytes, quarantine_bytes) VALUES ($1, 600, 100, 200, 100)`, ids.MustParse(w.projA)); err != nil {
		t.Fatal(err)
	}
	if _, err := w.e.pool.Exec(context.Background(), `INSERT INTO app.email_outbox (id, to_address, template, payload, status) VALUES ($1, 'a@example.com', 't', '{}', 'pending'), ($2, 'b@example.com', 't', '{}', 'failed')`, ids.NewUUID(), ids.NewUUID()); err != nil {
		t.Fatal(err)
	}
	c := w.login("admin", false)
	rec := c.do("GET", "/admin/dashboard", nil)
	expect(t, rec, 200, "")
	d := grantsJSON[gen.Dashboard](t, rec)
	states := map[string]gen.ServiceStateState{}
	for _, s := range d.Services {
		states[s.Name] = s.State
	}
	if states["database"] != gen.ServiceStateStateOk || states["sftpgo"] != gen.ServiceStateStateOk || states["smtp"] != gen.ServiceStateStateDegraded {
		t.Fatalf("services: %v", states)
	}
	if !d.InsecureTransport || d.Sessions.ByChannel["web"] != 1 || d.Sessions.ByChannel["sftp"] != 1 || d.Sessions.Total != 2 {
		t.Fatalf("sessions: %+v insecure=%v", d.Sessions, d.InsecureTransport)
	}
	if d.Audit.KillSwitch == nil || d.Audit.KillSwitch.Active {
		t.Fatalf("audit: %+v", d.Audit.KillSwitch)
	}
	kinds := map[gen.AttentionItemKind]bool{}
	for _, a := range d.Attention {
		kinds[a.Kind] = true
	}
	if !kinds[gen.KillSwitch] || !kinds[gen.InsecureTransport] {
		t.Fatalf("attention: %+v", d.Attention)
	}
	if len(d.StorageByProject) != 2 || d.StorageByProject[0].Bytes != 1000 || d.StorageByProject[0].Project.Name != "Alpha Tower" || d.StorageByProject[0].PercentOfTotal != 100 {
		t.Fatalf("storage by project: %+v", d.StorageByProject)
	}
	if d.TransfersToday.Files != 0 || d.Storage.TotalBytes <= 0 {
		t.Fatalf("transfers/storage: %+v %+v", d.TransfersToday, d.Storage)
	}
	if len(d.RecentActivity) == 0 {
		// the admin login above wrote events, but only failures and security events are listed.
		t.Log("no recent security events")
	}

	// SFTPGo down is reported, not fatal.
	fake.health = errors.New("down")
	d = grantsJSON[gen.Dashboard](t, c.do("GET", "/admin/dashboard", nil))
	for _, s := range d.Services {
		if s.Name == "sftpgo" && s.State != gen.ServiceStateStateDown {
			t.Fatalf("sftpgo state %s", s.State)
		}
	}

	// Sections are filtered by capability; no capability at all is a 404.
	w.setStaffCaps()
	expect(t, w.login("staffer", false).do("GET", "/admin/dashboard", nil), 404, "not_found")
	expect(t, w.login("alphamaster", false).do("GET", "/admin/dashboard", nil), 404, "not_found")
	w.setStaffCaps("clients.view")
	s := grantsJSON[gen.Dashboard](t, w.login("staffer", false).do("GET", "/admin/dashboard", nil))
	if s.Sessions.Total != 0 || len(s.StorageByProject) != 0 || len(s.RecentActivity) != 0 {
		t.Fatalf("clients.view sees: %+v", s)
	}
}

func TestGrantsDashboardWithoutServices(t *testing.T) {
	w := grantsNewWorld(t)
	c := w.login("admin", false)
	d := grantsJSON[gen.Dashboard](t, c.do("GET", "/admin/dashboard", nil))
	for _, s := range d.Services {
		if s.Name == "sftpgo" && s.State != gen.ServiceStateStateDisabled {
			t.Fatalf("sftpgo: %s", s.State)
		}
	}
	if d.Audit.KillSwitch != nil {
		t.Fatal("kill switch should be unknown")
	}
}

func TestGrantsLiveSessions(t *testing.T) {
	fake := &grantsFakeSFTPGo{conns: []sftpgoclient.Connection{
		{Username: "alphamaster", ConnectionID: "SFTP_1", Protocol: "SFTP", ConnectionTime: time.Now().Add(-time.Hour).UnixMilli(), LastActivity: time.Now().UnixMilli()},
		{Username: "betamaster", ConnectionID: "DAV_2", Protocol: "DAV", ConnectionTime: time.Now().Add(-2 * time.Hour).UnixMilli()},
		{Username: "alphamaster", ConnectionID: "FTP_3", Protocol: "FTP", ConnectionTime: time.Now().Add(-3 * time.Hour).UnixMilli()},
	}}
	w := grantsNewWorld(t, grantsSFTPGo(fake))
	c := w.login("admin", false)
	w.login("alphamaster", false) // a second web session
	expect(t, c.do("GET", "/admin/sessions?cursor=!!!", nil), 400, "")

	page := grantsJSON[gen.LiveSessionPage](t, c.do("GET", "/admin/sessions", nil))
	if page.Total != 5 || len(page.Items) != 5 || (*page.ByChannel)["web"] != 2 || (*page.ByChannel)["sftp"] != 1 || (*page.ByChannel)["webdav"] != 1 || (*page.ByChannel)["ftp"] != 1 {
		t.Fatalf("page: %+v %v", page.Total, page.ByChannel)
	}
	// Pagination by (started, id).
	p1 := grantsJSON[gen.LiveSessionPage](t, c.do("GET", "/admin/sessions?limit=2", nil))
	if len(p1.Items) != 2 || p1.NextCursor == nil || p1.Total != 5 {
		t.Fatalf("p1: %+v", p1)
	}
	p2 := grantsJSON[gen.LiveSessionPage](t, c.do("GET", "/admin/sessions?limit=2&cursor="+*p1.NextCursor, nil))
	p3 := grantsJSON[gen.LiveSessionPage](t, c.do("GET", "/admin/sessions?limit=2&cursor="+*p2.NextCursor, nil))
	if len(p2.Items) != 2 || len(p3.Items) != 1 || p3.NextCursor != nil || p2.Items[0].Id == p1.Items[0].Id {
		t.Fatalf("pages: %d %d %d", len(p1.Items), len(p2.Items), len(p3.Items))
	}
	// Channel and user filters.
	sf := grantsJSON[gen.LiveSessionPage](t, c.do("GET", "/admin/sessions?channel=sftp", nil))
	if len(sf.Items) != 1 || sf.Items[0].Id != "SFTP_1" || sf.Items[0].User.Organisation == nil || *sf.Items[0].User.Organisation != "Alpha Co" {
		t.Fatalf("sftp: %+v", sf)
	}
	uf := grantsJSON[gen.LiveSessionPage](t, c.do("GET", "/admin/sessions?user_id="+w.masterA, nil))
	if uf.Total != 3 {
		t.Fatalf("user filter: %d", uf.Total)
	}

	// Denied for everyone without security.manage (not delegable to staff).
	w.setStaffCaps("audit.view", "projects.view_all")
	expect(t, w.login("staffer", false).do("GET", "/admin/sessions", nil), 404, "not_found")
	expect(t, w.login("alphamaster", false).do("GET", "/admin/sessions", nil), 404, "not_found")

	// SFTPGo unavailable: 503 rather than a half list.
	fake.listEr = errors.New("boom")
	expect(t, c.do("GET", "/admin/sessions", nil), 503, "unavailable")
}

func TestGrantsEndLiveSession(t *testing.T) {
	fake := &grantsFakeSFTPGo{conns: []sftpgoclient.Connection{{Username: "betamaster", ConnectionID: "SFTP_9", Protocol: "SFTP", ConnectionTime: time.Now().UnixMilli()}}}
	w := grantsNewWorld(t, grantsSFTPGo(fake))
	admin := w.login("admin", false)
	victim := w.login("betamaster", false)
	expect(t, victim.do("GET", "/auth/session", nil), 200, "")
	var sid string
	if err := w.e.pool.QueryRow(context.Background(), `SELECT id::text FROM app.sessions WHERE user_id = $1`, ids.MustParse(w.masterB)).Scan(&sid); err != nil {
		t.Fatal(err)
	}

	// Rollback on an audit failure.
	w.e.writer.fail.Store(true)
	expect(t, admin.do("DELETE", "/admin/sessions/"+sid, nil), 503, "audit_unavailable")
	expect(t, admin.do("DELETE", "/admin/sessions/SFTP_9", nil), 503, "audit_unavailable")
	w.e.writer.fail.Store(false)
	expect(t, victim.do("GET", "/auth/session", nil), 200, "")
	if len(fake.closed) != 0 {
		t.Fatalf("closed despite audit failure: %v", fake.closed)
	}

	// Web session.
	expect(t, admin.do("DELETE", "/admin/sessions/"+sid, nil), 204, "")
	expect(t, victim.do("GET", "/auth/session", nil), 401, "")
	if n := w.e.count(`SELECT count(*) FROM audit.events WHERE event_type = 'auth.session.revoked' AND object_id = $1`, ids.MustParse(sid)); n != 1 {
		t.Fatalf("auth.session.revoked for the web session: %d", n)
	}
	expect(t, admin.do("DELETE", "/admin/sessions/"+sid, nil), 404, "not_found")

	// Protocol connection.
	expect(t, admin.do("DELETE", "/admin/sessions/SFTP_9", nil), 204, "")
	if len(fake.closed) != 1 || fake.closed[0] != "SFTP_9" {
		t.Fatalf("closed: %v", fake.closed)
	}
	if n := w.e.count(`SELECT count(*) FROM audit.events WHERE event_type = 'auth.session.revoked' AND object_name = 'betamaster' AND actor_user_id = $1`, ids.MustParse(w.adminID)); n != 2 {
		t.Fatalf("auth.session.revoked events: %d", n)
	}
	expect(t, admin.do("DELETE", "/admin/sessions/UNKNOWN_1", nil), 404, "not_found")

	// Denied callers cannot end anything.
	other := w.login("alphamaster", false)
	var asid string
	if err := w.e.pool.QueryRow(context.Background(), `SELECT id::text FROM app.sessions WHERE user_id = $1 AND revoked_at IS NULL`, ids.MustParse(w.masterA)).Scan(&asid); err != nil {
		t.Fatal(err)
	}
	expect(t, other.do("DELETE", "/admin/sessions/"+asid, nil), 404, "not_found")
	expect(t, other.do("GET", "/auth/session", nil), 200, "")
}

func TestGrantsStorageOverview(t *testing.T) {
	w := grantsNewWorld(t)
	if _, err := w.e.pool.Exec(context.Background(), `INSERT INTO app.project_usage (project_id, live_bytes, trash_bytes, versions_bytes, quarantine_bytes) VALUES ($1, 700, 10, 20, 30), ($2, 100, 0, 0, 0)`,
		ids.MustParse(w.projA), ids.MustParse(w.projB)); err != nil {
		t.Fatal(err)
	}
	if _, err := w.e.pool.Exec(context.Background(), `UPDATE app.projects SET quota_bytes = 1000 WHERE id = $1`, ids.MustParse(w.projA)); err != nil {
		t.Fatal(err)
	}
	c := w.login("admin", false)
	o := grantsJSON[gen.StorageOverview](t, c.do("GET", "/admin/storage", nil))
	if *o.Totals.LiveBytes != 800 || *o.Totals.TrashBytes != 10 || *o.Totals.VersionsBytes != 20 || *o.Totals.QuarantineBytes != 30 {
		t.Fatalf("totals: %+v", o.Totals)
	}
	if len(o.Projects) != 2 || o.Projects[0].Bytes != 760 || o.Projects[0].QuotaPercent == nil || *o.Projects[0].QuotaPercent != 76 || o.Projects[1].QuotaBytes != nil {
		t.Fatalf("projects: %+v", o.Projects)
	}
	if o.Filesystem.TotalBytes <= 0 {
		t.Fatalf("filesystem: %+v", o.Filesystem)
	}
	w.setStaffCaps("projects.view_all")
	expect(t, w.login("staffer", false).do("GET", "/admin/storage", nil), 404, "not_found")
	expect(t, w.login("alphamaster", false).do("GET", "/admin/storage", nil), 404, "not_found")
	w.setStaffCaps("settings.manage")
	expect(t, w.login("staffer", false).do("GET", "/admin/storage", nil), 200, "")
}
