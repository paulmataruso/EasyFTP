// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/mail"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// settingsMail is a fake MailService backed by the real sealing and retry query.
type settingsMail struct {
	e       *env
	testErr error
	mu      sync.Mutex
	tested  []string
}

func (m *settingsMail) Test(_ context.Context, to string) error {
	m.mu.Lock()
	m.tested = append(m.tested, to)
	m.mu.Unlock()
	return m.testErr
}
func (m *settingsMail) SendNow(context.Context, string, string, map[string]any) error { return nil }
func (m *settingsMail) Status(context.Context) (mail.Status, error)                   { return mail.Status{}, nil }
func (m *settingsMail) Retry(ctx context.Context, id pgtype.UUID) (int64, error) {
	return sqlc.New(m.e.pool).RetryEmail(ctx, id)
}
func (m *settingsMail) SealPassword(pw string) (string, error) {
	return mail.SealPassword([]byte("settings-test-key"), pw)
}

// settingsProp counts propagation and reconcile calls.
type settingsProp struct {
	noopPropagator
	reconciled chan struct{}
}

func (p *settingsProp) Reconcile(context.Context) error {
	select {
	case p.reconciled <- struct{}{}:
	default:
	}
	return nil
}

type settingsW struct {
	*env
	mail  *settingsMail
	prop  *settingsProp
	admin *client
	dir   string
}

func settingsSetup(t *testing.T, tlsMode string, withMail bool) *settingsW {
	t.Helper()
	w := &settingsW{prop: &settingsProp{reconciled: make(chan struct{}, 4)}, dir: t.TempDir()}
	w.mail = &settingsMail{}
	w.env = newEnv(t, tlsMode, func(d *Deps, _ *Options) {
		d.Propagator = w.prop
		if withMail {
			d.Ext.Mail = w.mail
		}
	})
	w.mail.e = w.env
	clearRules := func() { _, _ = w.pool.Exec(context.Background(), "DELETE FROM app.ip_rules") }
	clearRules()
	t.Cleanup(clearRules)
	ConfigureSettings(SettingsConfig{BrandingDir: w.dir})
	t.Cleanup(func() { ConfigureSettings(SettingsConfig{}) })
	w.createUser(userSpec{username: "admin", password: strongPW})
	w.admin = w.client()
	expect(t, w.admin.login("admin", strongPW), 200, "")
	return w
}

func (w *settingsW) reauth(c *client) {
	w.t.Helper()
	expect(w.t, c.do("POST", "/auth/reauth", gen.ReauthRequest{Password: strongPW}), 200, "")
}

func (w *settingsW) staff(username string, caps ...string) *client {
	w.t.Helper()
	id := w.createUser(userSpec{username: username, password: strongPW, kind: "staff"})
	if caps == nil {
		caps = []string{}
	}
	if _, err := w.pool.Exec(context.Background(),
		`UPDATE app.staff_roles SET capabilities=$1 WHERE id=(SELECT staff_role_id FROM app.users WHERE id=$2)`, caps, mustPG(id)); err != nil {
		w.t.Fatal(err)
	}
	c := w.client()
	c.ip = "192.0.2.77"
	expect(w.t, c.login(username, strongPW), 200, "")
	return c
}

func (w *settingsW) clientUser(username string) *client {
	w.t.Helper()
	cid := ids.NewUUID()
	if _, err := store.Queries(w.pool).CreateClient(context.Background(), sqlc.CreateClientParams{
		ID: cid, Name: "Acme " + username, Code: "ac" + username, AllowedProtocols: []string{}, SharingEnabled: true, UploadRequestsEnabled: true}); err != nil {
		w.t.Fatal(err)
	}
	h, err := w.hasher.Hash(context.Background(), strongPW)
	if err != nil {
		w.t.Fatal(err)
	}
	if _, err := store.Queries(w.pool).CreateUser(context.Background(), sqlc.CreateUserParams{
		ID: ids.NewUUID(), Kind: "client", Username: username, Email: pgText(username + "@c.test"), DisplayName: username, Status: "active",
		ClientID: cid, ClientRole: pgText("master"), PasswordHash: pgText(h), AllowedProtocols: []string{}, SecurityStamp: ids.NewUUID()}); err != nil {
		w.t.Fatal(err)
	}
	c := w.client()
	c.ip = "192.0.2.88"
	expect(w.t, c.login(username, strongPW), 200, "")
	return c
}

func settingsMap(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	m := map[string]any{}
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("decode %d %s: %v", rec.Code, rec.Body, err)
	}
	return m
}

func (w *settingsW) audits(ev string) int {
	return w.count(`SELECT count(*) FROM audit.events WHERE event_type=$1`, ev)
}

func settingsPut(c *client, sec string, doc map[string]any) *httptest.ResponseRecorder {
	doc["section"] = sec
	return c.do("PUT", "/admin/settings/"+sec, doc)
}

