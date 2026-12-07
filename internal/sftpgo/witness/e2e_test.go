// SPDX-License-Identifier: AGPL-3.0-only

package witness_test

import (
	"bytes"
	"context"
	"encoding/json"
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

	"github.com/paulmataruso/easyftp/internal/audit/killswitch"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/sftpgo/capture"
	"github.com/paulmataruso/easyftp/internal/sftpgo/capture/capturetest"
	"github.com/paulmataruso/easyftp/internal/sftpgo/hooks"
	"github.com/paulmataruso/easyftp/internal/sftpgo/userdef"
	"github.com/paulmataruso/easyftp/internal/sftpgo/witness"
	"github.com/paulmataruso/easyftp/internal/store/authzstore"
)

// Real SFTPGo v2.7.6 end to end. Gated like internal/sftpgo/integration:
// EASYFTP_TEST_SFTPGO=1 and EASYFTP_TEST_DATABASE_URL; needs docker, the image
// ghcr.io/drakkan/sftpgo:v2.7.6-alpine and the sftp binary. SFTPGo runs with
// --network host on 127.0.0.1 ports 55462-55464; the hook listener runs in the
// test process. The container is removed on cleanup.
const (
	e2eImage = "ghcr.io/drakkan/sftpgo:v2.7.6-alpine"
	e2eSFTP  = 55462
	e2eREST  = 55463
	e2eHook  = 55464
	e2eSec   = "e2e-hook-secret"
	e2ePW    = "Tr0ub4dor&3-correct-horse"
)

type mode int32

const (
	hooksOn   mode = iota
	hooksMiss      // the action hook is acknowledged but never recorded (a missed hook)
)

type e2e struct {
	*env
	mu      sync.Mutex
	mode    mode
	payload [][]byte
	logDir  string
	askpass string
}

func (x *e2e) setMode(m mode) { x.mu.Lock(); x.mode = m; x.mu.Unlock() }

