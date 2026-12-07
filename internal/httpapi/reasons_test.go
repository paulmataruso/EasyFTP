// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
)

func reasonOf(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	d, _ := problemOf(t, rec)["detail"].(string)
	return d
}

// Every problem carries a reason a person can read.
func TestProblemsCarryDetail(t *testing.T) {
	// Validation: the first field message, joined when several.
	m1, m2 := "Enter a name", "Use a shorter code"
	p := &ProblemError{Status: 400, Code: "validation_failed", Errors: []gen.FieldError{
		{Field: "name", Code: "required", Message: &m1}, {Field: "code", Code: "too_long", Message: &m2}}}
	rec := httptest.NewRecorder()
	WriteProblem(rec, httptest.NewRequest("GET", "/x", nil), p)
	if d := reasonOf(t, rec); d != "Enter a name. Use a shorter code." {
		t.Fatalf("validation detail %q", d)
	}
	// Every conflict code the handlers emit has a message.
	for code := range map[string]bool{"code_taken": true, "email_taken": true, "username_taken": true, "grant_exists": true,
		"rule_exists": true, "name_conflict": true, "role_in_use": true, "role_built_in": true, "master_protected": true,
		"admin_protected": true, "user_not_deletable": true, "client_archived": true, "invalid_state": true,
		"password_reset_unavailable": true, "invitation_not_pending": true, "target_not_eligible": true,
		"would_lock_out_caller": true, "master_exists": true, "pin_limit": true, "scan_hold": true} {
		rec := httptest.NewRecorder()
		WriteProblem(rec, httptest.NewRequest("GET", "/x", nil), &ProblemError{Status: 409, Code: code})
		if d := reasonOf(t, rec); d == "" {
			t.Errorf("%s has no detail", code)
		}
	}
	// An explicit detail wins.
	rec = httptest.NewRecorder()
	WriteProblem(rec, httptest.NewRequest("GET", "/x", nil), &ProblemError{Status: 409, Code: "email_taken", Detail: "custom"})
	if reasonOf(t, rec) != "custom" {
		t.Fatal("explicit detail overwritten")
	}
	if !strings.Contains(upExtensionMessage("a.PDF"), ".pdf") || upHumanBytes(5<<20) != "5 MB" {
		t.Fatal(upExtensionMessage("a.PDF"), upHumanBytes(5<<20))
	}
}

func TestGrantExpiryCanBeCleared(t *testing.T) {
	w := grantsNewWorld(t)
	c := w.login("admin", true)
	base := "/admin/projects/" + w.projA + "/grants"
	rec := c.do("POST", base, gen.GrantCreate{PrincipalType: gen.GrantCreatePrincipalTypeClient, PrincipalId: grantsUUID(w.clientA), Profile: gen.ProfileFull})
	expect(t, rec, 201, "")
	g := grantsJSON[gen.ProjectGrant](t, rec)
	url := base + "/" + openUUID(g.Id)
	exp := map[string]any{"expires_at": "2999-01-01T00:00:00Z"}
	rec = c.do("PATCH", url, exp)
	expect(t, rec, 200, "")
	if grantsJSON[gen.ProjectGrant](t, rec).ExpiresAt == nil {
		t.Fatal("expiry not set")
	}
	// Absent: unchanged.
	rec = c.do("PATCH", url, map[string]any{"can_share": false})
	expect(t, rec, 200, "")
	if grantsJSON[gen.ProjectGrant](t, rec).ExpiresAt == nil {
		t.Fatal("absent expires_at cleared the expiry")
	}
	// null: no expiry.
	rec = c.do("PATCH", url, map[string]any{"expires_at": nil})
	expect(t, rec, 200, "")
	if e := grantsJSON[gen.ProjectGrant](t, rec).ExpiresAt; e != nil {
		t.Fatalf("expiry not cleared: %v", e)
	}
	// A duplicate grant explains itself.
	rec = c.do("POST", base, gen.GrantCreate{PrincipalType: gen.GrantCreatePrincipalTypeClient, PrincipalId: grantsUUID(w.clientA), Profile: gen.ProfileFull})
	expect(t, rec, 409, "grant_exists")
	if reasonOf(t, rec) == "" {
		t.Fatal("grant_exists has no detail")
	}
}

