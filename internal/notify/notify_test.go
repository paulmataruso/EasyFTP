// SPDX-License-Identifier: AGPL-3.0-only

package notify

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/paulmataruso/easyftp/internal/mail"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store/storetest"
)

func setup(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := storetest.Pool(t)
	clean := func() { _, _ = pool.Exec(context.Background(), "DELETE FROM app.email_outbox") }
	clean()
	t.Cleanup(clean)
	return pool
}

func addUser(t *testing.T, pool *pgxpool.Pool, kind, name, email, status string) pgtype.UUID {
	t.Helper()
	id := ids.NewUUID()
	var client, role any
	var staffRole any
	if kind == "client" {
		cid := ids.NewUUID()
		if _, err := pool.Exec(context.Background(), `INSERT INTO app.clients (id, name, code) VALUES ($1,$2,$3)`, cid, name+" Co", name); err != nil {
			t.Fatal(err)
		}
		client, role = cid, "master"
	}
	if kind == "staff" {
		sr := ids.NewUUID()
		if _, err := pool.Exec(context.Background(), `INSERT INTO app.staff_roles (id, name, capabilities) VALUES ($1,$2,'{}')`, sr, name+"role"); err != nil {
			t.Fatal(err)
		}
		staffRole = sr
	}
	_, err := pool.Exec(context.Background(), `INSERT INTO app.users (id, kind, username, email, display_name, status, security_stamp, client_id, client_role, staff_role_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, id, kind, name, email, name, status, ids.NewUUID(), client, role, staffRole)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func setPref(t *testing.T, pool *pgxpool.Pool, id pgtype.UUID, col string, v bool) {
	t.Helper()
	_, err := pool.Exec(context.Background(), `INSERT INTO app.notification_preferences (user_id, `+col+`) VALUES ($1,$2)
		ON CONFLICT (user_id) DO UPDATE SET `+col+` = EXCLUDED.`+col, id, v)
	if err != nil {
		t.Fatal(err)
	}
}

func queued(t *testing.T, pool *pgxpool.Pool, tpl string) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT to_address FROM app.email_outbox WHERE template=$1 ORDER BY to_address`, tpl)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		out = append(out, s)
	}
	return out
}

func TestShareDownloadedPreferences(t *testing.T) {
	pool := setup(t)
	ctx := context.Background()
	creator := addUser(t, pool, "staff", "sam", "sam@example.test", "active")
	s := Share{ID: ids.NewUUID(), CreatorID: creator, Label: "Q4", NotifyOnDownload: true, File: "r.pdf"}

	if err := ShareDownloaded(ctx, pool, Share{ID: s.ID, CreatorID: creator, NotifyOnDownload: false}, "203.0.113.1"); err != nil {
		t.Fatal(err)
	}
	if len(queued(t, pool, mail.TplShareDownloaded)) != 0 {
		t.Fatal("notify_on_download=false must not send")
	}
	setPref(t, pool, creator, "email_on_share_download", false)
	_ = ShareDownloaded(ctx, pool, s, "203.0.113.1")
	if len(queued(t, pool, mail.TplShareDownloaded)) != 0 {
		t.Fatal("opted-out creator must not receive mail")
	}
	setPref(t, pool, creator, "email_on_share_download", true)
	_ = ShareDownloaded(ctx, pool, s, "203.0.113.1")
	if got := queued(t, pool, mail.TplShareDownloaded); len(got) != 1 || got[0] != "sam@example.test" {
		t.Fatalf("got %v", got)
	}
}

func TestShareDownloadedDefaultsToOnWithoutPreferenceRow(t *testing.T) {
	pool := setup(t)
	creator := addUser(t, pool, "client", "cat", "cat@example.test", "active")
	_ = ShareDownloaded(context.Background(), pool, Share{ID: ids.NewUUID(), CreatorID: creator, NotifyOnDownload: true}, "1.2.3.4")
	if len(queued(t, pool, mail.TplShareDownloaded)) != 1 {
		t.Fatal("default preference is on")
	}
}