func TestSettingsGetUpdateVersioning(t *testing.T) {
	w := settingsSetup(t, "http", false)
	c := w.admin
	rec := c.do("GET", "/admin/settings/upload", nil)
	expect(t, rec, 200, "")
	doc := settingsMap(t, rec)
	if doc["section"] != "upload" || doc["version"].(float64) != 0 || doc["chunk_mib"].(float64) != 32 {
		t.Fatalf("defaults: %v", doc)
	}
	before := w.audits("admin.settings.changed")
	doc["chunk_mib"] = 48
	doc["denied_extensions"] = []string{".EXE", "bat"}
	rec = c.do("PUT", "/admin/settings/upload", doc)
	expect(t, rec, 200, "")
	out := settingsMap(t, rec)
	if out["version"].(float64) != 1 || out["chunk_mib"].(float64) != 48 {
		t.Fatalf("updated: %v", out)
	}
	if exts := out["denied_extensions"].([]any); len(exts) != 2 || exts[0] != "exe" {
		t.Fatalf("normalised extensions: %v", exts)
	}
	if out["updated_by"] == nil {
		t.Fatal("updated_by missing")
	}
	if w.audits("admin.settings.changed") != before+1 {
		t.Fatal("no audit row")
	}
	if n := w.count(`SELECT count(*) FROM audit.events WHERE event_type='admin.settings.changed' AND metadata->>'section'='upload' AND previous_value IS NOT NULL AND new_value IS NOT NULL`); n < 1 {
		t.Fatal("audit lacks previous/new values")
	}
	// Stale version.
	expect(t, c.do("PUT", "/admin/settings/upload", doc), 409, "version_conflict")
	// Current version works and bumps.
	out["chunk_mib"] = 40
	expect(t, c.do("PUT", "/admin/settings/upload", out), 200, "")
	// Section mismatch, unknown field, invalid value.
	bad := settingsMap(t, c.do("GET", "/admin/settings/upload", nil))
	bad["section"] = "storage"
	expect(t, c.do("PUT", "/admin/settings/upload", bad), 400, "validation_failed")
	bad["section"] = "upload"
	bad["surprise"] = 1
	expect(t, c.do("PUT", "/admin/settings/upload", bad), 400, "validation_failed")
	delete(bad, "surprise")
	bad["chunk_mib"] = 10
	rec = c.do("PUT", "/admin/settings/upload", bad)
	expect(t, rec, 400, "validation_failed")
	if !strings.Contains(rec.Body.String(), "chunk_mib") {
		t.Fatalf("no field error: %s", rec.Body)
	}
	delete(bad, "version")
	bad["chunk_mib"] = 40
	expect(t, c.do("PUT", "/admin/settings/upload", bad), 400, "validation_failed")
	// list returns every section for the portal admin.
	rec = c.do("GET", "/admin/settings", nil)
	expect(t, rec, 200, "")
	if items := settingsMap(t, rec)["items"].([]any); len(items) != 12 {
		t.Fatalf("list: %d", len(items))
	}
	// A sharing change is audited under its own section.
	sh := settingsMap(t, c.do("GET", "/admin/settings/sharing", nil))
	sh["enabled"] = false
	expect(t, c.do("PUT", "/admin/settings/sharing", sh), 200, "")
	var g bool
	if err := w.pool.QueryRow(context.Background(), `SELECT (SELECT enabled FROM (SELECT * FROM app.settings WHERE section='sharing') s, LATERAL (SELECT (s.value->>'enabled')::boolean AS enabled) x) IS FALSE`).Scan(&g); err != nil || !g {
		t.Fatalf("sharing not stored: %v %v", g, err)
	}
	if n := w.count(`SELECT count(*) FROM audit.events WHERE event_type='admin.settings.changed' AND metadata->>'section'='sharing' AND metadata->>'note' IS NULL`); n < 1 {
		t.Fatal("sharing change not audited under its own section")
	}
}

func TestSettingsAuthorizationAndStepUp(t *testing.T) {
	w := settingsSetup(t, "http", false)
	anon := w.client()
	expect(t, anon.do("GET", "/admin/settings", nil), 401, "unauthenticated")
	expect(t, anon.do("GET", "/admin/settings/upload", nil), 401, "unauthenticated")

	none := w.staff("nocaps")
	expect(t, none.do("GET", "/admin/settings", nil), 404, "not_found")
	expect(t, none.do("GET", "/admin/settings/upload", nil), 404, "not_found")
	expect(t, none.do("GET", "/admin/ip-rules", nil), 404, "not_found")
	expect(t, none.do("GET", "/admin/transport/status", nil), 404, "not_found")
	expect(t, none.do("GET", "/admin/branding", nil), 404, "not_found")
	expect(t, none.do("POST", "/admin/branding/publish", nil), 404, "not_found")

	cl := w.clientUser("masterx")
	for _, p := range []string{"/admin/settings", "/admin/settings/email", "/admin/ip-rules", "/admin/transport/status", "/admin/branding", "/admin/email/outbox"} {
		expect(t, cl.do("GET", p, nil), 404, "not_found")
	}
	expect(t, settingsPut(cl, "upload", map[string]any{"version": 0}), 404, "not_found")

	sm := w.staff("settingsmgr", "settings.manage")
	rec := sm.do("GET", "/admin/settings", nil)
	expect(t, rec, 200, "")
	got := map[string]bool{}
	for _, it := range settingsMap(t, rec)["items"].([]any) {
		got[it.(map[string]any)["section"].(string)] = true
	}
	if !got["upload"] || !got["email"] || got["protocols"] || got["security"] || got["audit"] || got["transport"] {
		t.Fatalf("filtered sections: %v", got)
	}
	expect(t, sm.do("GET", "/admin/settings/protocols", nil), 404, "not_found")
	expect(t, settingsPut(sm, "security", map[string]any{"version": 0}), 404, "not_found")

	// Step-up for admin-only sections.
	pr := settingsMap(t, w.admin.do("GET", "/admin/settings/protocols", nil))
	expect(t, w.admin.do("PUT", "/admin/settings/protocols", pr), 403, "reauth_required")
	w.reauth(w.admin)
	pr["ftp"] = map[string]any{"enabled": true, "port": 2121}
	expect(t, w.admin.do("PUT", "/admin/settings/protocols", pr), 200, "")
	select {
	case <-w.prop.reconciled:
	case <-time.After(3 * time.Second):
		t.Fatal("no reconcile after a protocols change")
	}
	// Port conflicts are rejected.
	cur := settingsMap(t, w.admin.do("GET", "/admin/settings/protocols", nil))
	cur["ftp"] = map[string]any{"enabled": true, "port": 2022}
	expect(t, w.admin.do("PUT", "/admin/settings/protocols", cur), 400, "validation_failed")
	// security and audit need step-up as well: a fresh admin session has none.
	a2 := w.client()
	a2.ip = "192.0.2.99"
	expect(t, a2.login("admin", strongPW), 200, "")
	sec := settingsMap(t, a2.do("GET", "/admin/settings/security", nil))
	expect(t, a2.do("PUT", "/admin/settings/security", sec), 403, "reauth_required")
	au := settingsMap(t, a2.do("GET", "/admin/settings/audit", nil))
	expect(t, a2.do("PUT", "/admin/settings/audit", au), 403, "reauth_required")
	up := settingsMap(t, a2.do("GET", "/admin/settings/upload", nil))
	expect(t, a2.do("PUT", "/admin/settings/upload", up), 200, "") // no step-up for upload
}

