// SPDX-License-Identifier: AGPL-3.0-only

package integration

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulmataruso/easyftp/internal/authn"
	"github.com/paulmataruso/easyftp/internal/migrations"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/sftpgo/client"
	"github.com/paulmataruso/easyftp/internal/store/storetest"
)

// ensureSchema migrates the test database if it is empty.
func ensureSchema(t *testing.T) {
	t.Helper()
	url := os.Getenv(storetest.EnvURL)
	if url == "" {
		t.Skipf("%s not set", storetest.EnvURL)
	}
	db, err := sql.Open("pgx", url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var reg sql.NullString
	if err := db.QueryRow("SELECT to_regclass('app.users')::text").Scan(&reg); err != nil {
		t.Fatal(err)
	}
	if reg.Valid {
		return
	}
	r, err := migrations.New(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Up(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
}

func (w *world) exec(ctx context.Context, q string, args ...any) {
	w.t.Helper()
	if _, err := w.pool.Exec(ctx, q, args...); err != nil {
		w.t.Fatalf("%s: %v", q, err)
	}
}

// seed creates a client "Acme" with master alice and three projects: Alpha
// (client grant read_only), Beta (contributor, with a folder rule that
// removes every permission on /Private) and Gamma (no grant).
func (w *world) seed(ctx context.Context) {
	w.clientID = ids.New()
	w.aliceID = ids.New()
	hasher := authn.NewHasher(authn.Params{MemoryKiB: 64, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}, 4)
	hash, err := hasher.Hash(ctx, pw)
	if err != nil {
		w.t.Fatal(err)
	}
	w.exec(ctx, `INSERT INTO app.clients (id, name, code, status, allowed_protocols) VALUES ($1,'Acme','acme','active','{sftp,ftps,webdav}')`, w.clientID)
	w.exec(ctx, `INSERT INTO app.users (id, kind, username, display_name, status, client_id, password_hash, allowed_protocols, client_role, security_stamp)
		VALUES ($1,'client','alice','Alice','active',$2,$3,'{sftp,ftps,webdav}','master',$4)`, w.aliceID, w.clientID, hash, ids.New())
	w.dataDir = filepath.Join(w.t.TempDir(), "data")
	for _, d := range []string{"homes/empty", "projects"} {
		mk(w.t, filepath.Join(w.dataDir, d))
	}
	for i, p := range []struct{ name, profile string }{{"Alpha", "read_only"}, {"Beta", "contributor"}, {"Gamma", ""}} {
		id, key := ids.New(), ids.New()
		w.proj[p.name], w.keys[p.name] = id, key
		w.exec(ctx, `INSERT INTO app.projects (id, code, name, primary_client_id, storage_key) VALUES ($1,$2,$3,$4,$5)`,
			id, fmt.Sprintf("2026-%03d", i+1), p.name, w.clientID, key)
		files := filepath.Join(w.dataDir, "projects", key, "files")
		mk(w.t, files)
		if err := os.WriteFile(filepath.Join(files, "hello-"+strings.ToLower(p.name)+".txt"), []byte("hi "+p.name), 0o666); err != nil {
			w.t.Fatal(err)
		}
		if p.profile != "" {
			w.exec(ctx, `INSERT INTO app.project_grants (id, project_id, principal_type, principal_id, profile, created_by)
				VALUES ($1,$2,'client',$3,$4,$5)`, ids.New(), id, w.clientID, p.profile, ids.New())
		}
	}
	mk(w.t, filepath.Join(w.dataDir, "projects", w.keys["Beta"], "files", "Private"))
	if err := os.WriteFile(filepath.Join(w.dataDir, "projects", w.keys["Beta"], "files", "Private", "secret.txt"), []byte("s"), 0o666); err != nil {
		w.t.Fatal(err)
	}
	w.exec(ctx, `INSERT INTO app.folder_rules (id, project_id, path, audience, allowed, created_by) VALUES ($1,$2,'/Private','clients','{}',$3)`,
		ids.New(), w.proj["Beta"], ids.New())
}

func mk(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(p, 0o777); err != nil {
		t.Fatal(err)
	}
	// SFTPGo runs as uid 1000 in the container; make it writable regardless of umask.
	for d := p; strings.HasPrefix(d, filepath.Dir(filepath.Dir(p))); d = filepath.Dir(d) {
		_ = os.Chmod(d, 0o777)
	}
	_ = os.Chmod(p, 0o777)
}

func selfSigned(t *testing.T, dir string) {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "127.0.0.1"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, _ := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	kb, _ := x509.MarshalECPrivateKey(key)
	_ = os.WriteFile(filepath.Join(dir, "cert.pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "key.pem"), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), 0o644)
}

func (w *world) startSFTPGo(ctx context.Context) {
	t := w.t
	certs := t.TempDir()
	selfSigned(t, certs)
	_ = os.Chmod(certs, 0o755)
	name := fmt.Sprintf("ef-sftpgo-it-%d", os.Getpid())
	hook := fmt.Sprintf("http://127.0.0.1:%d/internal/sftpgo", portHook)
	env := map[string]string{
		"SFTPGO_HTTPD__BINDINGS__0__PORT": fmt.Sprint(portREST), "SFTPGO_HTTPD__BINDINGS__0__ADDRESS": "127.0.0.1",
		"SFTPGO_HTTPD__BINDINGS__0__ENABLE_WEB_ADMIN": "false", "SFTPGO_HTTPD__BINDINGS__0__ENABLE_WEB_CLIENT": "false",
		"SFTPGO_SFTPD__BINDINGS__0__PORT": fmt.Sprint(portSFTP), "SFTPGO_SFTPD__BINDINGS__0__ADDRESS": "127.0.0.1",
		"SFTPGO_SFTPD__KEYBOARD_INTERACTIVE_AUTHENTICATION": "false",
		"SFTPGO_WEBDAVD__BINDINGS__0__PORT":                 fmt.Sprint(portDAV), "SFTPGO_WEBDAVD__BINDINGS__0__ADDRESS": "127.0.0.1",
		"SFTPGO_FTPD__BINDINGS__0__PORT": fmt.Sprint(portFTP), "SFTPGO_FTPD__BINDINGS__0__ADDRESS": "127.0.0.1",
		"SFTPGO_FTPD__BINDINGS__0__TLS_MODE": "1", "SFTPGO_FTPD__BINDINGS__0__FORCE_PASSIVE_IP": "127.0.0.1",
		"SFTPGO_FTPD__PASSIVE_PORT_RANGE__START": fmt.Sprint(passiveLo), "SFTPGO_FTPD__PASSIVE_PORT_RANGE__END": fmt.Sprint(passiveHi),
		"SFTPGO_FTPD__CERTIFICATE_FILE": "/certs/cert.pem", "SFTPGO_FTPD__CERTIFICATE_KEY_FILE": "/certs/key.pem",
		"SFTPGO_DATA_PROVIDER__CREATE_DEFAULT_ADMIN": "true", "SFTPGO_DEFAULT_ADMIN_USERNAME": "admin", "SFTPGO_DEFAULT_ADMIN_PASSWORD": "it-admin-pw-12345",
		"SFTPGO_DATA_PROVIDER__EXTERNAL_AUTH_HOOK": hook + "/auth", "SFTPGO_DATA_PROVIDER__EXTERNAL_AUTH_SCOPE": "1",
		"SFTPGO_DATA_PROVIDER__USERS_BASE_DIR": "/data/homes",
		"SFTPGO_HTTP__HEADERS__0__KEY":         "X-EasyFTP-Hook-Secret", "SFTPGO_HTTP__HEADERS__0__VALUE": hookSecret,
		"SFTPGO_COMMON__UPLOAD_MODE": "1",
	}
	args := []string{"run", "-d", "--name", name, "--network", "host", "-v", w.dataDir + ":/data", "-v", certs + ":/certs:ro"}
	for k, v := range env {
		args = append(args, "-e", k+"="+v)
	}
	args = append(args, image)
	_ = exec.Command("docker", "rm", "-f", name).Run()
	if out, err := exec.Command("docker", args...).CombinedOutput(); err != nil {
		t.Fatalf("docker run: %v\n%s", err, out)
	}
	t.Cleanup(func() {
		if t.Failed() {
			logs, _ := exec.Command("docker", "logs", "--tail", "40", name).CombinedOutput()
			t.Logf("sftpgo logs:\n%s", logs)
		}
		_ = exec.Command("docker", "rm", "-f", name).Run()
	})

	base := fmt.Sprintf("http://127.0.0.1:%d", portREST)
	var token string
	deadline := time.Now().Add(40 * time.Second)
	for time.Now().Before(deadline) {
		req, _ := http.NewRequest("GET", base+"/api/v2/token", nil)
		req.SetBasicAuth("admin", "it-admin-pw-12345")
		if resp, err := http.DefaultClient.Do(req); err == nil {
			var tk struct {
				Token string `json:"access_token"`
			}
			_ = json.NewDecoder(resp.Body).Decode(&tk)
			resp.Body.Close()
			if token = tk.Token; token != "" {
				break
			}
		}
		time.Sleep(300 * time.Millisecond)
	}
	if token == "" {
		t.Fatal("sftpgo did not come up")
	}
	call := func(method, path, body string) []byte {
		req, _ := http.NewRequest(method, base+"/api/v2"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode >= 300 {
			t.Fatalf("%s %s: %d %s", method, path, resp.StatusCode, b)
		}
		return b
	}
	call("PUT", "/admin/profile", `{"allow_api_key_auth":true}`)
	var key struct {
		Key string `json:"key"`
	}
	_ = json.Unmarshal(call("POST", "/apikeys", `{"name":"it","scope":1,"admin":"admin"}`), &key)
	if key.Key == "" {
		t.Fatal("no api key")
	}
	var err error
	if w.sg, err = client.New(client.Config{BaseURL: base, APIKey: key.Key}); err != nil {
		t.Fatal(err)
	}

	for _, p := range []int{portSFTP, portDAV, portFTP} {
		var up bool
		for i := 0; i < 100 && !up; i++ {
			if c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", p), time.Second); err == nil {
				c.Close()
				up = true
			} else {
				time.Sleep(200 * time.Millisecond)
			}
		}
		if !up {
			t.Fatalf("port %d never opened", p)
		}
	}
	dir := t.TempDir()
	w.askpass = filepath.Join(dir, "askpass.sh")
	if err := os.WriteFile(w.askpass, []byte("#!/bin/sh\nprintf '%s\\n' \"$EF_PW\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
}

func (w *world) waitSFTPGoAuth() {} // the hook is exercised by the first login

func (w *world) sftpCmd(ctx context.Context, user, pass string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "sftp", "-P", fmt.Sprint(portSFTP), "-o", "StrictHostKeyChecking=no",
		"-o", "UserKnownHostsFile=/dev/null", "-o", "PreferredAuthentications=password", "-o", "PubkeyAuthentication=no",
		"-o", "NumberOfPasswordPrompts=1", "-o", "LogLevel=ERROR", user+"@127.0.0.1")
	cmd.Env = append(os.Environ(), "SSH_ASKPASS="+w.askpass, "SSH_ASKPASS_REQUIRE=force", "DISPLAY=:0", "EF_PW="+pass)
	return cmd
}

// sftp runs commands in a fresh session and returns the combined output.
func (w *world) sftp(user, pass string, cmds ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	cmd := w.sftpCmd(ctx, user, pass)
	cmd.Stdin = strings.NewReader(strings.Join(cmds, "\n") + "\nbye\n")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// hold opens a session and keeps it open; done receives when it ends.
func (w *world) hold(user, pass string) (done chan error, stop func()) {
	w.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	cmd := w.sftpCmd(ctx, user, pass)
	in, _ := cmd.StdinPipe()
	buf := &syncBuf{}
	cmd.Stdout, cmd.Stderr = buf, buf
	w.lastHoldOut = buf.String
	if err := cmd.Start(); err != nil {
		w.t.Fatal(err)
	}
	_, _ = io.WriteString(in, "pwd\n")
	done = make(chan error, 2)
	go func() { done <- cmd.Wait() }()
	// sftp keeps running after the server drops the link; "Connection closed"
	// on its output is the client-side signal that the session ended.
	go func() {
		for ctx.Err() == nil {
			if strings.Contains(buf.String(), "Connection closed") {
				done <- nil
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
	}()
	// A non-interactive sftp only notices a dropped connection when it next
	// writes, so ping it; this is the closure a real client would observe.
	go func() {
		for ctx.Err() == nil {
			time.Sleep(100 * time.Millisecond)
			if _, err := io.WriteString(in, "pwd\n"); err != nil {
				return
			}
		}
	}()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		conns, err := w.sg.ListConnections(context.Background())
		if err == nil {
			for _, c := range conns {
				if c.Username == user {
					return done, func() { cancel(); in.Close() }
				}
			}
		}
		select {
		case err := <-done:
			w.t.Fatalf("session ended early: %v\n%s", err, buf.String())
		case <-time.After(150 * time.Millisecond):
		}
	}
	cancel()
	w.t.Fatalf("session never appeared in SFTPGo connections\n%s", buf.String())
	return nil, nil
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func (w *world) dav(method, path, user, pass, body string, hdr map[string]string) (int, string) {
	req, _ := http.NewRequest(method, fmt.Sprintf("http://127.0.0.1:%d%s", portDAV, path), strings.NewReader(body))
	if user != "" {
		req.SetBasicAuth(user, pass)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		w.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func (w *world) ftps(user, pass string, extra ...string) (string, error) {
	args := append([]string{"-sk", "--ssl-reqd", "--ftp-skip-pasv-ip", "--max-time", "30", "-u", user + ":" + pass}, extra...)
	out, err := exec.Command("curl", args...).CombinedOutput()
	return string(out), err
}

func (w *world) ftpURL(p string) string { return fmt.Sprintf("ftp://127.0.0.1:%d%s", portFTP, p) }

// propagated waits until the SFTPGo copy of the user is gone.
func (w *world) propagated(user string, bound time.Duration) time.Duration {
	w.t.Helper()
	start := time.Now()
	for time.Since(start) < bound {
		if _, err := w.sg.GetUser(context.Background(), user); client.IsNotFound(err) {
			return time.Since(start)
		}
		time.Sleep(50 * time.Millisecond)
	}
	w.t.Fatalf("SFTPGo user %s still present after %s", user, bound)
	return 0
}

func newID() string { return ids.New() }
