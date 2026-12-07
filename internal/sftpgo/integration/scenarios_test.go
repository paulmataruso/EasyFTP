// SPDX-License-Identifier: AGPL-3.0-only

package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func (w *world) onDisk(project, rel string) bool {
	_, err := os.Stat(filepath.Join(w.dataDir, "projects", w.keys[project], "files", rel))
	return err == nil
}

func (w *world) local(name, content string) string {
	p := filepath.Join(w.t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		w.t.Fatal(err)
	}
	return p
}

func (w *world) testSFTP(t *testing.T) {
	out, err := w.sftp("alice", pw, "ls /")
	if err != nil {
		t.Fatalf("login failed: %v\n%s", err, out)
	}
	if !strings.Contains(out, "Alpha") || !strings.Contains(out, "Beta") {
		t.Fatalf("granted projects missing from the view:\n%s", out)
	}
	if strings.Contains(out, "Gamma") {
		t.Fatalf("ungranted project visible:\n%s", out)
	}
	if out, _ := w.sftp("alice", pw, "ls /Gamma"); strings.Contains(out, "hello-gamma") {
		t.Fatalf("ungranted project readable:\n%s", out)
	}
	dst := filepath.Join(t.TempDir(), "got.txt")
	if out, _ := w.sftp("alice", pw, "get /Alpha/hello-alpha.txt "+dst); !fileHas(dst, "hi Alpha") {
		t.Fatalf("read-only project download failed:\n%s", out)
	}
	up := w.local("up.txt", "x")
	out, _ = w.sftp("alice", pw, "put "+up+" /Alpha/up.txt")
	if w.onDisk("Alpha", "up.txt") || !strings.Contains(strings.ToLower(out), "denied") {
		t.Fatalf("read-only project accepted an upload (on disk=%v):\n%s", w.onDisk("Alpha", "up.txt"), out)
	}
	if out, _ := w.sftp("alice", pw, "rm /Alpha/hello-alpha.txt"); !w.onDisk("Alpha", "hello-alpha.txt") {
		t.Fatalf("read-only project allowed a delete:\n%s", out)
	}
	if out, err := w.sftp("alice", pw, "put "+up+" /Beta/up.txt"); !w.onDisk("Beta", "up.txt") {
		t.Fatalf("contributor upload failed: %v\n%s", err, out)
	}
	// A folder rule that removes every permission: SFTPGo accepted an empty
	// permission list on a subdirectory and enforces it.
	out, _ = w.sftp("alice", pw, "ls /Beta/Private")
	if strings.Contains(out, "secret.txt") || !strings.Contains(strings.ToLower(out), "denied") {
		t.Fatalf("empty-permission subdirectory is not denied:\n%s", out)
	}
	got := filepath.Join(t.TempDir(), "s")
	if out, _ := w.sftp("alice", pw, "get /Beta/Private/secret.txt "+got); fileHas(got, "s") {
		t.Fatalf("download from the empty-permission subdirectory succeeded:\n%s", out)
	}
	_ = os.Remove(filepath.Join(w.dataDir, "projects", w.keys["Beta"], "files", "up.txt"))
}

func fileHas(p, s string) bool {
	b, err := os.ReadFile(p)
	return err == nil && strings.Contains(string(b), s)
}

func (w *world) testWebDAV(t *testing.T) {
	code, body := w.dav("PROPFIND", "/", "alice", pw, "", map[string]string{"Depth": "1"})
	if code != 207 || !strings.Contains(body, "Alpha") || !strings.Contains(body, "Beta") || strings.Contains(body, "Gamma") {
		t.Fatalf("webdav view wrong: %d\n%s", code, body)
	}
	if code, _ := w.dav("PUT", "/Alpha/dav.txt", "alice", pw, "x", nil); code < 400 || w.onDisk("Alpha", "dav.txt") {
		t.Fatalf("read-only project accepted a WebDAV upload: %d", code)
	}
	if code, _ := w.dav("PUT", "/Beta/dav.txt", "alice", pw, "x", nil); code >= 300 || !w.onDisk("Beta", "dav.txt") {
		t.Fatalf("contributor WebDAV upload failed: %d", code)
	}
	_ = os.Remove(filepath.Join(w.dataDir, "projects", w.keys["Beta"], "files", "dav.txt"))
	if code, body := w.dav("PROPFIND", "/Beta/Private/", "alice", pw, "", map[string]string{"Depth": "1"}); strings.Contains(body, "secret.txt") {
		t.Fatalf("WebDAV listed the empty-permission subdirectory: %d\n%s", code, body)
	}
	if code, _ := w.dav("GET", "/Beta/Private/secret.txt", "alice", pw, "", nil); code < 400 {
		t.Fatalf("WebDAV downloaded from the empty-permission subdirectory: %d", code)
	}
}

