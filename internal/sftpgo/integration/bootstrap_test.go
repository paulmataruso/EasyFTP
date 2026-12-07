// SPDX-License-Identifier: AGPL-3.0-only

package integration

// Service-identity bootstrap against real SFTPGo v2.7.6 and Postgres. Gated by
// EASYFTP_TEST_SFTPGO=1 like the rest of the package; starts its own Postgres
// container (127.0.0.1:55471) and SFTPGo (--network host, REST on 127.0.0.1:55472),
// and serves the provider hook on 127.0.0.1:55473.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/sftpgo/bootstrap"
	"github.com/paulmataruso/easyftp/internal/sftpgo/client"
	"github.com/paulmataruso/easyftp/internal/sftpgo/hooks"
)

const (
	bsPG   = 55471
	bsREST = 55472
	bsHook = 55473
)

type bsTx struct{ pgx.Tx }

func (bsTx) Commit(context.Context) error   { return nil }
func (bsTx) Rollback(context.Context) error { return nil }

type bsDB struct{}

func (bsDB) Begin(context.Context) (pgx.Tx, error) { return bsTx{}, nil }

type bsAudit struct {
	mu  sync.Mutex
	evs []*audit.Event
}

func (a *bsAudit) Write(_ context.Context, _ pgx.Tx, ev *audit.Event) error {
	cp := *ev
	if err := cp.Prepare(); err != nil {
		return err
	}
	a.mu.Lock()
	a.evs = append(a.evs, ev)
	a.mu.Unlock()
	return nil
}

func (a *bsAudit) drift() []*audit.Event {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []*audit.Event
	for _, e := range a.evs {
		if e.EventType == hooks.EventDrift {
			out = append(out, e)
		}
	}
	return out
}