func TestRealSFTPGoEverySFTPOperationIsAuditedOnce(t *testing.T) {
	if os.Getenv("EASYFTP_TEST_SFTPGO") != "1" {
		t.Skip("EASYFTP_TEST_SFTPGO=1 not set")
	}
	for _, bin := range []string{"docker", "sftp"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not found", bin)
		}
	}
	e := newEnv(t)
	ctx := context.Background()
	x := &e2e{env: e, logDir: t.TempDir()}
	e.path = filepath.Join(x.logDir, "sftpgo.log")
	_ = os.Chmod(x.logDir, 0o777)
	if _, err := e.pool.Exec(ctx, `INSERT INTO app.project_grants (id, project_id, principal_type, principal_id, profile, created_by)
		VALUES ($1,$2,'client',$3,'full',$4)`, ids.New(), e.w.ProjectID, e.w.ClientID, ids.New()); err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(t.TempDir(), "data")
	files := filepath.Join(data, "projects", e.w.StorageKey, "files")
	for _, d := range []string{filepath.Join(data, "homes", "alice"), files} {
		if err := os.MkdirAll(d, 0o777); err != nil {
			t.Fatal(err)
		}
	}
	for d := files; d != filepath.Dir(data); d = filepath.Dir(d) {
		_ = os.Chmod(d, 0o777)
	}
	_ = os.Chmod(filepath.Join(data, "homes", "alice"), 0o777)

	rec := &capture.Recorder{DB: e.pool, Resolver: capture.PGResolver{DB: e.pool}}
	h := hooks.New(hooks.Deps{Secret: e2eSec, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Capture: rec,
		Kill: killswitch.Static{Level: killswitch.Healthy}, Authz: authz.Authorizer{Store: authzstore.New(e.pool)}})
	srv := &http.Server{Addr: fmt.Sprintf("127.0.0.1:%d", e2eHook), ReadHeaderTimeout: 5 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body []byte
			if r.Body != nil {
				body, _ = io.ReadAll(r.Body)
			}
			x.mu.Lock()
			m := x.mode
			if r.URL.Path == "/internal/sftpgo/action" {
				x.payload = append(x.payload, body)
			}
			x.mu.Unlock()
			if m == hooksMiss && r.URL.Path != "/internal/sftpgo/connect" && r.URL.Path != "/internal/sftpgo/disconnect" {
				w.WriteHeader(http.StatusOK)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			h.ServeHTTP(w, r)
		})}
	ln, err := net.Listen("tcp", srv.Addr)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	x.startSFTPGo(t, data)
	x.askpass = filepath.Join(t.TempDir(), "askpass.sh")
	if err := os.WriteFile(x.askpass, []byte("#!/bin/sh\nprintf '%s\\n' \"$EF_PW\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if dir := os.Getenv("EASYFTP_CAPTURE_DUMP"); dir != "" {
			_ = os.MkdirAll(dir, 0o755)
			for i, p := range x.payload {
				_ = os.WriteFile(filepath.Join(dir, fmt.Sprintf("payload-%02d.json", i)), p, 0o644)
			}
			lg, _ := os.ReadFile(e.path)
			_ = os.WriteFile(filepath.Join(dir, "sftpgo.log"), lg, 0o644)
		}
	})

	ops := []struct{ typ, path string }{
		{"file.upload.completed", "/%s.txt"}, {"file.download.completed", "/%s.txt"}, {"file.renamed", "/%s.txt"},
		{"file.deleted", "/%s-r.txt"}, {"folder.created", "/%s-dir"},
	}
	session := func(name string) {
		local := filepath.Join(t.TempDir(), "up.bin")
		_ = os.WriteFile(local, []byte("0123456789"), 0o644)
		out := filepath.Join(t.TempDir(), "down.bin")
		vp := "/Acme/Alpha/" + name
		cmds := []string{"put " + local + " " + vp + ".txt", "get " + vp + ".txt " + out, "rename " + vp + ".txt " + vp + "-r.txt",
			"rm " + vp + "-r.txt", "mkdir " + vp + "-dir", "bye"}
		o, err := x.sftp(strings.Join(cmds, "\n") + "\n")
		if err != nil {
			t.Fatalf("sftp: %v\n%s", err, o)
		}
		if got, _ := os.ReadFile(out); string(got) != "0123456789" {
			t.Fatalf("download content %q\n%s", got, o)
		}
	}
	count := func(typ, objPath string) int {
		var n int
		if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM audit.events WHERE event_type = $1 AND object_path = $2 AND project_id = $3`,
			typ, objPath, e.w.ProjectID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	late := func() *witness.LogWitness {
		w := e.witness()
		w.Threshold = 1000 // this test asserts on events, not alerts
		w.Now = func() time.Time { return time.Now().Add(2 * time.Minute) }
		return w
	}
	waitSessionEnd := func(n int) {
		for i := 0; i < 100; i++ {
			var c int
			_ = e.pool.QueryRow(ctx, `SELECT count(*) FROM audit.events WHERE event_type = 'auth.protocol_session.ended' AND actor_user_id = $1`, e.w.UserID).Scan(&c)
			if c >= n {
				return
			}
			time.Sleep(200 * time.Millisecond)
		}
		t.Fatalf("disconnect hook never recorded session %d", n)
	}

	// Phase 1: hooks on. Each operation yields exactly one event; the witness
	// finds all of them already recorded and adds nothing.
	session("p1")
	waitSessionEnd(1)
	for _, o := range ops {
		if n := count(o.typ, fmt.Sprintf(o.path, "p1")); n != 1 {
			t.Errorf("hooks on: %s %s: %d events, want exactly 1", o.typ, fmt.Sprintf(o.path, "p1"), n)
		}
	}
	for _, typ := range []string{"file.upload.started", "file.download.started"} {
		if n := count(typ, "/p1.txt"); n != 1 {
			t.Errorf("%s: %d, want 1", typ, n)
		}
	}
	var started, ended int
	_ = e.pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE event_type = 'auth.protocol_session.started'), count(*) FILTER (WHERE event_type = 'auth.protocol_session.ended')
		FROM audit.events WHERE source = 'sftp' AND occurred_at > now() - interval '5 minutes' AND (actor_user_id = $1 OR actor_user_id IS NULL)`, e.w.UserID).Scan(&started, &ended)
	if started < 1 || ended < 1 {
		t.Errorf("session events: %d started, %d ended", started, ended)
	}
	e.run(late())
	for _, o := range ops {
		if n := count(o.typ, fmt.Sprintf(o.path, "p1")); n != 1 {
			t.Errorf("after the witness: %s: %d events, want still 1", o.typ, n)
		}
	}
	var backfilled int
	_ = e.pool.QueryRow(ctx, `SELECT count(*) FROM audit.events WHERE project_id = $1 AND source = 'reconciler'`, e.w.ProjectID).Scan(&backfilled)
	if backfilled != 0 {
		t.Errorf("the witness backfilled %d events that the hooks had recorded", backfilled)
	}

	// Phase 2: the action hook is missed. The log witness backfills each
	// operation once, marked as recovered, and a re-run adds nothing.
	x.setMode(hooksMiss)
	session("p2")
	waitSessionEnd(2)
	for _, o := range ops {
		if n := count(o.typ, fmt.Sprintf(o.path, "p2")); n != 0 {
			t.Errorf("hook missed: %s already has %d events", o.typ, n)
		}
	}
	e.run(late())
	e.run(late())
	for _, o := range ops {
		p := fmt.Sprintf(o.path, "p2")
		if n := count(o.typ, p); n != 1 {
			t.Errorf("witness backfill: %s %s: %d events, want exactly 1", o.typ, p, n)
		}
	}
	_ = e.pool.QueryRow(ctx, `SELECT count(*) FROM audit.events WHERE project_id = $1 AND source = 'reconciler'
		AND metadata->>'note' = 'log_witness' AND (metadata->>'recovered')::bool`, e.w.ProjectID).Scan(&backfilled)
	if backfilled < len(ops) {
		t.Errorf("%d backfilled events are marked as log_witness, want at least %d", backfilled, len(ops))
	}
	var drift int
	_ = e.pool.QueryRow(ctx, `SELECT count(*) FROM audit.events WHERE event_type = 'security.sftpgo.drift_detected' AND occurred_at > now() - interval '5 minutes'`).Scan(&drift)
	t.Logf("backfilled=%d drift alerts=%d", backfilled, drift)
}

