// SPDX-License-Identifier: AGPL-3.0-only

package ops

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/paulmataruso/easyftp/internal/sftpgo/bootstrap"
)

type recRunner struct{ calls []string }

func (r *recRunner) Run(_ context.Context, _ io.Reader, _, _ io.Writer, name string, args ...string) error {
	r.calls = append(r.calls, name+" "+strings.Join(args, " "))
	return nil
}

func TestSFTPGoReset(t *testing.T) {
	dir := t.TempDir()
	for _, d := range []string{"config/secrets", "config/sftpgo", "deploy"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("EASYFTP_GID="+strconv.Itoa(os.Getgid())+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, "config/secrets/sftpgo_api_key")
	if err := os.WriteFile(keyPath, []byte("stale"), 0o440); err != nil {
		t.Fatal(err)
	}
	rr := &recRunner{}
	var log bytes.Buffer
	if err := SFTPGoReset(context.Background(), SFTPGoResetOptions{Dir: dir, DeployDir: filepath.Join(dir, "deploy"), Runner: rr, Log: &log}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(keyPath)
	if _, _, err := bootstrap.ParseKey(string(b)); err != nil {
		t.Fatalf("new key: %v", err)
	}
	dump, err := os.ReadFile(filepath.Join(dir, "config/sftpgo", bootstrap.DumpFile))
	if err != nil || !strings.Contains(string(dump), bootstrap.ServiceAdmin) || strings.Contains(string(dump), string(b)) {
		t.Fatalf("dump: %v", err)
	}
	// Order matters: stop, wipe, (files), start, restart consumers, verify, audit.
	want := []string{" stop sftpgo", "DELETE FROM api_keys; DELETE FROM admins;", " up -d --wait sftpgo", " restart app worker",
		" up -d --wait app worker", "sftpgo bootstrap", "sftpgo record-reset"}
	i := 0
	for _, c := range rr.calls {
		if i < len(want) && strings.Contains(c, want[i]) {
			i++
		}
	}
	if i != len(want) {
		t.Fatalf("calls out of order, matched %d/%d:\n%s", i, len(want), strings.Join(rr.calls, "\n"))
	}
}
