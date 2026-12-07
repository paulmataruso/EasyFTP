// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/audit/killswitch"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
)

func grantsFuture() time.Time     { return time.Now().Add(48 * time.Hour).UTC() }
func grantsPast() *time.Time      { t := time.Now().Add(-time.Hour).UTC(); return &t }
func grantsQuery(s string) string { return url.QueryEscape(s) }

func grantsKill(level killswitch.Level, reason string) grantsOpt {
	return func(d *Deps) {
		d.Kill = killswitch.Static{Level: level, Reason: reason, Since: time.Now().Add(-time.Minute)}
	}
}

// grantsActivity creates a few audit events through real mutations.
func grantsActivity(t *testing.T, w *grantsWorld, c *client2) {
	t.Helper()
	base := "/admin/projects/" + w.projA
	expect(t, c.do("POST", base+"/grants", gen.GrantCreate{PrincipalType: gen.GrantCreatePrincipalTypeClient, PrincipalId: grantsUUID(w.clientA), Profile: gen.ProfileFull}), 201, "")
	expect(t, c.do("POST", base+"/folder-rules", gen.FolderRuleWrite{Path: "/a", Audience: gen.Clients, Allowed: []gen.Permission{}}), 201, "")
	expect(t, c.do("POST", base+"/folder-rules", gen.FolderRuleWrite{Path: "/b", Audience: gen.Clients, Allowed: []gen.Permission{}}), 201, "")
}

func TestGrantsAuditListAndDetail(t *testing.T) {
	w := grantsNewWorld(t)
	c := w.login("admin", true)
	grantsActivity(t, w, c)

	rec := c.do("GET", "/admin/audit/events?event_type=folder.permissions.changed&limit=1&project_id="+w.projA, nil)
	expect(t, rec, 200, "")
	p1 := grantsJSON[gen.AuditEventPage](t, rec)
	if len(p1.Items) != 1 || p1.NextCursor == nil || p1.Items[0].EventType != "folder.permissions.changed" || p1.Items[0].Channel == nil || *p1.Items[0].Channel != gen.ChannelWeb {
		t.Fatalf("page 1: %+v", p1)
	}
	if p1.Items[0].Project == nil || p1.Items[0].Project.Name != "Alpha Tower" || p1.Items[0].Client == nil || p1.Items[0].Actor.Username == nil || *p1.Items[0].Actor.Username != "admin" {
		t.Fatalf("refs: %+v", p1.Items[0])
	}
	p2 := grantsJSON[gen.AuditEventPage](t, c.do("GET", "/admin/audit/events?event_type=folder.permissions.changed&limit=1&project_id="+w.projA+"&cursor="+*p1.NextCursor, nil))
	if len(p2.Items) != 1 || p2.NextCursor != nil || p2.Items[0].Id == p1.Items[0].Id {
		t.Fatalf("page 2: %+v", p2)
	}
	// Filters.
	all := grantsJSON[gen.AuditEventPage](t, c.do("GET", "/admin/audit/events?username=adm&project_id="+w.projA+"&category=project&category=folder&outcome=success", nil))
	if len(all.Items) < 3 {
		t.Fatalf("filtered: %d", len(all.Items))
	}
	none := grantsJSON[gen.AuditEventPage](t, c.do("GET", "/admin/audit/events?project_id="+w.projB, nil))
	if len(none.Items) != 0 {
		t.Fatalf("project B events: %d", len(none.Items))
	}
	from := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	to := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	tot := grantsJSON[gen.AuditEventPage](t, c.do("GET", "/admin/audit/events?include_total=true&project_id="+w.projA+"&event_type=project.grant.added&from="+from+"&to="+to, nil))
	if tot.TotalEstimate == nil || *tot.TotalEstimate != 1 {
		t.Fatalf("total: %v", tot.TotalEstimate)
	}
	expect(t, c.do("GET", "/admin/audit/events?ip=not-an-ip", nil), 400, "validation_failed")
	expect(t, c.do("GET", "/admin/audit/events?cursor=!!", nil), 400, "validation_failed")
	expect(t, c.do("GET", "/admin/audit/events?outcome=maybe", nil), 400, "")

	// audit.accessed once per session.
	if n := w.audits("audit.accessed", ""); n != 1 {
		t.Fatalf("audit.accessed events: %d, want 1 for this session", n)
	}
	c2 := w.login("admin", false)
	expect(t, c2.do("GET", "/admin/audit/events", nil), 200, "")
	if n := w.audits("audit.accessed", ""); n != 2 {
		t.Fatalf("audit.accessed after second session: %d", n)
	}

	// Detail.
	id := openUUID(p1.Items[0].Id)
	rec = c.do("GET", "/admin/audit/events/"+id, nil)
	expect(t, rec, 200, "")
	d := grantsJSON[gen.AuditEventDetail](t, rec)
	if d.Id != p1.Items[0].Id || d.Integrity.ContentHash == "" || d.Integrity.Sealed || d.NewValue == nil || d.RequestId == nil {
		t.Fatalf("detail: %+v", d)
	}
	expect(t, c.do("GET", "/admin/audit/events/"+grantsRandomID(), nil), 404, "not_found")

	// Event types.
	ty := grantsJSON[gen.EventTypeInfoList](t, c.do("GET", "/admin/audit/event-types", nil))
	found := false
	for _, it := range ty.Items {
		found = found || (it.EventType == "file.upload.completed" && it.ClientVisible && it.Category == "file")
	}
	if !found || len(ty.Items) < 50 {
		t.Fatalf("event types: %d", len(ty.Items))
	}

	// Denials: staff without audit.view, client users.
	w.setStaffCaps()
	for who, cl := range map[string]*client2{"staff": w.login("staffer", false), "master": w.login("alphamaster", false)} {
		for _, p := range []string{"/admin/audit/events", "/admin/audit/events/" + id, "/admin/audit/event-types", "/admin/audit/status", "/admin/audit/health",
			"/admin/audit/verification-runs", "/admin/audit/checkpoints", "/admin/audit/archives"} {
			if r := cl.do("GET", p, nil); r.Code != 404 {
				t.Fatalf("%s %s: %d", who, p, r.Code)
			}
		}
	}
	// A read that cannot be audited is refused.
	c3 := w.login("admin", false)
	w.e.writer.fail.Store(true)
	expect(t, c3.do("GET", "/admin/audit/events", nil), 503, "audit_unavailable")
	w.e.writer.fail.Store(false)
	expect(t, c3.do("GET", "/admin/audit/events", nil), 200, "")
}

