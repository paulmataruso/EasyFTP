// SPDX-License-Identifier: AGPL-3.0-only

package ops

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/paulmataruso/easyftp/internal/sftpgo/bootstrap"
)

// SFTPGoResetOptions drive SFTPGoReset, the recovery path for a lost or invalid API key.
type SFTPGoResetOptions struct {
	Dir       string // host base directory (holds .env, config/)
	DeployDir string
	Project   string
	Log       io.Writer
	Runner    Runner // nil: docker
}

// SFTPGoReset re-provisions the service identity: it stops SFTPGo, deletes EVERY admin
// and API key from SFTPGo's database (so a tampered or unknown admin does not
// survive), writes a fresh key and load file, starts SFTPGo (which loads the
// new identity), restarts app and worker so they pick up the key, proves the
// key works, and records the operation in the audit log. SFTPGo's other state
// (users, folders, quotas) is derived and untouched.
func SFTPGoReset(ctx context.Context, o SFTPGoResetOptions) error {
	logf := func(f string, a ...any) {
		if o.Log != nil {
			fmt.Fprintf(o.Log, f+"\n", a...)
		}
	}
	cp := &Compose{Dir: o.Dir, DeployDir: o.DeployDir, Project: o.Project, Runner: o.Runner}
	env, err := cp.Env()
	if err != nil {
		return fmt.Errorf("read %s/.env: %w", o.Dir, err)
	}
	cfgDir := env["EASYFTP_CONFIG_DIR"]
	if cfgDir == "" {
		cfgDir = filepath.Join(o.Dir, "config")
	}
	keyPath := filepath.Join(cfgDir, "secrets", "sftpgo_api_key")
	dumpPath := filepath.Join(cfgDir, "sftpgo", bootstrap.DumpFile)
	sgDB := env["EASYFTP_SFTPGO_DB_NAME"]
	if sgDB == "" {
		sgDB = "sftpgo"
	}
	gid := -1
	if st, err := os.Stat(keyPath); err == nil {
		if s, ok := st.Sys().(*syscall.Stat_t); ok {
			gid = int(s.Gid)
		}
	} else if g, err := strconv.Atoi(env["EASYFTP_GID"]); err == nil {
		gid = g
	}

	key, err := bootstrap.NewKey()
	if err != nil {
		return err
	}
	dump, err := bootstrap.Dump(key)
	if err != nil {
		return err
	}

	logf("stopping sftpgo")
	if err := cp.Do(ctx, nil, nil, "stop", "sftpgo"); err != nil {
		return err
	}
	logf("removing every SFTPGo admin and API key")
	if _, err := cp.PSQL(ctx, sgDB, "DELETE FROM api_keys; DELETE FROM admins;"); err != nil {
		if !strings.Contains(err.Error(), "does not exist") { // SFTPGo never initialised its schema
			return err
		}
	}
	logf("writing %s and %s", dumpPath, keyPath)
	if err := bootstrap.WriteFileAtomic(dumpPath, dump, 0o440, gid); err != nil {
		return err
	}
	if err := bootstrap.WriteFileAtomic(keyPath, []byte(key), 0o440, gid); err != nil {
		return err
	}
	logf("starting sftpgo (loads the new service identity)")
	if err := cp.Do(ctx, nil, nil, "up", "-d", "--wait", "sftpgo"); err != nil {
		return err
	}
	logf("restarting app and worker")
	if err := cp.Do(ctx, nil, nil, "restart", "app", "worker"); err != nil {
		return err
	}
	if err := cp.Do(ctx, nil, nil, "up", "-d", "--wait", "app", "worker"); err != nil {
		return err
	}
	logf("verifying the new key")
	if err := cp.Do(ctx, nil, o.Log, "exec", "-T", "app", "easyftp", "sftpgo", "bootstrap", "--wait", "60s"); err != nil {
		return err
	}
	logf("recording the reset in the audit log")
	return cp.Do(ctx, nil, nil, "exec", "-T", "app", "easyftp", "sftpgo", "record-reset")
}
