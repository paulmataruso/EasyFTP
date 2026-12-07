// SPDX-License-Identifier: AGPL-3.0-only

package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulmataruso/easyftp/internal/platform/config"
)

func TestManifestHashingRoundTrip(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.dump"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	sum, n, err := HashFile(filepath.Join(dir, "a.dump"))
	if err != nil || n != 5 || sum != "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824" {
		t.Fatalf("sum=%s n=%d err=%v", sum, n, err)
	}
	m := &Manifest{Format: ManifestFormat, SchemaVersion: 3, Parts: []Part{{Name: "a.dump", Kind: "db-app", SHA256: sum, Bytes: n}}}
	if err := WriteManifest(dir, m); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(filepath.Join(dir, ManifestName))
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("manifest mode %v", st.Mode())
	}
	got, err := ReadManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if errs := VerifyParts(dir, got); len(errs) != 0 {
		t.Fatal(errs)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.dump"), []byte("hellx"), 0o600); err != nil {
		t.Fatal(err)
	}
	if errs := VerifyParts(dir, got); len(errs) != 1 || !strings.Contains(errs[0].Error(), "mismatch") {
		t.Fatalf("tamper not detected: %v", errs)
	}
	os.Remove(filepath.Join(dir, "a.dump"))
	if errs := VerifyParts(dir, got); len(errs) != 1 {
		t.Fatalf("missing part not detected: %v", errs)
	}
}

func TestSchemaRefusal(t *testing.T) {
	if err := CheckSchema(23, 23); err != nil {
		t.Fatal(err)
	}
	if err := CheckSchema(10, 23); err != nil {
		t.Fatal(err)
	}
	if err := CheckSchema(24, 23); err == nil || !strings.Contains(err.Error(), "newer") {
		t.Fatalf("want refusal, got %v", err)
	}
}

func TestPreflightRefusesNewerSchemaAndTamper(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) Part {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		s, n, _ := HashFile(filepath.Join(dir, name))
		return Part{Name: name, SHA256: s, Bytes: n}
	}
	c, e, d := write("config.tar", "c"), write("dotenv", "EASYFTP_TLS_MODE=http\n"), write("easyftp.dump", "d")
	c.Kind, e.Kind, d.Kind = "config", "env", "db-app"
	if err := WriteManifest(dir, &Manifest{Format: ManifestFormat, SchemaVersion: 99, Parts: []Part{c, e, d}}); err != nil {
		t.Fatal(err)
	}
	_, err := PreflightRestore(dir, "/srv/easyftp", func() (int64, error) { return 23, nil })
	if err == nil || !strings.Contains(err.Error(), "newer") {
		t.Fatalf("want schema refusal, got %v", err)
	}
	if err := WriteManifest(dir, &Manifest{Format: ManifestFormat, SchemaVersion: 1, Parts: []Part{c, e, d}}); err != nil {
		t.Fatal(err)
	}
	if _, err := PreflightRestore(dir, "/srv/easyftp", func() (int64, error) { return 23, nil }); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "easyftp.dump"), []byte("X"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := PreflightRestore(dir, "/srv/easyftp", func() (int64, error) { return 23, nil }); err == nil || !strings.Contains(err.Error(), "integrity") {
		t.Fatalf("want integrity failure, got %v", err)
	}
}

func TestCheckHead(t *testing.T) {
	m := &ChainHead{Seq: 10, Hash: "aa"}
	cases := []struct {
		name     string
		got      *ChainHead
		hashAt   string
		wantFail bool
	}{
		{"equal", &ChainHead{10, "aa"}, "aa", false},
		{"extends", &ChainHead{15, "bb"}, "aa", false},
		{"shorter", &ChainHead{9, "zz"}, "", true},
		{"same seq other hash", &ChainHead{10, "bb"}, "aa", true},
		{"forked history", &ChainHead{15, "bb"}, "cc", true},
		{"nil", nil, "", true},
	}
	for _, c := range cases {
		if err := CheckHead(m, c.got, c.hashAt); (err != nil) != c.wantFail {
			t.Errorf("%s: err=%v", c.name, err)
		}
	}
	if err := CheckHead(nil, nil, ""); err != nil {
		t.Fatal(err)
	}
}

func TestParseHead(t *testing.T) {
	h, err := ParseHead("42|ab12")
	if err != nil || h.Seq != 42 || h.Hash != "ab12" {
		t.Fatal(h, err)
	}
	if h, err := ParseHead(""); h != nil || err != nil {
		t.Fatal("empty chain")
	}
	if _, err := ParseHead("garbage"); err == nil {
		t.Fatal("want error")
	}
}

func TestTarRoundTrip(t *testing.T) {
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "a", "b"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(src, "staging", "tus"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "a", "b", "f.txt"), []byte("data"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "staging", "tus", "partial"), []byte("x"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("b/f.txt", filepath.Join(src, "a", "link")); err != nil {
		t.Fatal(err)
	}
	tarPath := filepath.Join(t.TempDir(), "x.tar")
	sum, n, err := TarTree(src, tarPath, map[string]bool{"staging/tus": true})
	if err != nil || n == 0 {
		t.Fatal(err)
	}
	if got, _, _ := HashFile(tarPath); got != sum {
		t.Fatal("digest mismatch")
	}
	if st, _ := os.Stat(tarPath); st.Mode().Perm() != 0o600 {
		t.Fatalf("tar mode %v", st.Mode())
	}
	dst := filepath.Join(t.TempDir(), "out")
	if err := ExtractTar(tarPath, dst); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dst, "a", "b", "f.txt")); string(b) != "data" {
		t.Fatal("file lost")
	}
	if l, _ := os.Readlink(filepath.Join(dst, "a", "link")); l != "b/f.txt" {
		t.Fatal("symlink lost")
	}
	if _, err := os.Stat(filepath.Join(dst, "staging", "tus")); err != nil {
		t.Fatal("skipped dir itself must exist")
	}
	if _, err := os.Stat(filepath.Join(dst, "staging", "tus", "partial")); err == nil {
		t.Fatal("skipped contents leaked")
	}
}