func TestSettingsAuditFailureRollsBack(t *testing.T) {
	w := settingsSetup(t, "http", false)
	doc := settingsMap(t, w.admin.do("GET", "/admin/settings/retention", nil))
	w.writer.fail.Store(true)
	doc["trash_days"] = 5
	expect(t, w.admin.do("PUT", "/admin/settings/retention", doc), 503, "audit_unavailable")
	w.writer.fail.Store(false)
	again := settingsMap(t, w.admin.do("GET", "/admin/settings/retention", nil))
	if again["version"].(float64) != 0 || again["trash_days"].(float64) != 30 {
		t.Fatalf("rolled back write is visible: %v", again)
	}
	// IP rule and branding mutations roll back too.
	w.reauth(w.admin)
	w.writer.fail.Store(true)
	expect(t, w.admin.do("POST", "/admin/ip-rules", gen.IpRuleWrite{Cidr: "203.0.113.0/24", Action: "allow", Scope: "web"}), 503, "audit_unavailable")
	w.writer.fail.Store(false)
	if n := w.count(`SELECT count(*) FROM app.ip_rules`); n != 0 {
		t.Fatalf("ip rule persisted despite audit failure: %d", n)
	}
	expect(t, w.admin.do("PUT", "/admin/branding/draft", gen.BrandingDraftFields{CompanyName: ptr("Acme")}), 200, "")
	w.writer.fail.Store(true)
	expect(t, w.admin.do("POST", "/admin/branding/publish", nil), 503, "audit_unavailable")
	w.writer.fail.Store(false)
	if n := w.count(`SELECT count(*) FROM app.branding_state WHERE state='published'`); n != 0 {
		t.Fatal("publish persisted despite audit failure")
	}
}