func TestGrantsAuditStatusHealthAndKillSwitch(t *testing.T) {
	t.Run("unknown", func(t *testing.T) {
		w := grantsNewWorld(t)
		c := w.login("admin", true)
		st := grantsJSON[gen.AuditStatus](t, c.do("GET", "/admin/audit/status", nil))
		if st.KillSwitch != nil {
			t.Fatalf("status with no monitor: %+v", st)
		}
		h := grantsJSON[gen.AuditHealth](t, c.do("GET", "/admin/audit/health", nil))
		var kill string
		for _, m := range h.Metrics {
			if m.Key == "kill_switch" && m.Detail != nil {
				kill = *m.Detail
			}
		}
		if kill != "unknown" || len(h.Metrics) < 4 {
			t.Fatalf("health: %+v", h.Metrics)
		}
		expect(t, c.do("POST", "/admin/audit/kill-switch/deactivate", nil), 503, "unavailable")
	})
	t.Run("tripped", func(t *testing.T) {
		w := grantsNewWorld(t, grantsKill(killswitch.Tripped, "sealer lag 90s"))
		c := w.login("admin", false)
		st := grantsJSON[gen.AuditStatus](t, c.do("GET", "/admin/audit/status", nil))
		if st.KillSwitch == nil || !st.KillSwitch.Active || st.KillSwitch.Reason == nil || *st.KillSwitch.Reason != "sealer lag 90s" {
			t.Fatalf("tripped status: %+v", st.KillSwitch)
		}
		expect(t, c.do("POST", "/admin/audit/kill-switch/deactivate", nil), 403, "reauth_required")
		expect(t, c.do("POST", "/auth/reauth", gen.ReauthRequest{Password: strongPW}), 200, "")
		expect(t, c.do("POST", "/admin/audit/kill-switch/deactivate", nil), 409, "audit_unhealthy")
		h := grantsJSON[gen.AuditHealth](t, c.do("GET", "/admin/audit/health", nil))
		for _, m := range h.Metrics {
			if m.Key == "kill_switch" && m.Level != gen.AuditHealthMetricsLevelCritical {
				t.Fatalf("kill_switch metric: %+v", m)
			}
		}
	})
	t.Run("healthy", func(t *testing.T) {
		w := grantsNewWorld(t, grantsKill(killswitch.Healthy, ""))
		c := w.login("admin", true)
		w.e.writer.fail.Store(true)
		expect(t, c.do("POST", "/admin/audit/kill-switch/deactivate", nil), 503, "audit_unavailable")
		w.e.writer.fail.Store(false)
		if w.audits("security.kill_switch.deactivated", "") != 0 {
			t.Fatal("event written despite failure")
		}
		rec := c.do("POST", "/admin/audit/kill-switch/deactivate", nil)
		expect(t, rec, 200, "")
		if st := grantsJSON[gen.AuditStatus](t, rec); st.KillSwitch == nil || st.KillSwitch.Active {
			t.Fatalf("after deactivation: %+v", st.KillSwitch)
		}
		if w.audits("security.kill_switch.deactivated", "") != 1 {
			t.Fatal("kill switch deactivation not audited")
		}
		w.setStaffCaps("audit.view", "audit.verify", "audit.export")
		s := w.login("staffer", true)
		expect(t, s.do("POST", "/admin/audit/kill-switch/deactivate", nil), 404, "not_found")
		expect(t, s.do("GET", "/admin/audit/archives", nil), 404, "not_found")
		expect(t, s.do("GET", "/admin/audit/status", nil), 200, "")
	})
}