func sh(t *testing.T, name string, args ...string) string {
	t.Helper()
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestServiceIdentityBootstrap(t *testing.T) {
	if os.Getenv("EASYFTP_TEST_SFTPGO") != "1" {
		t.Skip("EASYFTP_TEST_SFTPGO=1 not set")
	}
	ctx := context.Background()
	pg := fmt.Sprintf("ef-bootstrap-pg-%d", os.Getpid())
	sg := fmt.Sprintf("ef-bootstrap-sftpgo-%d", os.Getpid())
	_ = exec.Command("docker", "rm", "-f", pg, sg).Run()
	t.Cleanup(func() {
		if t.Failed() {
			logs, _ := exec.Command("docker", "logs", "--tail", "30", sg).CombinedOutput()
			t.Logf("sftpgo logs:\n%s", logs)
		}
		_ = exec.Command("docker", "rm", "-f", pg, sg).Run()
	})

	// Postgres with an sftpgo database.
	sh(t, "docker", "run", "-d", "--name", pg, "-p", fmt.Sprintf("127.0.0.1:%d:5432", bsPG),
		"-e", "POSTGRES_PASSWORD=it-pg", "postgres:18-alpine")
	psql := func(sql string) string {
		return sh(t, "docker", "exec", pg, "psql", "-X", "-U", "postgres", "-d", "sftpgo", "-At", "-c", sql)
	}
	for i := 0; ; i++ {
		if out, err := exec.Command("docker", "exec", pg, "psql", "-h", "127.0.0.1", "-U", "postgres", "-c", "CREATE DATABASE sftpgo").CombinedOutput(); err == nil {
			break
		} else if i > 60 {
			t.Fatalf("postgres did not start: %s", out)
		}
		time.Sleep(time.Second)
	}

	// The provider hook, served by the real handler.
	aud := &bsAudit{}
	srv := &http.Server{Handler: hooks.New(hooks.Deps{Secret: "it-secret", Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Audit: aud, DB: bsDB{}})}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", bsHook))
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { srv.Close() })

	cfg := t.TempDir()
	if err := os.Chmod(cfg, 0o755); err != nil {
		t.Fatal(err)
	}
	conf := fmt.Sprintf(`{"data_provider":{"driver":"postgresql","name":"sftpgo","host":"127.0.0.1","port":%d,"username":"postgres","password":"it-pg","sslmode":0,
"create_default_admin":false,"actions":{"execute_on":["add","update","delete"],"execute_for":["user","folder","group","admin","api_key","role"],"hook":"http://127.0.0.1:%d/internal/sftpgo/provider"}},
"http":{"headers":[{"key":"X-EasyFTP-Hook-Secret","value":"it-secret"}]},
"sftpd":{"bindings":[{"port":0}]},"ftpd":{"bindings":[{"port":0}]},"webdavd":{"bindings":[{"port":0}]},
"httpd":{"bindings":[{"port":%d,"address":"127.0.0.1","enable_web_admin":false,"enable_web_client":false,"enable_rest_api":true}]}}`, bsPG, bsHook, bsREST)
	write := func(name string, b []byte) {
		if err := os.WriteFile(filepath.Join(cfg, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("sftpgo.json", []byte(conf))
	key, err := bootstrap.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	dump, err := bootstrap.Dump(key)
	if err != nil {
		t.Fatal(err)
	}
	write(bootstrap.DumpFile, dump)

	base := fmt.Sprintf("http://127.0.0.1:%d", bsREST)
	startSFTPGo := func() {
		_ = exec.Command("docker", "rm", "-f", sg).Run()
		sh(t, "docker", "run", "-d", "--name", sg, "--network", "host", "-v", cfg+":/cfg:ro", image,
			"sftpgo", "serve", "--config-dir", "/cfg", "--loaddata-from", "/cfg/"+bootstrap.DumpFile, "--loaddata-mode", "1")
	}
	startSFTPGo()

	// 1. From scratch: the identity exists and the client works with the key.
	if err := bootstrap.Check(ctx, base, key, 40*time.Second); err != nil {
		t.Fatalf("bootstrap check: %v", err)
	}
	sgc, err := client.New(client.Config{BaseURL: base, APIKey: key})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sgc.ListConnections(ctx); err != nil {
		t.Fatalf("ListConnections with the service key: %v", err)
	}

	// 2. The only admin is easyftp-svc; no default admin; no secret in the DB-visible dump.
	if got := psql("SELECT string_agg(username, ',') FROM admins"); got != bootstrap.ServiceAdmin {
		t.Fatalf("admins = %q", got)
	}
	for _, cred := range [][2]string{{"admin", "password"}, {"admin", "admin"}, {bootstrap.ServiceAdmin, key}} {
		req, _ := http.NewRequest("GET", base+"/api/v2/token", nil)
		req.SetBasicAuth(cred[0], cred[1])
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 401 {
			t.Errorf("token login %s: %d, want 401", cred[0], resp.StatusCode)
		}
	}

	// 3. Least privilege: users and folders work, admin and API key management do not.
	do := func(method, path, body string) int {
		req, _ := http.NewRequest(method, base+"/api/v2"+path, strings.NewReader(body))
		req.Header.Set(client.APIKeyHeader, key)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	for _, p := range []string{"/admins", "/apikeys", "/status", "/events/fs"} {
		if c := do("GET", p, ""); c != 403 {
			t.Errorf("GET %s with the service key: %d, want 403", p, c)
		}
	}
	if c := do("POST", "/admins", `{"username":"x","password":"yyyyyyyyyyyy","status":1,"permissions":["*"]}`); c != 403 {
		t.Errorf("service key created an admin: %d", c)
	}
	if _, _, err := sgc.EnsureFolder(ctx, "prj-bootstrap", "/tmp/prj-bootstrap"); err != nil {
		t.Fatalf("service key cannot manage folders: %v", err)
	}
	if c := do("GET", "/users", ""); c != 200 {
		t.Errorf("service key cannot list users: %d", c)
	}

	// 4. Re-running is a no-op: same key valid, restart reloads the load file without changing anything.
	before := psql("SELECT md5(string_agg(concat(id, username, password, permissions), ',' ORDER BY id)) FROM admins") +
		psql("SELECT md5(string_agg(concat(id, key_id, api_key), ',' ORDER BY id)) FROM api_keys")
	if err := bootstrap.Check(ctx, base, key, 5*time.Second); err != nil {
		t.Fatalf("second check: %v", err)
	}
	startSFTPGo()
	if err := bootstrap.Check(ctx, base, key, 40*time.Second); err != nil {
		t.Fatalf("check after restart: %v", err)
	}
	after := psql("SELECT md5(string_agg(concat(id, username, password, permissions), ',' ORDER BY id)) FROM admins") +
		psql("SELECT md5(string_agg(concat(id, key_id, api_key), ',' ORDER BY id)) FROM api_keys")
	if before != after {
		t.Errorf("restart modified admins/keys:\n%s\n%s", before, after)
	}

	// 5. A different or lost key is reported, never silently accepted.
	other, _ := bootstrap.NewKey()
	if err := bootstrap.Check(ctx, base, other, 5*time.Second); !errors.Is(err, bootstrap.ErrKeyInvalid) {
		t.Errorf("wrong key: %v", err)
	}

	// 6. Drift: service-key changes raise nothing; a change by another admin does.
	// Wait for the async provider hooks of the folder created in step 3.
	time.Sleep(2 * time.Second)
	if n := len(aud.drift()); n != 0 {
		t.Fatalf("service identity caused %d drift event(s): %+v", n, aud.drift()[0].Metadata)
	}
	// Add a second (super) admin through the load file, then act as it.
	var d map[string]any
	_ = json.Unmarshal(dump, &d)
	admins := d["admins"].([]any)
	d["admins"] = append(admins, map[string]any{"id": 2, "username": "mallory", "password": "mallory-pass-123456", "status": 1, "permissions": []string{"*"}})
	b, _ := json.Marshal(d)
	write(bootstrap.DumpFile, b)
	startSFTPGo()
	if err := bootstrap.Check(ctx, base, key, 40*time.Second); err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest("GET", base+"/api/v2/token", nil)
	req.SetBasicAuth("mallory", "mallory-pass-123456")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var tk struct {
		Token string `json:"access_token"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&tk)
	resp.Body.Close()
	if tk.Token == "" {
		t.Fatalf("mallory login failed: %d", resp.StatusCode)
	}
	req, _ = http.NewRequest("POST", base+"/api/v2/folders", strings.NewReader(`{"name":"rogue","mapped_path":"/tmp/rogue"}`))
	req.Header.Set("Authorization", "Bearer "+tk.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		t.Fatalf("rogue folder create: %d", resp.StatusCode)
	}
	// The load of the extra admin is itself drift (not the expected service identity), and so is
	// the folder it created; both must be present.
	find := func(typ, name string) *audit.Event {
		for _, e := range aud.drift() {
			if e.ObjectType == typ && e.ObjectName == name {
				return e
			}
		}
		return nil
	}
	deadline := time.Now().Add(10 * time.Second)
	for find("sftpgo_folder", "rogue") == nil && time.Now().Before(deadline) {
		time.Sleep(200 * time.Millisecond)
	}
	e := find("sftpgo_folder", "rogue")
	if e == nil {
		t.Fatal("no drift event for a folder created by another admin")
	}
	if !strings.Contains(fmt.Sprint(e.Metadata["detail"]), `"mallory"`) {
		t.Errorf("drift event: %v", e.Metadata)
	}
	if find("sftpgo_admin", "mallory") == nil {
		t.Error("no drift event for the extra admin's creation")
	}
	if find("sftpgo_admin", bootstrap.ServiceAdmin) != nil {
		t.Error("the service admin's own load was reported as drift")
	}
}