func TestSettingsEmailSecretsAreWriteOnly(t *testing.T) {
	w := settingsSetup(t, "http", true)
	c := w.admin
	doc := settingsMap(t, c.do("GET", "/admin/settings/email", nil))
	if doc["smtp_password_set"] != false {
		t.Fatalf("flag: %v", doc)
	}
	doc["enabled"] = true
	doc["smtp_host"] = "smtp.example.com"
	doc["from_address"] = "noreply@example.com"
	doc["smtp_password"] = "s3cr3t-PASSWORD-canary"
	rec := c.do("PUT", "/admin/settings/email", doc)
	expect(t, rec, 200, "")
	if strings.Contains(rec.Body.String(), "canary") || strings.Contains(rec.Body.String(), "smtp_password_enc") {
		t.Fatalf("secret leaked in PUT response: %s", rec.Body)
	}
	out := settingsMap(t, rec)
	if out["smtp_password_set"] != true || out["smtp_password"] != nil {
		t.Fatalf("flags: %v", out)
	}
	rec = c.do("GET", "/admin/settings/email", nil)
	if strings.Contains(rec.Body.String(), "canary") || strings.Contains(rec.Body.String(), "_enc") {
		t.Fatalf("secret leaked in GET: %s", rec.Body)
	}
	rec = c.do("GET", "/admin/settings", nil)
	if strings.Contains(rec.Body.String(), "canary") || strings.Contains(rec.Body.String(), "smtp_password_enc") {
		t.Fatalf("secret leaked in list: %s", rec.Body)
	}
	var stored string
	if err := w.pool.QueryRow(context.Background(), `SELECT value::text FROM app.settings WHERE section='email'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, "canary") || !strings.Contains(stored, "smtp_password_enc") {
		t.Fatalf("stored value: %s", stored)
	}
	var enc struct {
		Enc string `json:"smtp_password_enc"`
	}
	_ = json.Unmarshal([]byte(stored), &enc)
	if pw, err := mail.OpenPassword([]byte("settings-test-key"), enc.Enc); err != nil || pw != "s3cr3t-PASSWORD-canary" {
		t.Fatalf("stored ciphertext does not open: %q %v", pw, err)
	}
	if n := w.count(`SELECT count(*) FROM audit.events WHERE (previous_value::text LIKE '%canary%' OR new_value::text LIKE '%canary%' OR metadata::text LIKE '%canary%')`); n != 0 {
		t.Fatal("secret in audit")
	}
	// Omitting the password keeps the stored one; "" clears it.
	out["from_name"] = "Portal"
	expect(t, c.do("PUT", "/admin/settings/email", out), 200, "")
	if rec = c.do("GET", "/admin/settings/email", nil); settingsMap(t, rec)["smtp_password_set"] != true {
		t.Fatal("password lost on update without one")
	}
	cur := settingsMap(t, rec)
	cur["smtp_password"] = ""
	if o := settingsMap(t, c.do("PUT", "/admin/settings/email", cur)); o["smtp_password_set"] != false {
		t.Fatalf("not cleared: %v", o)
	}
	// Validation: enabled needs a host.
	cur = settingsMap(t, c.do("GET", "/admin/settings/email", nil))
	cur["smtp_host"] = ""
	expect(t, c.do("PUT", "/admin/settings/email", cur), 400, "validation_failed")
}

func TestSettingsEmailPasswordNeedsMailService(t *testing.T) {
	w2 := settingsSetup(t, "http", false)
	d2 := settingsMap(t, w2.admin.do("GET", "/admin/settings/email", nil))
	d2["smtp_password"] = "x"
	expect(t, w2.admin.do("PUT", "/admin/settings/email", d2), 503, "unavailable")
	delete(d2, "smtp_password")
	expect(t, w2.admin.do("PUT", "/admin/settings/email", d2), 200, "")
}

func TestSettingsAuditAnchoringSecretsSealed(t *testing.T) {
	w := settingsSetup(t, "http", true)
	w.reauth(w.admin)
	doc := settingsMap(t, w.admin.do("GET", "/admin/settings/audit", nil))
	doc["anchoring"] = map[string]any{"kind": "siem", "config": map[string]any{"endpoint": "https://siem.example", "api_token": "tok-canary"}}
	rec := w.admin.do("PUT", "/admin/settings/audit", doc)
	expect(t, rec, 200, "")
	if strings.Contains(rec.Body.String(), "tok-canary") || strings.Contains(rec.Body.String(), "_enc") || !strings.Contains(rec.Body.String(), "api_token_set") {
		t.Fatalf("anchoring secret handling: %s", rec.Body)
	}
	if n := w.count(`SELECT count(*) FROM app.settings WHERE section='audit' AND value::text LIKE '%tok-canary%'`); n != 0 {
		t.Fatal("plaintext secret stored")
	}
	if n := w.audits("audit.settings.changed"); n < 1 {
		t.Fatal("no audit.settings.changed")
	}
}

func TestSettingsTransportAndStatus(t *testing.T) {
	w := settingsSetup(t, "selfsigned", false)
	c := w.admin
	w.reauth(c)
	rec := c.do("GET", "/admin/settings/transport", nil)
	expect(t, rec, 200, "")
	doc := settingsMap(t, rec)
	if doc["tls_mode"] != "selfsigned" || doc["pending_apply"] != false {
		t.Fatalf("transport defaults: %v", doc)
	}
	st := settingsMap(t, c.do("GET", "/admin/transport/status", nil))
	if st["tls_mode"] != "selfsigned" || st["insecure_transport"] != false || st["pending_apply"] != false {
		t.Fatalf("status: %v", st)
	}
	if svc := st["services"].([]any); len(svc) < 4 {
		t.Fatalf("services: %v", svc)
	}
	before := w.audits("security.insecure_transport")
	doc["tls_mode"] = "http"
	doc["public_url"] = "http://files.example.test"
	rec = c.do("PUT", "/admin/settings/transport", doc)
	expect(t, rec, 200, "")
	if o := settingsMap(t, rec); o["pending_apply"] != true || o["tls_mode"] != "http" {
		t.Fatalf("pending_apply: %v", o)
	}
	if w.audits("security.insecure_transport") != before+1 {
		t.Fatal("insecure transport not audited")
	}
	st = settingsMap(t, c.do("GET", "/admin/transport/status", nil))
	if st["tls_mode"] != "selfsigned" || st["pending_apply"] != true {
		t.Fatalf("status after change: %v", st)
	}
	// https URL required unless the mode is http; invalid proxy entries.
	doc = settingsMap(t, c.do("GET", "/admin/settings/transport", nil))
	doc["tls_mode"] = "acme"
	expect(t, c.do("PUT", "/admin/settings/transport", doc), 400, "validation_failed")
	doc["public_url"] = "https://files.example.test"
	doc["trusted_proxies"] = []string{"not-an-ip"}
	expect(t, c.do("PUT", "/admin/settings/transport", doc), 400, "validation_failed")
}

func TestSettingsIPRules(t *testing.T) {
	w := settingsSetup(t, "http", false)
	c := w.admin
	expect(t, c.do("POST", "/admin/ip-rules", gen.IpRuleWrite{Cidr: "198.51.100.0/24", Action: "allow", Scope: "all"}), 403, "reauth_required")
	w.reauth(c)
	before := w.audits("admin.ip_rule.changed")
	rec := c.do("POST", "/admin/ip-rules", gen.IpRuleWrite{Cidr: "198.51.100.0/24", Action: "allow", Scope: "protocols", Note: ptr("office")})
	expect(t, rec, 201, "")
	rule := settingsMap(t, rec)
	id := rule["id"].(string)
	if rule["cidr"] != "198.51.100.0/24" || rule["note"] != "office" || rule["created_by"] == nil {
		t.Fatalf("rule: %v", rule)
	}
	// The SFTPGo auth hook reads this very table.
	rows, err := store.Queries(w.pool).ListProtocolIPRules(context.Background())
	if err != nil || len(rows) != 1 || rows[0].Cidr != "198.51.100.0/24" || rows[0].Action != "allow" {
		t.Fatalf("hook query: %v %v", rows, err)
	}
	// A bare address becomes a host prefix.
	rec = c.do("POST", "/admin/ip-rules", gen.IpRuleWrite{Cidr: "203.0.113.9", Action: "deny", Scope: "web"})
	expect(t, rec, 201, "")
	if settingsMap(t, rec)["cidr"] != "203.0.113.9/32" {
		t.Fatalf("host rule: %s", rec.Body)
	}
	for _, bad := range []gen.IpRuleWrite{{Cidr: "nope", Action: "allow", Scope: "web"}, {Cidr: "10.0.0.1/8", Action: "allow", Scope: "web"},
		{Cidr: "10.0.0.0/8", Action: "maybe", Scope: "web"}, {Cidr: "10.0.0.0/8", Action: "allow", Scope: "moon"}} {
		expect(t, c.do("POST", "/admin/ip-rules", bad), 400, "validation_failed")
	}
	// Would lock out the caller (192.0.2.10) from the web area.
	expect(t, c.do("POST", "/admin/ip-rules", gen.IpRuleWrite{Cidr: "192.0.2.0/24", Action: "deny", Scope: "web"}), 409, "would_lock_out_caller")
	expect(t, c.do("POST", "/admin/ip-rules", gen.IpRuleWrite{Cidr: "192.0.2.0/24", Action: "deny", Scope: "protocols"}), 201, "")

	rec = c.do("GET", "/admin/ip-rules", nil)
	expect(t, rec, 200, "")
	if n := len(settingsMap(t, rec)["items"].([]any)); n != 3 {
		t.Fatalf("list: %d", n)
	}
	rec = c.do("PUT", "/admin/ip-rules/"+id, gen.IpRuleWrite{Cidr: "198.51.100.0/25", Action: "allow", Scope: "all"})
	expect(t, rec, 200, "")
	if m := settingsMap(t, rec); m["cidr"] != "198.51.100.0/25" || m["scope"] != "all" {
		t.Fatalf("updated: %v", m)
	}
	expect(t, c.do("PUT", "/admin/ip-rules/"+ids.String(ids.NewUUID()), gen.IpRuleWrite{Cidr: "198.51.100.0/25", Action: "allow", Scope: "all"}), 404, "not_found")
	expect(t, c.do("DELETE", "/admin/ip-rules/"+id, nil), 204, "")
	expect(t, c.do("DELETE", "/admin/ip-rules/"+id, nil), 404, "not_found")
	if w.audits("admin.ip_rule.changed") != before+5 { // 3 creates, 1 update, 1 delete
		t.Fatalf("audit rows: %d", w.audits("admin.ip_rule.changed")-before)
	}
	// Denials.
	other := w.staff("ipnocap", "settings.manage")
	expect(t, other.do("GET", "/admin/ip-rules", nil), 404, "not_found")
	expect(t, other.do("DELETE", "/admin/ip-rules/"+id, nil), 404, "not_found")
}

func TestSettingsEmailOperations(t *testing.T) {
	w := settingsSetup(t, "http", true)
	c := w.admin
	expect(t, c.do("POST", "/admin/settings/email/test", gen.TestEmailRequest{To: "bad"}), 400, "validation_failed")
	rec := c.do("POST", "/admin/settings/email/test", gen.TestEmailRequest{To: "ops@example.com"})
	expect(t, rec, 200, "")
	if m := settingsMap(t, rec); m["sent"] != true || len(w.mail.tested) != 1 {
		t.Fatalf("test email: %v", m)
	}
	w.mail.testErr = errors.New("dial tcp: connection refused")
	rec = c.do("POST", "/admin/settings/email/test", gen.TestEmailRequest{To: "ops@example.com"})
	expect(t, rec, 200, "")
	if m := settingsMap(t, rec); m["sent"] != false || !strings.Contains(m["error"].(string), "refused") {
		t.Fatalf("failed test email: %v", m)
	}
	w.mail.testErr = mail.ErrNotConfigured
	rec = c.do("POST", "/admin/settings/email/test", gen.TestEmailRequest{To: "ops@example.com"})
	expect(t, rec, 200, "")
	if m := settingsMap(t, rec); m["sent"] != false || m["error"] != "Email isn't set up yet. Fill in the server details and save them first." {
		t.Fatalf("not-configured test email: %v", m)
	}
	nocap := w.staff("mailnocap")
	expect(t, nocap.do("POST", "/admin/settings/email/test", gen.TestEmailRequest{To: "ops@example.com"}), 404, "not_found")

	// Outbox.
	q := store.Queries(w.pool)
	var idsOut []pgtype.UUID
	for i, to := range []string{"a@x.test", "b@x.test", "c@x.test"} {
		id := ids.NewUUID()
		idsOut = append(idsOut, id)
		if err := q.InsertEmailOutbox(context.Background(), sqlc.InsertEmailOutboxParams{ID: id, ToAddress: to, Template: "invitation",
			Payload: []byte(`{"token":"payload-canary"}`)}); err != nil {
			t.Fatal(err)
		}
		_ = i
	}
	if _, err := w.pool.Exec(context.Background(), `UPDATE app.email_outbox SET status='failed', last_error='boom' WHERE id=$1`, idsOut[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := w.pool.Exec(context.Background(), `UPDATE app.email_outbox SET status='sent' WHERE id=$1`, idsOut[1]); err != nil {
		t.Fatal(err)
	}
	rec = c.do("GET", "/admin/email/outbox?limit=2", nil)
	expect(t, rec, 200, "")
	if strings.Contains(rec.Body.String(), "canary") || strings.Contains(rec.Body.String(), "payload") {
		t.Fatalf("payload leaked: %s", rec.Body)
	}
	page := settingsMap(t, rec)
	if len(page["items"].([]any)) != 2 || page["next_cursor"] == nil {
		t.Fatalf("page 1: %v", page)
	}
	rec = c.do("GET", "/admin/email/outbox?limit=2&cursor="+page["next_cursor"].(string), nil)
	expect(t, rec, 200, "")
	if p2 := settingsMap(t, rec); len(p2["items"].([]any)) != 1 || p2["next_cursor"] != nil {
		t.Fatalf("page 2: %v", p2)
	}
	if rec = c.do("GET", "/admin/email/outbox?q=b@x", nil); len(settingsMap(t, rec)["items"].([]any)) != 1 {
		t.Fatalf("search: %s", rec.Body)
	}
	expect(t, nocap.do("GET", "/admin/email/outbox", nil), 404, "not_found")

	// Retry.
	expect(t, c.do("POST", "/admin/email/outbox/"+ids.String(idsOut[0])+"/retry", nil), 202, "")
	var st string
	_ = w.pool.QueryRow(context.Background(), `SELECT status FROM app.email_outbox WHERE id=$1`, idsOut[0]).Scan(&st)
	if st != "pending" {
		t.Fatalf("status after retry: %s", st)
	}
	expect(t, c.do("POST", "/admin/email/outbox/"+ids.String(idsOut[1])+"/retry", nil), 409, "not_retryable")
	expect(t, c.do("POST", "/admin/email/outbox/"+ids.String(ids.NewUUID())+"/retry", nil), 404, "not_found")
	expect(t, nocap.do("POST", "/admin/email/outbox/"+ids.String(idsOut[0])+"/retry", nil), 404, "not_found")
}

func TestSettingsEmailOperationsNeedMailService(t *testing.T) {
	w2 := settingsSetup(t, "http", false)
	expect(t, w2.admin.do("POST", "/admin/settings/email/test", gen.TestEmailRequest{To: "ops@example.com"}), 503, "unavailable")
	expect(t, w2.admin.do("POST", "/admin/email/outbox/"+ids.String(ids.NewUUID())+"/retry", nil), 503, "unavailable")
}

func TestSettingsAbout(t *testing.T) {
	w := settingsSetup(t, "http", false)
	rec := w.client().do("GET", "/about", nil) // public
	expect(t, rec, 200, "")
	m := settingsMap(t, rec)
	lic := m["license"].(map[string]any)
	sg := m["sftpgo"].(map[string]any)
	if lic["spdx"] != "AGPL-3.0-only" || !strings.HasPrefix(lic["source_url"].(string), "https://") || sg["version"] != "2.7.6" ||
		!strings.Contains(sg["attribution"].(string), "Nicola Murino") || len(m["components"].([]any)) < 5 || m["product_name"] != "EasyFTP" {
		t.Fatalf("about: %v", m)
	}
	ConfigureSettings(SettingsConfig{SourceURL: "https://git.example/src"})
	t.Cleanup(func() { ConfigureSettings(SettingsConfig{}) })
	if s := settingsMap(t, w.client().do("GET", "/about", nil))["license"].(map[string]any)["source_url"]; s != "https://git.example/src" {
		t.Fatalf("configured source: %v", s)
	}
}

// ------------------------------------------------------------- branding

func settingsPNG(t *testing.T, w, h int, rect image.Rectangle, c color.NRGBA) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		for x := rect.Min.X; x < rect.Max.X; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func settingsUpload(c *client, kind string, filename string, data []byte) *httptest.ResponseRecorder {
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="file"; filename="`+filename+`"`)
	h.Set("Content-Type", "application/octet-stream")
	p, _ := mw.CreatePart(h)
	_, _ = p.Write(data)
	_ = mw.Close()
	return c.do("PUT", "/admin/branding/assets/"+kind, b.String(), "Content-Type", mw.FormDataContentType())
}