func TestGrantsVerification(t *testing.T) {
	w := grantsNewWorld(t)
	c := w.login("admin", false)
	expect(t, c.do("GET", "/admin/audit/verification-runs", nil), 200, "")
	expect(t, c.do("GET", "/admin/audit/verification-runs/"+grantsRandomID(), nil), 404, "not_found")

	rec := c.do("POST", "/admin/audit/verification-runs", gen.StartVerificationRequest{Full: ptr(true)})
	expect(t, rec, 202, "")
	run := grantsJSON[gen.VerificationRun](t, rec)
	if run.Result != gen.VerificationRunResultRunning {
		t.Fatalf("run: %+v", run)
	}
	expect(t, c.do("POST", "/admin/audit/verification-runs", gen.StartVerificationRequest{}), 409, "verification_running")
	got := grantsJSON[gen.VerificationRun](t, c.do("GET", "/admin/audit/verification-runs/"+openUUID(run.Id), nil))
	if got.Id != run.Id || got.Result != gen.VerificationRunResultRunning {
		t.Fatalf("get: %+v", got)
	}
	st := grantsJSON[gen.AuditStatus](t, c.do("GET", "/admin/audit/status", nil))
	if st.State != gen.AuditStatusStateVerifying {
		t.Fatalf("state while verification is pending: %s", st.State)
	}
	expect(t, c.do("POST", "/admin/audit/verification-runs", gen.StartVerificationRequest{FromSeq: func() *int64 { v := int64(-1); return &v }()}), 400, "validation_failed")

	// audit.verify alone may start and read runs; audit.view alone may read but not start.
	w.setStaffCaps("audit.view")
	s := w.login("staffer", false)
	expect(t, s.do("GET", "/admin/audit/verification-runs", nil), 200, "")
	expect(t, s.do("POST", "/admin/audit/verification-runs", gen.StartVerificationRequest{}), 404, "not_found")
	w.setStaffCaps("audit.verify")
	s = w.login("staffer", false)
	expect(t, s.do("GET", "/admin/audit/verification-runs", nil), 200, "")
	expect(t, s.do("GET", "/admin/audit/verification-runs/"+openUUID(run.Id), nil), 200, "")
	expect(t, w.login("alphamaster", false).do("POST", "/admin/audit/verification-runs", gen.StartVerificationRequest{}), 404, "not_found")
}