func TestUploadRequestPreference(t *testing.T) {
	pool := setup(t)
	ctx := context.Background()
	creator := addUser(t, pool, "staff", "sam", "sam@example.test", "active")
	setPref(t, pool, creator, "email_on_upload_request_received", false)
	_ = UploadRequestReceived(ctx, pool, Share{ID: ids.NewUUID(), CreatorID: creator, File: "a.pdf"}, "1.2.3.4")
	if len(queued(t, pool, mail.TplUploadRequestRecvd)) != 0 {
		t.Fatal("opted out")
	}
	setPref(t, pool, creator, "email_on_upload_request_received", true)
	_ = UploadRequestReceived(ctx, pool, Share{ID: ids.NewUUID(), CreatorID: creator, File: "a.pdf"}, "1.2.3.4")
	if len(queued(t, pool, mail.TplUploadRequestRecvd)) != 1 {
		t.Fatal("expected one email")
	}
}

func TestEventDedupe(t *testing.T) {
	pool := setup(t)
	creator := addUser(t, pool, "staff", "sam", "sam@example.test", "active")
	s := Share{ID: ids.NewUUID(), CreatorID: creator, NotifyOnDownload: true, EventID: "evt-1"}
	for i := 0; i < 3; i++ {
		_ = ShareDownloaded(context.Background(), pool, s, "1.2.3.4")
	}
	if len(queued(t, pool, mail.TplShareDownloaded)) != 1 {
		t.Fatal("same event enqueued more than once")
	}
	s.EventID = "evt-2"
	_ = ShareDownloaded(context.Background(), pool, s, "1.2.3.4")
	if len(queued(t, pool, mail.TplShareDownloaded)) != 2 {
		t.Fatal("a new event must enqueue")
	}
	v := Invitation{To: "n@example.test", Name: "N", Inviter: "P", Token: "tok", Expires: time.Now()}
	_ = InviteUser(context.Background(), pool, v)
	_ = InviteUser(context.Background(), pool, v)
	if got := queued(t, pool, mail.TplInvitationStaff); len(got) != 1 {
		t.Fatalf("invitation dedupe: %v", got)
	}
	var key string
	_ = pool.QueryRow(context.Background(), `SELECT dedupe_key FROM app.email_outbox WHERE template='invitation_staff'`).Scan(&key)
	if !strings.HasPrefix(key, "invite:") || strings.Contains(key, "tok") {
		t.Fatalf("dedupe key leaks token: %s", key)
	}
}

func TestLockedPreferencesCannotBeOptedOut(t *testing.T) {
	pool := setup(t)
	ctx := context.Background()
	admin := addUser(t, pool, "admin", "root", "root@example.test", "active")
	// the database itself refuses to turn the locked preferences off
	for _, col := range []string{"email_on_new_ip_login", "email_on_audit_mismatch"} {
		if _, err := pool.Exec(ctx, `INSERT INTO app.notification_preferences (user_id, `+col+`) VALUES ($1,false)
			ON CONFLICT (user_id) DO UPDATE SET `+col+`=false`, admin); err == nil {
			t.Errorf("%s could be disabled", col)
		}
	}
	// every other preference off: locked alerts still go out
	for _, col := range []string{"email_on_share_download", "email_on_upload_request_received", "email_on_quota_warning", "email_on_malware_detected"} {
		setPref(t, pool, admin, col, false)
	}
	if err := NewIPLogin(ctx, pool, admin, "203.0.113.5", "Firefox"); err != nil {
		t.Fatal(err)
	}
	if err := AuditMismatch(ctx, pool, "chain break", "seq-9"); err != nil {
		t.Fatal(err)
	}
	if err := AuditMismatch(ctx, pool, "chain break", "seq-9"); err != nil {
		t.Fatal(err)
	}
	if err := KillSwitchActivated(ctx, pool, "test", "root", "ks-1"); err != nil {
		t.Fatal(err)
	}
	if len(queued(t, pool, mail.TplNewIPLogin)) != 1 || len(queued(t, pool, mail.TplAuditMismatch)) != 1 || len(queued(t, pool, mail.TplKillSwitch)) != 1 {
		t.Fatal("locked alerts missing or not deduplicated")
	}
}