func (w *world) testFTPS(t *testing.T) {
	// SFTPGo validates a user it already holds from its local cache (no hook
	// call) for external_auth_cache_time; drop it so this login reaches the hook.
	_ = w.sg.DeleteUser(context.Background(), "alice")
	out, err := w.ftps("alice", pw, w.ftpURL("/"), "-l")
	if err != nil || !strings.Contains(out, "Alpha") || !strings.Contains(out, "Beta") || strings.Contains(out, "Gamma") {
		t.Fatalf("ftps view wrong: %v\n%s", err, out)
	}
	if out, err := w.ftps("alice", pw, "-T", w.local("f.txt", "x"), w.ftpURL("/Alpha/f.txt")); err == nil || w.onDisk("Alpha", "f.txt") {
		t.Fatalf("read-only project accepted an FTPS upload:\n%s", out)
	}
	if out, err := w.ftps("alice", pw, "-T", w.local("f.txt", "x"), w.ftpURL("/Beta/f.txt")); err != nil || !w.onDisk("Beta", "f.txt") {
		t.Fatalf("contributor FTPS upload failed: %v\n%s", err, out)
	}
	_ = os.Remove(filepath.Join(w.dataDir, "projects", w.keys["Beta"], "files", "f.txt"))
	if _, err := w.ftps("alice", "wrong-password", w.ftpURL("/"), "-l"); err == nil {
		t.Fatal("ftps accepted a wrong password")
	}
}