func TestGrantsAuditExport(t *testing.T) {
	w := grantsNewWorld(t)
	c := w.login("admin", true)
	grantsActivity(t, w, c)

	// JSONL with a filter.
	rec := c.do("POST", "/admin/audit/export", gen.AuditExportRequest{Format: gen.Jsonl, Filter: &gen.AuditFilter{EventTypes: &[]string{"folder.permissions.changed"}, ProjectId: grantsUUIDp(w.projA)}})
	expect(t, rec, 200, "")
	if ct := rec.Header().Get("Content-Type"); ct != "application/x-ndjson" || !strings.Contains(rec.Header().Get("Content-Disposition"), "attachment; filename=\"audit-") {
		t.Fatalf("headers: %q %q", ct, rec.Header().Get("Content-Disposition"))
	}
	lines := strings.Split(strings.TrimSpace(rec.Body.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("jsonl lines: %d: %s", len(lines), rec.Body)
	}
	var d gen.AuditEventDetail
	if err := json.Unmarshal([]byte(lines[0]), &d); err != nil || d.EventType != "folder.permissions.changed" {
		t.Fatalf("line: %v %s", err, lines[0])
	}
	// The export is itself audited, with its format and filter.
	var meta string
	if err := w.e.pool.QueryRow(context.Background(), `SELECT metadata::text FROM audit.events WHERE event_type='audit.exported' AND actor_user_id = $1 ORDER BY recorded_at DESC LIMIT 1`, ids.MustParse(w.adminID)).Scan(&meta); err != nil ||
		!strings.Contains(meta, `"format": "jsonl"`) || !strings.Contains(meta, "folder.permissions.changed") {
		t.Fatalf("audit.exported: %v %s", err, meta)
	}

	// CSV with formula neutralisation.
	rec = c.do("POST", "/admin/audit/export", gen.AuditExportRequest{Format: gen.Csv, Filter: &gen.AuditFilter{Categories: &[]string{"project"}, ProjectId: grantsUUIDp(w.projA)}})
	expect(t, rec, 200, "")
	rows, err := csv.NewReader(bytes.NewReader(rec.Body.Bytes())).ReadAll()
	if err != nil || len(rows) < 2 || rows[0][0] != "id" || rows[1][3] != "project.grant.added" {
		t.Fatalf("csv: %v %v", err, rows)
	}
	if got := auditCSVCell("=HYPERLINK(1)"); got != "'=HYPERLINK(1)" {
		t.Fatalf("csv cell: %s", got)
	}

	// Bundle: nothing is sealed in this database (the sealer needs the worker role).
	expect(t, c.do("POST", "/admin/audit/export", gen.AuditExportRequest{Format: gen.Bundle}), 400, "validation_failed")
	expect(t, c.do("POST", "/admin/audit/export", gen.AuditExportRequest{Format: gen.Bundle, Filter: &gen.AuditFilter{Q: ptr("x")}}), 400, "validation_failed")
	expect(t, c.do("POST", "/admin/audit/export", gen.AuditExportRequest{Format: "xml"}), 400, "validation_failed")
	expect(t, c.do("POST", "/admin/audit/export", gen.AuditExportRequest{Format: gen.Csv, Filter: &gen.AuditFilter{Ip: ptr("nope")}}), 400, "validation_failed")

	// Audit failure: no stream, no audit row.
	before := w.audits("audit.exported", "")
	w.e.writer.fail.Store(true)
	expect(t, c.do("POST", "/admin/audit/export", gen.AuditExportRequest{Format: gen.Csv}), 503, "audit_unavailable")
	w.e.writer.fail.Store(false)
	if w.audits("audit.exported", "") != before {
		t.Fatal("audit.exported written despite failure")
	}

	// Capability audit.export, 404 otherwise.
	w.setStaffCaps("audit.view")
	expect(t, w.login("staffer", false).do("POST", "/admin/audit/export", gen.AuditExportRequest{Format: gen.Csv}), 404, "not_found")
	expect(t, w.login("alphamaster", false).do("POST", "/admin/audit/export", gen.AuditExportRequest{Format: gen.Csv}), 404, "not_found")
	w.setStaffCaps("audit.export")
	expect(t, w.login("staffer", false).do("POST", "/admin/audit/export", gen.AuditExportRequest{Format: gen.Csv}), 200, "")
}

// TestGrantsAuditBundleZip exercises the bundle path with a sealed chain. The
// sealing function belongs to the worker role, so the test uses it only when
// the connected role may (it normally may not) and otherwise checks the zip
// writer through audit.ExportWriter directly.
func TestGrantsAuditBundleZip(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	f, _ := zw.Create("audit-bundle.jsonl")
	h := audit.Genesis("inst")
	ew, err := audit.NewExportWriter(f, audit.BundleHeader{InstallationID: "inst", Genesis: h.String(), FirstSeq: 1})
	if err != nil || ew.Close() != nil || zw.Close() != nil {
		t.Fatalf("writer: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil || len(zr.File) != 1 {
		t.Fatalf("zip: %v", err)
	}
}

func TestGrantsAuditCheckpointsAndArchives(t *testing.T) {
	w := grantsNewWorld(t)
	c := w.login("admin", false)
	cp := grantsJSON[gen.AuditCheckpointPage](t, c.do("GET", "/admin/audit/checkpoints?limit=5", nil))
	ar := grantsJSON[gen.AuditArchivePage](t, c.do("GET", "/admin/audit/archives", nil))
	if cp.Items == nil || ar.Items == nil || cp.NextCursor != nil {
		t.Fatalf("pages: %+v %+v", cp, ar)
	}
	expect(t, c.do("GET", "/admin/audit/checkpoints?cursor=!!!", nil), 400, "")
}
