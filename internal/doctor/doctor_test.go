// SPDX-License-Identifier: AGPL-3.0-only

package doctor

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulmataruso/easyftp/internal/platform/config"
)

func setup(t *testing.T) Params {
	t.Helper()
	root := t.TempDir()
	for _, d := range []string{"data/projects", "data/trash", "data/versions", "data/staging", "secrets"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfg, _ := config.Load(func(string) string { return "" })
	cfg.MinFreePercent = 0
	return Params{Cfg: cfg, DataDir: filepath.Join(root, "data"), SecretsDir: filepath.Join(root, "secrets")}
}

func find(rs []Result, name string) Result {
	for _, r := range rs {
		if r.Name == name {
			return r
		}
	}
	return Result{}
}

func TestHealthyLayout(t *testing.T) {
	p := setup(t)
	rs := Run(p)
	for _, n := range []string{"same-device", "rename-probe", "free-space", "tls-mode", "secrets"} {
		if r := find(rs, n); r.Status != Pass {
			t.Errorf("%s: %+v", n, r)
		}
	}
	if Failed(rs) {
		t.Error("should not fail")
	}
	var buf bytes.Buffer
	Print(&buf, rs)
	if !strings.Contains(buf.String(), "rename-probe") {
		t.Error("table missing rows")
	}
}

func TestWorldReadableSecretFails(t *testing.T) {
	p := setup(t)
	f := filepath.Join(p.SecretsDir, config.SecretHook)
	if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(f, 0o644); err != nil {
		t.Fatal(err)
	}
	rs := Run(p)
	if find(rs, "secrets").Status != Fail || !Failed(rs) {
		t.Fatalf("%+v", rs)
	}
}

func TestMissingStorageAndHTTPRule(t *testing.T) {
	p := setup(t)
	os.RemoveAll(filepath.Join(p.DataDir, "trash"))
	if r := find(Run(p), "same-device"); r.Status != Fail {
		t.Errorf("%+v", r)
	}
	p.Cfg.TLSMode = "http"
	if r := find(Run(p), "tls-mode"); r.Status != Fail {
		t.Errorf("%+v", r)
	}
}

func TestMissingSecretsHostVsContainer(t *testing.T) {
	p := setup(t)
	if r := find(Run(p), "secrets-present"); r.Status != Warn {
		t.Errorf("container: %+v", r)
	}
	p.Host = true
	if r := find(Run(p), "secrets-present"); r.Status != Fail {
		t.Errorf("host: %+v", r)
	}
}