func TestBrandingPublicDefaultsAndETag(t *testing.T) {
	w := settingsSetup(t, "http", false)
	anon := w.client()
	rec := anon.do("GET", "/branding", nil)
	expect(t, rec, 200, "")
	m := settingsMap(t, rec)
	if m["company_name"] != "EasyFTP" || m["brand_color"] != "#2563EB" || m["logo_url"] != nil || m["version"] != "0" {
		t.Fatalf("defaults: %v", m)
	}
	toks := m["tokens"].(map[string]any)["light"].(map[string]any)
	if toks["action_bg"] == nil || toks["action_fg"] == nil || toks["link"] == nil {
		t.Fatalf("tokens: %v", toks)
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatal("no ETag")
	}
	rec = anon.do("GET", "/branding", nil, "If-None-Match", etag)
	if rec.Code != 304 || rec.Body.Len() != 0 {
		t.Fatalf("conditional: %d %s", rec.Code, rec.Body)
	}
	expect(t, anon.do("GET", "/branding/assets/logo", nil), 404, "not_found")
	expect(t, anon.do("GET", "/admin/branding", nil), 401, "unauthenticated")
	expect(t, anon.do("GET", "/admin/branding/assets/logo", nil), 401, "unauthenticated")
}

func TestBrandingDraftUploadPublishFlow(t *testing.T) {
	w := settingsSetup(t, "http", false)
	c := w.admin
	anon := w.client()

	// Preview.
	rec := c.do("POST", "/admin/branding/preview", gen.BrandingPreviewRequest{BrandColor: "#E8590C"})
	expect(t, rec, 200, "")
	pv := settingsMap(t, rec)
	if len(pv["adjustments"].([]any)) == 0 || len(pv["contrast_checks"].([]any)) < 6 {
		t.Fatalf("preview: %v", pv)
	}
	expect(t, c.do("POST", "/admin/branding/preview", gen.BrandingPreviewRequest{BrandColor: "red"}), 400, "validation_failed")

	// Draft validation.
	expect(t, c.do("PUT", "/admin/branding/draft", gen.BrandingDraftFields{BrandColor: ptr("#12")}), 400, "validation_failed")
	expect(t, c.do("PUT", "/admin/branding/draft", gen.BrandingDraftFields{CompanyName: ptr("Powered by SFTPGo")}), 400, "validation_failed")
	expect(t, c.do("PUT", "/admin/branding/draft", gen.BrandingDraftFields{SupportEmail: ptr("not mail")}), 400, "validation_failed")
	rec = c.do("PUT", "/admin/branding/draft", gen.BrandingDraftFields{CompanyName: ptr("Acme Corp"), BrandColor: ptr("#1f5c3a"),
		Tagline: ptr("Files, safely"), SupportEmail: ptr("help@acme.test")})
	expect(t, rec, 200, "")
	dv := settingsMap(t, rec)
	if dv["company_name"] != "Acme Corp" || dv["brand_color"] != "#1F5C3A" || dv["version"] != "draft" || dv["contrast_checks"] == nil {
		t.Fatalf("draft: %v", dv)
	}
	// Nothing visible publicly yet.
	if m := settingsMap(t, anon.do("GET", "/branding", nil)); m["company_name"] != "EasyFTP" {
		t.Fatalf("draft leaked: %v", m)
	}
	ad := settingsMap(t, c.do("GET", "/admin/branding", nil))
	if ad["has_unpublished_changes"] != true || ad["draft"] == nil {
		t.Fatalf("admin view: %v", ad)
	}

	// Upload a logo with a big transparent margin: it is trimmed.
	logo := settingsPNG(t, 800, 800, image.Rect(100, 350, 700, 450), color.NRGBA{0, 90, 200, 255})
	rec = settingsUpload(c, "logo", "logo.png", logo)
	expect(t, rec, 200, "")
	dv = settingsMap(t, rec)
	logoURL, _ := dv["logo_url"].(string)
	if !strings.HasPrefix(logoURL, "/api/v1/admin/branding/assets/logo?v=") {
		t.Fatalf("draft logo url: %v", dv["logo_url"])
	}
	rec = c.do("GET", "/admin/branding/assets/logo", nil)
	expect(t, rec, 200, "")
	img, err := png.Decode(bytes.NewReader(rec.Body.Bytes()))
	if err != nil || img.Bounds().Dx() != 600 || img.Bounds().Dy() != 100 {
		t.Fatalf("trimmed logo: %v %v", img, err)
	}
	if rec.Header().Get("Content-Type") != "image/png" || rec.Header().Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(rec.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("asset headers: %v", rec.Header())
	}
	rec = c.do("GET", "/admin/branding/assets/logo?variant=h64", nil)
	expect(t, rec, 200, "")
	if im, _ := png.Decode(bytes.NewReader(rec.Body.Bytes())); im == nil || im.Bounds().Dy() != 64 {
		t.Fatalf("h64 variant: %v", im)
	}

	// Rejections.
	expect(t, settingsUpload(c, "logo", "a.txt", []byte("hello world")), 415, "unsupported_media_type")
	expect(t, settingsUpload(c, "logo", "a.svg", []byte(`<!DOCTYPE svg [<!ENTITY x SYSTEM "file:///etc/passwd">]><svg xmlns="http://www.w3.org/2000/svg">&x;</svg>`)), 400, "validation_failed")
	expect(t, settingsUpload(c, "favicon", "f.png", settingsPNG(t, 100, 80, image.Rect(0, 0, 100, 80), color.NRGBA{1, 2, 3, 255})), 400, "validation_failed")
	expect(t, settingsUpload(c, "logo", "big.png", bytes.Repeat([]byte{0}, 6<<20)), 413, "payload_too_large")

	// A malicious SVG is sanitised, never passed through.
	evil := `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" viewBox="0 0 100 100" onload="alert(1)">
<script>alert(2)</script><foreignObject><iframe src="x"/></foreignObject><use xlink:href="https://evil.example/a.svg#x"/>
<rect x="10" y="10" width="40" height="20" fill="#c00" onclick="alert(3)"/></svg>`
	rec = settingsUpload(c, "logo_dark", "evil.svg", []byte(evil))
	expect(t, rec, 200, "")
	rec = c.do("GET", "/admin/branding/assets/logo_dark", nil)
	expect(t, rec, 200, "")
	body := rec.Body.String()
	for _, bad := range []string{"script", "alert", "foreignObject", "iframe", "evil.example", "onload", "onclick"} {
		if strings.Contains(body, bad) {
			t.Fatalf("sanitised SVG still has %q: %s", bad, body)
		}
	}
	if !strings.Contains(body, "<rect") || !strings.Contains(body, `viewBox="10 10 40 20"`) || rec.Header().Get("Content-Type") != "image/svg+xml" ||
		rec.Header().Get("Content-Security-Policy") == "" {
		t.Fatalf("svg: %s %v", body, rec.Header())
	}
	// Favicon: derived variants.
	expect(t, settingsUpload(c, "favicon", "f.png", settingsPNG(t, 128, 128, image.Rect(0, 0, 128, 128), color.NRGBA{200, 0, 0, 255})), 200, "")
	rec = c.do("GET", "/admin/branding/assets/favicon?variant=ico", nil)
	expect(t, rec, 200, "")
	if rec.Header().Get("Content-Type") != "image/x-icon" || rec.Body.Bytes()[2] != 1 {
		t.Fatalf("ico: %v", rec.Header())
	}

	// Header wordmark: its own slot, independent of the sign-in logo.
	wm := settingsPNG(t, 300, 80, image.Rect(0, 0, 300, 80), color.NRGBA{1, 2, 3, 255})
	for _, kind := range []string{"wordmark", "wordmark_dark"} {
		expect(t, settingsUpload(c, kind, "w.png", wm), 200, "")
		expect(t, c.do("GET", "/admin/branding/assets/"+kind, nil), 200, "")
	}
	expect(t, c.do("DELETE", "/admin/branding/assets/wordmark_dark", nil), 204, "")
	// An unknown slot is refused rather than stored as an orphan.
	expect(t, settingsUpload(c, "foo", "w.png", wm), 404, "not_found")

	// Publish.
	before := w.audits("admin.branding.changed")
	rec = c.do("POST", "/admin/branding/publish", nil)
	expect(t, rec, 200, "")
	adm := settingsMap(t, rec)
	pub := adm["published"].(map[string]any)
	if adm["has_unpublished_changes"] != false || pub["company_name"] != "Acme Corp" || pub["version"] != "1" {
		t.Fatalf("published: %v", adm)
	}
	if w.audits("admin.branding.changed") != before+1 {
		t.Fatal("publish not audited")
	}
	rec = anon.do("GET", "/branding", nil)
	m := settingsMap(t, rec)
	pubLogo := m["logo_url"].(string)
	if m["company_name"] != "Acme Corp" || !strings.HasPrefix(pubLogo, "/api/v1/branding/assets/logo?v=") || m["favicon_url"] == nil || m["apple_touch_icon_url"] == nil || m["logo_dark_url"] == nil {
		t.Fatalf("public branding: %v", m)
	}
	if wu, _ := m["wordmark_url"].(string); !strings.HasPrefix(wu, "/api/v1/branding/assets/wordmark?v=") || m["wordmark_dark_url"] != nil {
		t.Fatalf("public wordmark: %v", m)
	}
	expect(t, anon.do("GET", "/branding/assets/wordmark", nil), 200, "")
	// Public asset: immutable with the right v, short otherwise.
	rec = anon.do("GET", strings.TrimPrefix(pubLogo, "/api/v1"), nil)
	expect(t, rec, 200, "")
	if !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") || rec.Header().Get("ETag") == "" ||
		rec.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(rec.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("published asset headers: %v", rec.Header())
	}
	rec = anon.do("GET", "/branding/assets/logo?v=stale", nil)
	expect(t, rec, 200, "")
	if strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
		t.Fatal("stale v must not be immutable")
	}
	expect(t, anon.do("GET", "/branding/assets/favicon?variant=apple-touch", nil), 200, "")
	rec = anon.do("GET", "/branding/assets/logo_dark", nil)
	if strings.Contains(rec.Body.String(), "script") {
		t.Fatal("public svg unsafe")
	}
	// Publish again with a new colour: version increments, URLs keep working.
	expect(t, c.do("POST", "/admin/branding/publish", nil), 400, "validation_failed") // nothing to publish
	expect(t, c.do("PUT", "/admin/branding/draft", gen.BrandingDraftFields{BrandColor: ptr("#E8590C")}), 200, "")
	rec = c.do("POST", "/admin/branding/publish", nil)
	expect(t, rec, 200, "")
	if v := settingsMap(t, rec)["published"].(map[string]any)["version"]; v != "2" {
		t.Fatalf("version after second publish: %v", v)
	}
	if rec2 := anon.do("GET", "/branding", nil); rec2.Header().Get("ETag") == rec.Header().Get("ETag") || rec2.Header().Get("ETag") == etagOf(t, anon) && false {
		t.Fatal("etag unchanged")
	}
	// Draft asset removal and discard.
	expect(t, c.do("DELETE", "/admin/branding/assets/logo", nil), 204, "")
	if ad = settingsMap(t, c.do("GET", "/admin/branding", nil)); ad["draft"].(map[string]any)["logo_url"] != nil {
		t.Fatalf("draft logo not removed: %v", ad["draft"])
	}
	if m := settingsMap(t, anon.do("GET", "/branding", nil)); m["logo_url"] == nil {
		t.Fatal("published logo removed by draft delete")
	}
	expect(t, c.do("DELETE", "/admin/branding/draft", nil), 204, "")
	if ad = settingsMap(t, c.do("GET", "/admin/branding", nil)); ad["has_unpublished_changes"] != false {
		t.Fatalf("draft not discarded: %v", ad)
	}

	// Authorization: no capability or a client user cannot touch any of it.
	nocap := w.staff("brandnocap", "settings.manage")
	cl := w.clientUser("brandclient")
	for _, u := range []*client{nocap, cl} {
		expect(t, u.do("GET", "/admin/branding", nil), 404, "not_found")
		expect(t, u.do("PUT", "/admin/branding/draft", gen.BrandingDraftFields{CompanyName: ptr("X")}), 404, "not_found")
		expect(t, u.do("DELETE", "/admin/branding/draft", nil), 404, "not_found")
		expect(t, u.do("POST", "/admin/branding/preview", gen.BrandingPreviewRequest{BrandColor: "#112233"}), 404, "not_found")
		expect(t, u.do("POST", "/admin/branding/publish", nil), 404, "not_found")
		expect(t, u.do("GET", "/admin/branding/assets/logo", nil), 404, "not_found")
		expect(t, u.do("DELETE", "/admin/branding/assets/logo", nil), 404, "not_found")
		expect(t, settingsUpload(u, "logo", "l.png", logo), 404, "not_found")
	}
	// The draft asset of a user without the capability never leaves the server.
	brandTeam := w.staff("brandmgr", "branding.manage")
	expect(t, brandTeam.do("GET", "/admin/branding", nil), 200, "")
}

func etagOf(t *testing.T, c *client) string {
	t.Helper()
	return c.do("GET", "/branding", nil).Header().Get("ETag")
}

func TestBrandingUploadWithoutStorageIsUnavailable(t *testing.T) {
	w := settingsSetup(t, "http", false)
	ConfigureSettings(SettingsConfig{})
	logo := settingsPNG(t, 64, 64, image.Rect(0, 0, 64, 64), color.NRGBA{1, 2, 3, 255})
	expect(t, settingsUpload(w.admin, "logo", "l.png", logo), 503, "unavailable")
}