// sftp runs commands in one fresh session as alice.
func (x *e2e) sftp(stdin string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sftp", "-P", fmt.Sprint(e2eSFTP), "-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null",
		"-o", "PreferredAuthentications=password", "-o", "PubkeyAuthentication=no", "-o", "NumberOfPasswordPrompts=1", "-o", "LogLevel=ERROR", "alice@127.0.0.1")
	cmd.Env = append(os.Environ(), "SSH_ASKPASS="+x.askpass, "SSH_ASKPASS_REQUIRE=force", "DISPLAY=:0", "EF_PW="+e2ePW)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (x *e2e) startSFTPGo(t *testing.T, data string) {
	t.Helper()
	name := fmt.Sprintf("ef-capture-it-%d", os.Getpid())
	hook := fmt.Sprintf("http://127.0.0.1:%d/internal/sftpgo", e2eHook)
	env := map[string]string{
		"SFTPGO_HTTPD__BINDINGS__0__PORT": fmt.Sprint(e2eREST), "SFTPGO_HTTPD__BINDINGS__0__ADDRESS": "127.0.0.1",
		"SFTPGO_HTTPD__BINDINGS__0__ENABLE_WEB_ADMIN": "false", "SFTPGO_HTTPD__BINDINGS__0__ENABLE_WEB_CLIENT": "false",
		"SFTPGO_SFTPD__BINDINGS__0__PORT": fmt.Sprint(e2eSFTP), "SFTPGO_SFTPD__BINDINGS__0__ADDRESS": "127.0.0.1",
		"SFTPGO_SFTPD__KEYBOARD_INTERACTIVE_AUTHENTICATION": "false",
		"SFTPGO_WEBDAVD__BINDINGS__0__PORT":                 "0", "SFTPGO_FTPD__BINDINGS__0__PORT": "0",
		"SFTPGO_DATA_PROVIDER__CREATE_DEFAULT_ADMIN": "true", "SFTPGO_DEFAULT_ADMIN_USERNAME": "admin", "SFTPGO_DEFAULT_ADMIN_PASSWORD": "it-admin-pw-12345",
		"SFTPGO_DATA_PROVIDER__USERS_BASE_DIR": "/data/homes",
		"SFTPGO_HTTP__HEADERS__0__KEY":         "X-EasyFTP-Hook-Secret", "SFTPGO_HTTP__HEADERS__0__VALUE": e2eSec,
		"SFTPGO_COMMON__UPLOAD_MODE": "1",
		// The hook set EasyFTP's rendered sftpgo.json enables (capture.EnabledActions / SyncActions).
		"SFTPGO_COMMON__ACTIONS__EXECUTE_ON":   strings.Join(capture.EnabledActions(), ","),
		"SFTPGO_COMMON__ACTIONS__EXECUTE_SYNC": strings.Join(capture.SyncActions(), ","),
		"SFTPGO_COMMON__ACTIONS__HOOK":         hook + "/action",
		"SFTPGO_COMMON__POST_CONNECT_HOOK":     hook + "/connect", "SFTPGO_COMMON__POST_DISCONNECT_HOOK": hook + "/disconnect",
		"SFTPGO_LOG_FILE_PATH": "/logs/sftpgo.log", "SFTPGO_LOG_LEVEL": "info", "SFTPGO_LOG_UTC_TIME": "true",
	}
	args := []string{"run", "-d", "--name", name, "--network", "host", "-v", data + ":/data", "-v", x.logDir + ":/logs"}
	for k, v := range env {
		args = append(args, "-e", k+"="+v)
	}
	args = append(args, e2eImage)
	_ = exec.Command("docker", "rm", "-f", name).Run()
	if out, err := exec.Command("docker", args...).CombinedOutput(); err != nil {
		t.Fatalf("docker run: %v\n%s", err, out)
	}
	t.Cleanup(func() {
		if t.Failed() {
			logs, _ := exec.Command("docker", "logs", "--tail", "30", name).CombinedOutput()
			t.Logf("sftpgo logs:\n%s", logs)
		}
		_ = exec.Command("docker", "rm", "-f", name).Run()
	})
	base := fmt.Sprintf("http://127.0.0.1:%d/api/v2", e2eREST)
	var token string
	for i := 0; i < 150 && token == ""; i++ {
		req, _ := http.NewRequest("GET", base+"/token", nil)
		req.SetBasicAuth("admin", "it-admin-pw-12345")
		if resp, err := http.DefaultClient.Do(req); err == nil {
			var tk struct {
				Token string `json:"access_token"`
			}
			_ = json.NewDecoder(resp.Body).Decode(&tk)
			resp.Body.Close()
			token = tk.Token
		}
		if token == "" {
			time.Sleep(300 * time.Millisecond)
		}
	}
	if token == "" {
		t.Fatal("sftpgo did not come up")
	}
	call := func(method, path string, body any) {
		b, _ := json.Marshal(body)
		req, _ := http.NewRequest(method, base+path, bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 300 {
			rb, _ := io.ReadAll(resp.Body)
			t.Fatalf("%s %s: %d %s", method, path, resp.StatusCode, rb)
		}
	}
	call("POST", "/folders", map[string]any{"name": "prj-" + x.w.StorageKey, "mapped_path": userdef.MappedPath(x.w.StorageKey)})
	call("POST", "/users", map[string]any{"username": "alice", "password": e2ePW, "status": 1, "home_dir": "/data/homes/alice",
		"permissions":     map[string][]string{"/": {"*"}},
		"virtual_folders": []map[string]any{{"name": "prj-" + x.w.StorageKey, "virtual_path": "/Acme/Alpha"}}})
	for i := 0; i < 100; i++ {
		if c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", e2eSFTP), time.Second); err == nil {
			c.Close()
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatal("sftp port never opened")
}

var _ = capturetest.Sprintf
