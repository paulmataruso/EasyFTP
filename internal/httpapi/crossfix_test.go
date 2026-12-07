// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"testing"
	"time"
)

func xfixOutbox(u *usersEnvT, tpl, to string) int {
	u.t.Helper()
	return u.count(`SELECT count(*) FROM app.email_outbox WHERE template=$1 AND to_address=$2`, tpl, to)
}

func TestXfixSuspendMailNewIPAndProtocols(t *testing.T) {
	u := usersSetup(t)
	a := u.seedClient("Alpha Corp", "alpha", "sftp", "ftp")
	andy := u.seedClientUser(a, "andy", "member")
	u.seedClientUser(a, "amy", "master")

	// New-IP alert: not on the first login, not from a known IP, once from a new one.
	login := func(ip string) {
		c := u.env.client()
		c.ip = ip
		expect(t, c.login("andy", strongPW), 200, "")
	}
	login("198.51.100.1")
	login("198.51.100.1")
	if n := xfixOutbox(u, "new_ip_login", "andy@client.test"); n != 0 {
		t.Fatalf("alert for first or known IP: %d", n)
	}
	login("198.51.100.2")
	if n := xfixOutbox(u, "new_ip_login", "andy@client.test"); n != 1 {
		t.Fatalf("no alert for a new IP: %d", n)
	}
	// An IP last seen over 90 days ago counts as new again.
	if _, err := u.pool.Exec(context.Background(), `UPDATE app.sessions SET created_at = now() - interval '100 days' WHERE ip = '198.51.100.1'::inet`); err != nil {
		t.Fatal(err)
	}
	login("198.51.100.1")
	if n := xfixOutbox(u, "new_ip_login", "andy@client.test"); n != 2 {
		t.Fatalf("no alert for an IP unseen for 90 days: %d", n)
	}
	// The security setting turns the alert off for everyone.
	if _, err := u.pool.Exec(context.Background(), `INSERT INTO app.settings (section, value, version, updated_at) VALUES ('security', '{"notify_on_new_ip_login": false}', 1, now())
		ON CONFLICT (section) DO UPDATE SET value = app.settings.value || '{"notify_on_new_ip_login": false}'`); err != nil {
		t.Fatal(err)
	}
	login("198.51.100.3")
	if n := xfixOutbox(u, "new_ip_login", "andy@client.test"); n != 2 {
		t.Fatalf("alert sent although the setting is off: %d", n)
	}

	// Protocols that are globally disabled are refused (ftp is off by default).
	expect(t, u.admin.do("PUT", "/admin/users/"+andy+"/protocols", map[string]any{"allowed_protocols": []string{"ftp"}}), 400, "validation_failed")
	expect(t, u.admin.do("PUT", "/admin/users/"+andy+"/protocols", map[string]any{"allowed_protocols": []string{"sftp"}}), 200, "")
	amy := u.login("amy")
	expect(t, amy.do("PUT", "/team/members/"+andy+"/protocols", map[string]any{"allowed_protocols": []string{"ftp"}}), 400, "validation_failed")

	// Suspension and deactivation send the account-suspended mail in the transaction.
	expect(t, u.admin.do("POST", "/admin/users/"+andy+"/suspend", map[string]any{}), 200, "")
	if n := xfixOutbox(u, "account_suspended", "andy@client.test"); n != 1 {
		t.Fatalf("suspend mail: %d", n)
	}
	expect(t, u.admin.do("POST", "/admin/users/"+andy+"/reactivate", nil), 200, "")
	expect(t, amy.do("POST", "/team/members/"+andy+"/suspend", map[string]any{}), 200, "")
	if n := xfixOutbox(u, "account_suspended", "andy@client.test"); n != 2 {
		t.Fatalf("team suspend mail: %d", n)
	}
	expect(t, u.admin.do("POST", "/admin/users/"+andy+"/reactivate", nil), 200, "")
	expect(t, u.admin.do("POST", "/admin/users/"+andy+"/deactivate", nil), 200, "")
	if n := xfixOutbox(u, "account_suspended", "andy@client.test"); n != 3 {
		t.Fatalf("deactivate mail: %d", n)
	}
	// Suspending the client mails each of its (active) users.
	expect(t, u.admin.do("POST", "/admin/clients/"+a+"/suspend", map[string]any{}), 200, "")
	if n := xfixOutbox(u, "account_suspended", "amy@client.test"); n != 1 {
		t.Fatalf("client suspend mail: %d", n)
	}
}

func TestXfixSecuritySettingsApplyAtRuntime(t *testing.T) {
	u := usersSetup(t)
	core := u.app.API.core
	if core.policy().MinLength != 12 {
		t.Fatalf("default min length %d", core.policy().MinLength)
	}
	doc := func(name string) map[string]any {
		rec := u.admin.do("GET", "/admin/settings/"+name, nil)
		expect(t, rec, 200, "")
		return usersDecode[map[string]any](t, rec)
	}
	sec := doc("security")
	sec["password_min_length"] = 8 // below the documented floor
	expect(t, u.admin.do("PUT", "/admin/settings/security", sec), 400, "validation_failed")
	sec = doc("security")
	sec["password_min_length"] = 20
	sec["lockout"] = map[string]any{"threshold": 3, "duration_minutes": 30, "window_minutes": 20}
	expect(t, u.admin.do("PUT", "/admin/settings/security", sec), 200, "")
	if core.policy().MinLength != 20 {
		t.Fatalf("min length not applied: %d", core.policy().MinLength)
	}
	tc := core.auth.Throttle.Config()
	if tc.IPUser.LockAt != 3 || tc.IPUser.LockFor != 30*time.Minute || tc.Lookback != 20*time.Minute {
		t.Fatalf("throttle not applied: %+v", tc)
	}
	ss := doc("session")
	ss["admin_idle_minutes"], ss["admin_absolute_hours"], ss["client_idle_hours"], ss["client_absolute_days"] = 20, 4, 2, 3
	expect(t, u.admin.do("PUT", "/admin/settings/session", ss), 200, "")
	sc := core.sessions.Config()
	if sc.AdminIdle != 20*time.Minute || sc.AdminAbsolute != 4*time.Hour || sc.ClientIdle != 2*time.Hour || sc.ClientAbsolute != 72*time.Hour {
		t.Fatalf("session lifetimes not applied: %+v", sc)
	}
}
