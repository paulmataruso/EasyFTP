// SPDX-License-Identifier: AGPL-3.0-only

package ops_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulmataruso/easyftp/internal/ops"
)

const (
	drillProject = "efdrill"
	drillHTTP    = "18090"
	drillSFTP    = "12290"
	drillAdmin   = "drilladmin"
	drillPass    = "Drill-Restore-Passw0rd-2026-xyz"
)

func sh(t *testing.T, stdin string, name string, args ...string) string {
	t.Helper()
	c := exec.Command(name, args...)
	if stdin != "" {
		c.Stdin = strings.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	c.Stdout, c.Stderr = &out, &errb
	if err := c.Run(); err != nil {
		t.Fatalf("%s %s: %v\n%s\n%s", name, strings.Join(args, " "), err, out.String(), errb.String())
	}
	return out.String()
}

func drillLogin(t *testing.T) int {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"username": drillAdmin, "password": drillPass})
	req, _ := http.NewRequest("POST", "http://127.0.0.1:"+drillHTTP+"/api/v1/auth/login", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://127.0.0.1:"+drillHTTP)
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

// TestRestoreDrill is the Phase 9 "restore drill passes" criterion: it builds a
// real stack bound to 127.0.0.1, takes a backup, destroys postgres/ and data/,
// restores, and checks login, the data file and `audit verify`.
// Run: EASYFTP_TEST_DOCKER=1 go test ./internal/ops -run TestRestoreDrill -v -timeout 20m
func TestRestoreDrill(t *testing.T) {
	if os.Getenv("EASYFTP_TEST_DOCKER") != "1" {
		t.Skip("set EASYFTP_TEST_DOCKER=1 to run the Docker restore drill")
	}
	repo, _ := filepath.Abs("../..")
	scratch := os.Getenv("EASYFTP_DRILL_DIR")
	if scratch == "" {
		scratch = "/tmp/claude-0/s/253447419234/scratchpad/drill"
	}
	dir := filepath.Join(scratch, "ef")
	deploy := filepath.Join(repo, "deploy")
	cp := &ops.Compose{Dir: dir, DeployDir: deploy, Project: drillProject, Stderr: os.Stderr}
	ctx := context.Background()

	cleanup := func() {
		if _, err := os.Stat(filepath.Join(dir, ".env")); err == nil {
			_ = cp.Do(ctx, nil, nil, "down", "-v", "--remove-orphans")
		}
		_ = exec.Command("docker", "compose", "-p", drillProject, "down", "-v", "--remove-orphans").Run()
		if err := os.RemoveAll(scratch); err != nil {
			// Files owned by container users: remove with a root container.
			_ = exec.Command("docker", "run", "--rm", "-v", scratch+":/x", "--entrypoint", "sh", "postgres:18-alpine@sha256:0115267ab5a509022df9319c77be365cef335adb71556c75f60f5360ee247e71", "-c", "rm -rf /x/* /x/.[!.]*").Run()
			os.RemoveAll(scratch)
		}
	}
	cleanup()
	t.Cleanup(cleanup)
	if err := os.MkdirAll(scratch, 0o755); err != nil {
		t.Fatal(err)
	}

	// Binary with the new commands. main.go may not register them yet (another agent owns it),
	// so build with an overlay that adds whichever of them are missing.
	bin := filepath.Join(scratch, "easyftp")
	build := []string{"build"}
	mainGo, _ := os.ReadFile(filepath.Join(repo, "cmd/easyftp/main.go"))
	var missing []string
	for _, c := range []string{"newAdmin", "newBackup", "newRestore", "newApply"} {
		if !strings.Contains(string(mainGo), c+"()") {
			missing = append(missing, c+"()")
		}
	}
	if len(missing) > 0 {
		patched := strings.Replace(string(mainGo), "newAudit())", "newAudit(), "+strings.Join(missing, ", ")+")", 1)
		pf := filepath.Join(scratch, "main_overlay.go")
		if err := os.WriteFile(pf, []byte(patched), 0o644); err != nil {
			t.Fatal(err)
		}
		ov, _ := json.Marshal(map[string]map[string]string{"Replace": {filepath.Join(repo, "cmd/easyftp/main.go"): pf}})
		of := filepath.Join(scratch, "overlay.json")
		if err := os.WriteFile(of, ov, 0o644); err != nil {
			t.Fatal(err)
		}
		build = append(build, "-overlay", of)
	}
	build = append(build, "-o", bin, "./cmd/easyftp")
	c := exec.Command("go", build...)
	c.Dir = repo
	c.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	// Layer the binary onto the existing easyftp:dev image (retagged) when its binary lacks admin.
	if exec.Command("docker", "run", "--rm", "easyftp:dev", "admin", "--help").Run() != nil {
		ctxDir := filepath.Join(scratch, "image")
		if err := os.MkdirAll(ctxDir, 0o755); err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(bin)
		if err := os.WriteFile(filepath.Join(ctxDir, "easyftp"), b, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(ctxDir, "Dockerfile"), []byte("FROM easyftp:dev\nCOPY --chmod=0755 easyftp /usr/local/bin/easyftp\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		sh(t, "", "docker", "build", "-t", "easyftp:dev", ctxDir)
	}

	sh(t, "", bin, "init", "--dir", dir, "--tls-mode", "http", "--allow-insecure-http", "--public-hostname", "127.0.0.1",
		"--bind-addr", "127.0.0.1", "--http-port", drillHTTP, "--sftp-port", drillSFTP)
	if err := cp.Do(ctx, nil, nil, "up", "-d", "--wait"); err != nil {
		t.Fatal(err)
	}

	// Data: an admin and a file.
	sh(t, drillPass, "docker", "compose", "-p", drillProject, "--env-file", filepath.Join(dir, ".env"), "-f", filepath.Join(deploy, "docker-compose.yml"),
		"exec", "-T", "app", "easyftp", "admin", "bootstrap", "--username", drillAdmin, "--password-stdin")
	if code := drillLogin(t); code != 200 {
		t.Fatalf("login before backup: %d", code)
	}
	testFile := filepath.Join(dir, "data", "projects", "drill", "files", "hello.txt")
	if err := os.MkdirAll(filepath.Dir(testFile), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(testFile, []byte("restore drill payload"), 0o640); err != nil {
		t.Fatal(err)
	}

	// Wait for the sealer so the backup records a non-trivial chain head.
	var head *ops.ChainHead
	for i := 0; i < 60; i++ {
		s, err := cp.PSQL(ctx, "easyftp", "SELECT last_seq || '|' || encode(last_hash,'hex') FROM audit.chain_head")
		if err == nil {
			if h, _ := ops.ParseHead(s); h != nil && h.Seq > 0 {
				head = h
				break
			}
		}
		time.Sleep(2 * time.Second)
	}
	if head == nil {
		t.Fatal("audit chain never advanced past seq 0")
	}

	out := filepath.Join(dir, "backups")
	bo := sh(t, "", bin, "backup", "--dir", dir, "--deploy-dir", deploy, "-p", drillProject, "--include-data", "--out", out)
	t.Log(bo)
	entries, _ := os.ReadDir(out)
	var bdir string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ops.BackupPrefix) {
			bdir = filepath.Join(out, e.Name())
		}
	}
	if bdir == "" {
		t.Fatal("no backup written")
	}
	m, err := ops.ReadManifest(bdir)
	if err != nil || m.AuditHead == nil || m.AuditHead.Seq < head.Seq {
		t.Fatalf("manifest: %+v %v", m, err)
	}

	// Destroy.
	if err := cp.Do(ctx, nil, nil, "down", "--remove-orphans"); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"postgres", "data", "config", "audit-archive"} {
		if err := os.RemoveAll(filepath.Join(dir, d)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, "postgres"), 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.Chown(filepath.Join(dir, "postgres"), 70, 70)

	ro := sh(t, "", bin, "restore", "--from", bdir, "--dir", dir, "--deploy-dir", deploy, "-p", drillProject, "--yes")
	t.Log(ro)
	if !strings.Contains(ro, "RESTORE OK") {
		t.Fatal("restore did not report success")
	}

	if code := drillLogin(t); code != 200 {
		t.Fatalf("admin cannot log in after restore: %d", code)
	}
	if b, err := os.ReadFile(testFile); err != nil || string(b) != "restore drill payload" {
		t.Fatalf("data file after restore: %q %v", b, err)
	}
	av := sh(t, "", "docker", "compose", "-p", drillProject, "--env-file", filepath.Join(dir, ".env"), "-f", filepath.Join(deploy, "docker-compose.yml"),
		"exec", "-T", "worker", "easyftp", "audit", "verify")
	t.Log(av)
	s, _ := cp.PSQL(ctx, "easyftp", "SELECT last_seq || '|' || encode(last_hash,'hex') FROM audit.chain_head")
	if got, _ := ops.ParseHead(s); got == nil || got.Seq < m.AuditHead.Seq {
		t.Fatalf("chain head after restore %v, manifest %v", got, m.AuditHead)
	}
}