func TestAdminIPAllowedDecision(t *testing.T) {
	pf := func(s string) netip.Prefix { return netip.MustParsePrefix(s) }
	ip := netip.MustParseAddr("192.0.2.5")
	if !adminIPAllowed(nil, ip) || !adminIPAllowed([]ipRule{{pf("10.0.0.0/8"), false}}, ip) {
		t.Fatal("no allow rules: only denies apply")
	}
	if adminIPAllowed([]ipRule{{pf("10.0.0.0/8"), true}}, ip) {
		t.Fatal("allow list without a match must block")
	}
	if !adminIPAllowed([]ipRule{{pf("10.0.0.0/8"), true}, {pf("192.0.2.0/24"), true}}, ip) {
		t.Fatal("matching allow must pass")
	}
	if adminIPAllowed([]ipRule{{pf("192.0.2.0/24"), true}, {pf("192.0.2.5/32"), false}}, ip) {
		t.Fatal("deny wins")
	}
	if adminIPAllowed([]ipRule{{pf("10.0.0.0/8"), true}}, netip.Addr{}) {
		t.Fatal("unknown address fails closed")
	}
}

// admin_area_ip_allowlist_enabled is enforced on /admin/*, audited, and
// guarded against locking the caller out.
func TestAdminAreaIPAllowlistEnforced(t *testing.T) {
	w := settingsSetup(t, "http", false)
	c := w.admin // signed in from the harness address, 192.0.2.x
	w.reauth(c)
	// Turning the switch on with an allow list that excludes the caller is refused.
	expect(t, c.do("POST", "/admin/ip-rules", gen.IpRuleWrite{Cidr: "198.51.100.0/24", Action: "allow", Scope: "admin_web"}), 201, "")
	sec := settingsMap(t, c.do("GET", "/admin/settings/security", nil))
	sec["admin_area_ip_allowlist_enabled"] = true
	expect(t, settingsPut(c, "security", sec), 409, "would_lock_out_caller")
	expect(t, c.do("POST", "/admin/ip-rules", gen.IpRuleWrite{Cidr: "192.0.2.0/24", Action: "allow", Scope: "admin_web"}), 201, "")
	expect(t, settingsPut(c, "security", sec), 200, "")
	// Allowed address still works; the caller cannot remove its own allow rule.
	rec := c.do("GET", "/admin/ip-rules", nil)
	expect(t, rec, 200, "")
	id := settingsJSONID(t, rec, "192.0.2.0/24")
	expect(t, c.do("DELETE", "/admin/ip-rules/"+id, nil), 409, "would_lock_out_caller")
	// Another address is blocked, with a reason, and the denial is audited.
	other := w.client()
	other.ip = "203.0.113.50"
	before := w.audits("security.ip.blocked")
	rec = other.do("GET", "/admin/ip-rules", nil)
	expect(t, rec, 403, "ip_not_allowed")
	if reasonOf(t, rec) == "" || w.audits("security.ip.blocked") != before+1 {
		t.Fatalf("blocked without reason or audit: %s", rec.Body)
	}
	// Non-admin paths are untouched.
	expect(t, other.do("GET", "/healthz-not-api", nil), 404, "")
	// Switch off: everyone passes again.
	sec = settingsMap(t, c.do("GET", "/admin/settings/security", nil))
	sec["admin_area_ip_allowlist_enabled"] = false
	expect(t, settingsPut(c, "security", sec), 200, "")
	other2 := w.client()
	other2.ip = "203.0.113.51"
	expect(t, other2.do("GET", "/admin/ip-rules", nil), 401, "unauthenticated")
}

func settingsJSONID(t *testing.T, rec *httptest.ResponseRecorder, cidr string) string {
	t.Helper()
	var l gen.IpRuleList
	if err := json.Unmarshal(rec.Body.Bytes(), &l); err != nil {
		t.Fatal(err, rec.Body)
	}
	for _, r := range l.Items {
		if r.Cidr == cidr {
			return openUUID(r.Id)
		}
	}
	t.Fatalf("no rule %s", cidr)
	return ""
}

func TestUploadHumanBytes(t *testing.T) {
	for n, want := range map[int64]string{
		512: "512 bytes", 100 << 10: "100 KB", 1536 << 10: "1.5 MB", 250 << 20: "250 MB",
		2 << 30: "2 GB", 5 << 30: "5 GB", 1 << 40: "1 TB", 1<<30 - 1: "1024 MB",
	} {
		if got := upHumanBytes(n); got != want {
			t.Errorf("upHumanBytes(%d) = %q, want %q", n, got, want)
		}
	}
}