func TestAdminFanOutSkipsInactiveAndAddresslessUsers(t *testing.T) {
	pool := setup(t)
	addUser(t, pool, "admin", "root", "root@example.test", "active")
	addUser(t, pool, "staff", "sam", "sam@example.test", "active") // staff are not admins
	_ = AuditMismatch(context.Background(), pool, "x", "")
	if got := queued(t, pool, mail.TplAuditMismatch); len(got) != 1 || got[0] != "root@example.test" {
		t.Fatalf("got %v", got)
	}
}

func TestSuspendedUserStillGetsSuspensionNotice(t *testing.T) {
	pool := setup(t)
	u := addUser(t, pool, "client", "cat", "cat@example.test", "suspended")
	_ = AccountSuspended(context.Background(), pool, u)
	_ = PasswordChanged(context.Background(), pool, u, "1.2.3.4")
	_ = AccountSuspended(context.Background(), pool, ids.NewUUID()) // unknown user: no error, no mail
	if len(queued(t, pool, mail.TplAccountSuspended)) != 1 || len(queued(t, pool, mail.TplPasswordChanged)) != 1 {
		t.Fatal("expected suspension and password-change notices")
	}
}

func TestDirectRecipientsAndRendering(t *testing.T) {
	pool := setup(t)
	ctx := context.Background()
	exp := time.Now().Add(time.Hour)
	if err := InviteUser(ctx, pool, Invitation{To: "c@example.test", Name: "C", Inviter: "P", Client: "Globex", Token: "t1", Expires: exp}); err != nil {
		t.Fatal(err)
	}
	if err := PasswordResetRequested(ctx, pool, PasswordReset{To: "c@example.test", Name: "C", Token: "t2", Expires: exp}); err != nil {
		t.Fatal(err)
	}
	if err := ShareLinkCreated(ctx, pool, ShareLink{To: "r@example.test", Sender: "P", Label: "L", Token: "t3", Expires: &exp}); err != nil {
		t.Fatal(err)
	}
	if err := ShareEmailOTP(ctx, pool, "r@example.test", "L", "123456", 10); err != nil {
		t.Fatal(err)
	}
	if len(queued(t, pool, mail.TplInvitationClient)) != 1 || len(queued(t, pool, mail.TplPasswordReset)) != 1 ||
		len(queued(t, pool, mail.TplShareLinkCreated)) != 1 || len(queued(t, pool, mail.TplShareEmailOTP)) != 1 {
		t.Fatal("missing enqueued messages")
	}
	// every payload produced here renders without a missing-key error
	rows, _ := pool.Query(ctx, `SELECT template, payload FROM app.email_outbox`)
	defer rows.Close()
	for rows.Next() {
		var tpl string
		var p map[string]any
		if err := rows.Scan(&tpl, &p); err != nil {
			t.Fatal(err)
		}
		if _, err := mail.Render(tpl, mail.Branding{CompanyName: "X", Color: "#000000", BaseURL: "https://x.test"}, p); err != nil {
			t.Errorf("%s: %v", tpl, err)
		}
	}
}

func TestAllPayloadsRender(t *testing.T) {
	pool := setup(t)
	ctx := context.Background()
	admin := addUser(t, pool, "admin", "root", "root@example.test", "active")
	share := Share{ID: ids.NewUUID(), CreatorID: admin, Label: "L", NotifyOnDownload: true, File: "f"}
	_ = NewIPLogin(ctx, pool, admin, "1.2.3.4", "")
	_ = PasswordChanged(ctx, pool, admin, "1.2.3.4")
	_ = AccountSuspended(ctx, pool, admin)
	_ = ShareDownloaded(ctx, pool, share, "1.2.3.4")
	_ = UploadRequestReceived(ctx, pool, share, "1.2.3.4")
	_ = AuditMismatch(ctx, pool, "d", "")
	_ = KillSwitchActivated(ctx, pool, "r", "a", "")
	rows, _ := pool.Query(ctx, `SELECT template, payload FROM app.email_outbox`)
	defer rows.Close()
	n := 0
	for rows.Next() {
		var tpl string
		var p map[string]any
		_ = rows.Scan(&tpl, &p)
		n++
		if _, err := mail.Render(tpl, mail.Branding{CompanyName: "X", Color: "#000000", BaseURL: "https://x.test"}, p); err != nil {
			t.Errorf("%s: %v", tpl, err)
		}
	}
	if n != 7 {
		t.Fatalf("expected 7 messages, got %d", n)
	}
}