func (w *world) testDenials(t *testing.T) {
	if out, err := w.sftp("alice", "wrong-password-1", "ls /"); err == nil && strings.Contains(out, "Alpha") {
		t.Fatalf("sftp accepted a wrong password:\n%s", out)
	}
	if out, err := w.sftp("nobody", pw, "ls /"); err == nil && strings.Contains(out, "Alpha") {
		t.Fatalf("sftp accepted an unknown user:\n%s", out)
	}
	if code, _ := w.dav("PROPFIND", "/", "alice", "wrong-password-1", "", nil); code != 401 {
		t.Fatalf("webdav wrong password: %d", code)
	}
	if code, _ := w.dav("PROPFIND", "/", "", "", "", nil); code != 401 {
		t.Fatalf("webdav anonymous: %d", code)
	}

	// Hook contract on the wire: secret required, success carries the cache
	// time, every failure is non-200 with an empty user.
	post := func(secret, body string) (int, string) {
		req, _ := http.NewRequest("POST", fmt.Sprintf("http://127.0.0.1:%d/internal/sftpgo/auth", portHook), strings.NewReader(body))
		if secret != "" {
			req.Header.Set("X-EasyFTP-Hook-Secret", secret)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var b strings.Builder
		buf := make([]byte, 4096)
		for {
			n, err := resp.Body.Read(buf)
			b.Write(buf[:n])
			if err != nil {
				break
			}
		}
		return resp.StatusCode, b.String()
	}
	good := fmt.Sprintf(`{"username":"alice","password":%q,"ip":"127.0.0.1","protocol":"SSH"}`, pw)
	if c, _ := post("", good); c != 401 {
		t.Fatalf("hook without secret: %d", c)
	}
	c, body := post(hookSecret, good)
	var u struct {
		Username string `json:"username"`
		Filters  struct {
			Cache int `json:"external_auth_cache_time"`
		} `json:"filters"`
	}
	if c != 200 || json.Unmarshal([]byte(body), &u) != nil || u.Username != "alice" || u.Filters.Cache != 300 {
		t.Fatalf("hook success shape: %d %s", c, body)
	}
	for _, b := range []string{
		`{"username":"alice","password":"nope","ip":"127.0.0.1","protocol":"SSH"}`,
		fmt.Sprintf(`{"username":"alice","password":%q,"ip":"127.0.0.1","protocol":"HTTP"}`, pw),
		fmt.Sprintf(`{"username":"alice","password":%q,"ip":"127.0.0.1","protocol":"FTP"}`, "")} {
		if c, body := post(hookSecret, b); c == 200 || !strings.Contains(body, `"username":""`) {
			t.Fatalf("hook failure shape: %d %s", c, body)
		}
	}
}

func (w *world) count(q string, args ...any) int {
	var n int
	if err := w.pool.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

func (w *world) testAudit(t *testing.T) {
	for _, src := range []string{"sftp", "webdav", "ftps"} {
		if w.count(`SELECT count(*) FROM audit.events WHERE event_type='auth.login.succeeded' AND source=$1 AND actor_username='alice'`, src) == 0 {
			t.Errorf("no auth.login.succeeded audit event for channel %s", src)
		}
	}
	if w.count(`SELECT count(*) FROM audit.events WHERE event_type='auth.login.failed' AND failure_reason='bad_password'`) == 0 {
		t.Error("no auth.login.failed audit event for a wrong password")
	}
	if w.count(`SELECT count(*) FROM audit.events WHERE event_type='auth.login.failed' AND failure_reason='unknown_user'`) == 0 {
		t.Error("no auth.login.failed audit event for an unknown user")
	}
}

func (w *world) testPermissionChange(t *testing.T) {
	ctx := context.Background()
	up := w.local("pc.txt", "x")
	if _, err := w.sftp("alice", pw, "put "+up+" /Beta/pc1.txt"); err != nil || !w.onDisk("Beta", "pc1.txt") {
		t.Fatal("precondition: contributor upload failed")
	}
	done, stop := w.hold("alice", pw)
	defer stop()
	w.exec(ctx, `UPDATE app.project_grants SET profile='read_only' WHERE project_id=$1`, w.proj["Beta"])
	w.prop.ProjectChanged(w.proj["Beta"])
	d := w.propagated("alice", suspendBnd)
	select {
	case err := <-done:
		_ = err // the session ending is the signal; its exit status is not
	case <-time.After(suspendBnd):
		t.Fatal("live session survived a permission change")
	}
	t.Logf("permission change propagated in %s", d.Round(time.Millisecond))
	out, _ := w.sftp("alice", pw, "put "+up+" /Beta/pc2.txt")
	if w.onDisk("Beta", "pc2.txt") {
		t.Fatalf("stale write permission after a grant change:\n%s", out)
	}
	w.exec(ctx, `UPDATE app.project_grants SET profile='contributor' WHERE project_id=$1`, w.proj["Beta"])
	w.prop.ProjectChanged(w.proj["Beta"])
	w.propagated("alice", suspendBnd)
	if out, err := w.sftp("alice", pw, "put "+up+" /Beta/pc3.txt"); err != nil || !w.onDisk("Beta", "pc3.txt") {
		t.Fatalf("restored permission not effective: %v\n%s", err, out)
	}
}

func (w *world) testProtocolChange(t *testing.T) {
	ctx := context.Background()
	if code, _ := w.dav("PROPFIND", "/", "alice", pw, "", map[string]string{"Depth": "0"}); code != 207 {
		t.Fatalf("precondition: webdav login %d", code)
	}
	w.exec(ctx, `UPDATE app.users SET allowed_protocols='{sftp,ftps}' WHERE id=$1`, w.aliceID)
	w.prop.UserChanged(w.aliceID)
	w.propagated("alice", suspendBnd)
	if code, _ := w.dav("PROPFIND", "/", "alice", pw, "", map[string]string{"Depth": "0"}); code != 401 {
		t.Fatalf("webdav still allowed after the protocol was removed: %d", code)
	}
	if out, err := w.sftp("alice", pw, "ls /"); err != nil || !strings.Contains(out, "Alpha") {
		t.Fatalf("sftp must keep working: %v\n%s", err, out)
	}
	// Global switch: SFTP disabled globally beats the user setting.
	w.exec(ctx, `INSERT INTO app.settings (section, value, version, updated_at) VALUES ('protocols','{"sftp":{"enabled":false}}',1,now())
		ON CONFLICT (section) DO UPDATE SET value=EXCLUDED.value`)
	w.prop.UserChanged(w.aliceID)
	w.propagated("alice", suspendBnd)
	if out, err := w.sftp("alice", pw, "ls /"); err == nil && strings.Contains(out, "Alpha") {
		t.Fatalf("globally disabled SFTP still allowed:\n%s", out)
	}
	w.exec(ctx, `DELETE FROM app.settings WHERE section='protocols'`)
	w.exec(ctx, `UPDATE app.users SET allowed_protocols='{sftp,ftps,webdav}' WHERE id=$1`, w.aliceID)
	w.prop.UserChanged(w.aliceID)
	w.propagated("alice", suspendBnd)
}

func (w *world) suspend(ctx context.Context) {
	w.exec(ctx, `UPDATE app.users SET status='suspended', security_stamp=$2 WHERE id=$1`, w.aliceID, newID())
}

func (w *world) reactivate(ctx context.Context) {
	// Admin unlock: attempts made while suspended count against the shared throttle.
	w.throttle.mu.Lock()
	w.throttle.rows = map[string]map[time.Time]int{}
	w.throttle.mu.Unlock()
	w.exec(ctx, `UPDATE app.users SET status='active', security_stamp=$2 WHERE id=$1`, w.aliceID, newID())
}

func (w *world) testSuspension(t *testing.T) {
	ctx := context.Background()
	done, stop := w.hold("alice", pw)
	defer stop()
	// Populate SFTPGo's local auth cache for WebDAV too.
	if code, _ := w.dav("PROPFIND", "/", "alice", pw, "", map[string]string{"Depth": "0"}); code != 207 {
		t.Fatalf("precondition: webdav %d", code)
	}
	start := time.Now()
	w.suspend(ctx)
	w.prop.UserSuspended(w.aliceID)
	select {
	case err := <-done:
		_ = err // the session ending is the signal; its exit status is not
		t.Logf("suspension closed the live SFTP session in %s", time.Since(start).Round(time.Millisecond))
	case <-time.After(suspendBnd):
		t.Fatalf("live SFTP session still open %s after suspension\n%s", suspendBnd, w.lastHoldOut())
	}
	w.propagated("alice", suspendBnd)
	if code, _ := w.dav("PROPFIND", "/", "alice", pw, "", map[string]string{"Depth": "0"}); code != 401 {
		t.Fatalf("webdav served from SFTPGo's cache after suspension: %d", code)
	}
	if out, err := w.sftp("alice", pw, "ls /"); err == nil && strings.Contains(out, "Alpha") {
		t.Fatalf("suspended user logged in over SFTP:\n%s", out)
	}
	if _, err := w.ftps("alice", pw, w.ftpURL("/"), "-l"); err == nil {
		t.Fatal("suspended user logged in over FTPS")
	}
	if w.count(`SELECT count(*) FROM audit.events WHERE event_type='auth.login.failed' AND failure_reason='suspended'`) == 0 {
		t.Error("suspended login attempt not audited")
	}
	w.reactivate(ctx)
	if out, err := w.sftp("alice", pw, "ls /"); err != nil || !strings.Contains(out, "Alpha") {
		t.Fatalf("reactivated user cannot log in: %v\n%s", err, out)
	}
}

func (w *world) testReconcile(t *testing.T) {
	ctx := context.Background()
	done, stop := w.hold("alice", pw)
	defer stop()
	rep, err := w.prop.Reconcile(ctx)
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if len(rep.ClosedUsers)+len(rep.DeletedUsers) != 0 {
		t.Fatalf("reconcile revoked a healthy user: %+v", rep)
	}
	select {
	case err := <-done:
		_ = err // the session ending is the signal; its exit status is not
		t.Fatal("healthy session closed by reconcile")
	case <-time.After(500 * time.Millisecond):
	}
	// Revoke in the database without telling the propagator (lost event).
	w.suspend(ctx)
	rep, err = w.prop.Reconcile(ctx)
	if err != nil || len(rep.ClosedUsers) != 1 || rep.ClosedUsers[0] != "alice" {
		t.Fatalf("reconcile did not close the revoked session: %+v %v", rep, err)
	}
	select {
	case err := <-done:
		_ = err // the session ending is the signal; its exit status is not
	case <-time.After(suspendBnd):
		t.Fatal("session survived the reconcile")
	}
	w.reactivate(ctx)
}