func TestPrune(t *testing.T) {
	out := t.TempDir()
	for _, n := range []string{"20260101T000000Z", "20260102T000000Z", "20260103T000000Z"} {
		d := filepath.Join(out, BackupPrefix+n)
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, ManifestName), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(out, BackupPrefix+"20260104T000000Z.partial"), 0o700); err != nil {
		t.Fatal(err)
	}
	removed, err := Prune(out, 2)
	if err != nil || len(removed) != 1 || removed[0] != BackupPrefix+"20260101T000000Z" {
		t.Fatal(removed, err)
	}
	if _, err := os.Stat(filepath.Join(out, BackupPrefix+"20260104T000000Z.partial")); err != nil {
		t.Fatal("partial dir must not be touched")
	}
}

func TestDiffRenderingAndRedaction(t *testing.T) {
	old := "A=1\nEASYFTP_TLS_MODE=acme\nZ=9\n"
	new := "A=1\nEASYFTP_TLS_MODE=http\nZ=9\n"
	d := Diff(".env", old, new)
	for _, want := range []string{"--- .env (current)", "- EASYFTP_TLS_MODE=acme", "+ EASYFTP_TLS_MODE=http"} {
		if !strings.Contains(d, want) {
			t.Errorf("diff missing %q:\n%s", want, d)
		}
	}
	if Diff("x", old, old) != "" {
		t.Error("equal inputs must give an empty diff")
	}
	j := Diff("s.json", `{"password": "hunter2", "a": 1}`, `{"password": "hunter3", "a": 2}`)
	if strings.Contains(j, "hunter") || !strings.Contains(j, "<redacted>") {
		t.Errorf("secret leaked in diff:\n%s", j)
	}
}

func planFixture(t *testing.T, tls string) (*config.Config, map[string]string, ApplyOptions) {
	t.Helper()
	dir := t.TempDir()
	sec := filepath.Join(dir, "config", "secrets")
	if err := os.MkdirAll(sec, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "config", "sftpgo"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sec, config.SecretHook), []byte("hooksecret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sec, config.SecretDBSFTPGo), []byte("dbpw"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		"EASYFTP_TLS_MODE": tls, "EASYFTP_PUBLIC_HOSTNAME": "files.example.com", "EASYFTP_ACME_EMAIL": "a@example.com",
		"EASYFTP_CONFIG_DIR": filepath.Join(dir, "config"), "EASYFTP_DATA_ROOT": filepath.Join(dir, "data"),
		"EASYFTP_POSTGRES_DIR": filepath.Join(dir, "postgres"),
	}
	cur, err := config.Load(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	if err := cur.Validate(); err != nil {
		t.Fatal(err)
	}
	return cur, env, ApplyOptions{Dir: dir}
}

func TestPlanRefusesHTTPWithoutFlag(t *testing.T) {
	cur, env, o := planFixture(t, "acme")
	settings := `{"transport":{"tls_mode":"http","pending_apply":true}}`
	_, err := BuildPlan(cur, env, settings, o)
	if err == nil || !strings.Contains(err.Error(), "--allow-insecure-http") {
		t.Fatalf("want refusal, got %v", err)
	}
	o.AllowInsecureHTTP = true
	p, err := BuildPlan(cur, env, settings, o)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Pending || !p.Desired.AllowInsecure || p.Desired.TLSMode != "http" {
		t.Fatalf("plan: %+v", p.Desired)
	}
	if !strings.Contains(p.EnvDiff, "+ EASYFTP_TLS_MODE=http") || !strings.Contains(p.EnvDiff, "+ EASYFTP_ALLOW_INSECURE_HTTP=true") {
		t.Fatalf("env diff:\n%s", p.EnvDiff)
	}
	if !strings.HasPrefix(p.Desired.PublicURL, "http://") {
		t.Fatalf("public url not re-derived: %s", p.Desired.PublicURL)
	}
}

func TestPlanFTPAndNoop(t *testing.T) {
	cur, env, o := planFixture(t, "external")
	p, err := BuildPlan(cur, env, `{"protocols":{"ftps":{"enabled":true,"passive_port_min":51000,"passive_port_max":51010}}}`, o)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Desired.FTPEnabled || p.Desired.FTPPassiveMin != 51000 {
		t.Fatalf("%+v", p.Desired)
	}
	if p.SFTPGoDiff == "" || strings.Contains(p.SFTPGoDiff, "hooksecret") {
		t.Fatalf("sftpgo diff missing or leaking:\n%s", p.SFTPGoDiff)
	}
	// Nothing saved: the desired state equals the current one, apart from rendering of a fresh .env.
	p, err = BuildPlan(cur, env, `{}`, o)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Changes) != 0 {
		t.Fatalf("unexpected changes %v", p.Changes)
	}
}
