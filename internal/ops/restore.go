// SPDX-License-Identifier: AGPL-3.0-only

package ops

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/paulmataruso/easyftp/internal/migrations"
)

// RestoreOptions configures Restore.
type RestoreOptions struct {
	From      string // backup directory
	Dir       string
	DeployDir string
	Project   string
	Runner    Runner
	Log       io.Writer
	Now       func() time.Time
	// LatestSchema overrides migrations.Latest (tests).
	LatestSchema func() (int64, error)
}

// RestoreReport is the outcome of a restore.
type RestoreReport struct {
	Manifest       *Manifest
	MovedAside     []string // pre-restore copies the operator should delete once satisfied
	RestoredHead   *ChainHead
	AuditVerifyOut string
	Notes          []string
}

func (o *RestoreOptions) logf(format string, a ...any) {
	if o.Log != nil {
		fmt.Fprintf(o.Log, format+"\n", a...)
	}
}

// PreflightRestore verifies the backup without touching the host: manifest
// readable, every part digest matches, schema not newer than the binary, and
// the backup's paths match --dir.
func PreflightRestore(from, dir string, latest func() (int64, error)) (*Manifest, error) {
	m, err := ReadManifest(from)
	if err != nil {
		return nil, err
	}
	if errs := VerifyParts(from, m); len(errs) > 0 {
		msgs := make([]string, len(errs))
		for i, e := range errs {
			msgs[i] = e.Error()
		}
		return nil, fmt.Errorf("backup integrity check failed: %s", strings.Join(msgs, "; "))
	}
	if latest == nil {
		latest = migrations.Latest
	}
	l, err := latest()
	if err != nil {
		return nil, err
	}
	if err := CheckSchema(m.SchemaVersion, l); err != nil {
		return nil, err
	}
	for _, kind := range []string{"config", "db-app", "env"} {
		if m.Part(kind) == nil {
			return nil, fmt.Errorf("backup has no %s part", kind)
		}
	}
	env, err := ReadDotEnv(filepath.Join(from, partEnv))
	if err != nil {
		return nil, fmt.Errorf("read backed-up .env: %w", err)
	}
	abs, _ := filepath.Abs(dir)
	for k, sub := range map[string]string{"EASYFTP_DATA_ROOT": "data", "EASYFTP_CONFIG_DIR": "config", "EASYFTP_POSTGRES_DIR": "postgres"} {
		if v := env[k]; v != "" && filepath.Clean(v) != filepath.Join(abs, sub) {
			return nil, fmt.Errorf("backup was taken for %s=%s but --dir is %s: restore onto the same path (or edit the backup's .env deliberately)", k, v, abs)
		}
	}
	return m, nil
}

// Restore replaces the installation's state with the backup. Existing config,
// audit-archive and (when the backup has data) data directories are renamed to
// <name>.pre-restore-<timestamp>, never deleted.
func Restore(ctx context.Context, o RestoreOptions) (rep *RestoreReport, err error) {
	if o.Now == nil {
		o.Now = time.Now
	}
	m, err := PreflightRestore(o.From, o.Dir, o.LatestSchema)
	if err != nil {
		return nil, err
	}
	rep = &RestoreReport{Manifest: m}
	cp := &Compose{Dir: o.Dir, DeployDir: o.DeployDir, Project: o.Project, Runner: o.Runner}
	stamp := o.Now().UTC().Format("20060102T150405Z")
	envPath := filepath.Join(o.Dir, ".env")

	// Compose needs an .env to find the project; use the backup's when the host has none.
	if _, serr := os.Stat(envPath); serr != nil {
		if err := copyFile0600(filepath.Join(o.From, partEnv), envPath); err != nil {
			return rep, err
		}
		if err := os.Chmod(envPath, 0o644); err != nil {
			return rep, err
		}
	}

	o.logf("stopping the stack")
	if err := cp.Do(ctx, nil, nil, "down", "--remove-orphans"); err != nil {
		return rep, err
	}

	aside := func(name string) error {
		src := filepath.Join(o.Dir, name)
		if _, serr := os.Lstat(src); serr != nil {
			return nil
		}
		dst := src + ".pre-restore-" + stamp
		if err := os.Rename(src, dst); err != nil {
			return err
		}
		rep.MovedAside = append(rep.MovedAside, dst)
		return nil
	}

	o.logf("restoring config and secrets")
	if err := aside("config"); err != nil {
		return rep, err
	}
	if err := ExtractTar(filepath.Join(o.From, partConfig), filepath.Join(o.Dir, "config")); err != nil {
		return rep, fmt.Errorf("extract config: %w", err)
	}
	if err := aside(".env"); err != nil {
		return rep, err
	}
	if err := copyFile0600(filepath.Join(o.From, partEnv), envPath); err != nil {
		return rep, err
	}
	if err := os.Chmod(envPath, 0o644); err != nil {
		return rep, err
	}

	if p := m.Part("audit-archive"); p != nil {
		o.logf("restoring audit-archive (archives and anchors)")
		if err := aside("audit-archive"); err != nil {
			return rep, err
		}
		if err := ExtractTar(filepath.Join(o.From, p.Name), filepath.Join(o.Dir, "audit-archive")); err != nil {
			return rep, fmt.Errorf("extract audit-archive: %w", err)
		}
	} else {
		rep.Notes = append(rep.Notes, "backup has no audit-archive; archived partitions and anchors.jsonl on this host were left as they were")
	}

	switch p := m.Part("data"); {
	case p == nil:
		rep.Notes = append(rep.Notes, "backup contains no data files: data/ was left as it is; the database may reference files that are missing")
	default:
		o.logf("restoring data")
		if err := aside("data"); err != nil {
			return rep, err
		}
		dst := filepath.Join(o.Dir, "data")
		if p.Mode == "tree" {
			err = o.rsyncBack(ctx, filepath.Join(o.From, p.Name), dst)
		} else {
			err = ExtractTar(filepath.Join(o.From, p.Name), dst)
		}
		if err != nil {
			return rep, fmt.Errorf("restore data: %w", err)
		}
		// Derived directories are not in the backup; recreate the skeleton.
		for _, s := range dataSkips {
			if err := os.MkdirAll(filepath.Join(dst, filepath.FromSlash(s)), 0o750); err != nil {
				return rep, fmt.Errorf("restore data: %w", err)
			}
		}
	}

	pgDir := filepath.Join(o.Dir, "postgres")
	if _, serr := os.Stat(pgDir); serr != nil {
		if err := os.MkdirAll(pgDir, 0o700); err != nil {
			return rep, err
		}
		_ = os.Chown(pgDir, 70, 70) // best effort: only root can; postgres runs as uid 70
	}

	o.logf("starting postgres")
	if err := cp.Do(ctx, nil, nil, "up", "-d", "--wait", "postgres"); err != nil {
		return rep, err
	}
	env, err := cp.Env()
	if err != nil {
		return rep, err
	}
	if err := syncRolePasswords(ctx, cp, filepath.Join(o.Dir, "config", "secrets")); err != nil {
		return rep, err
	}
	for _, d := range []struct {
		kind, key, def, owner string
		connect               []string
	}{
		{"db-app", "EASYFTP_DB_NAME", "easyftp", "easyftp_owner", []string{"easyftp_owner", "easyftp_app", "easyftp_worker", "easyftp_readonly"}},
		{"db-sftpgo", "EASYFTP_SFTPGO_DB_NAME", "sftpgo", "sftpgo", []string{"sftpgo"}},
	} {
		p := m.Part(d.kind)
		if p == nil {
			continue
		}
		db := env[d.key]
		if db == "" {
			db = d.def
		}
		o.logf("restoring database %s (drop and recreate)", db)
		if err := recreateAndRestore(ctx, cp, db, d.owner, d.connect, filepath.Join(o.From, p.Name)); err != nil {
			return rep, fmt.Errorf("restore database %s: %w", db, err)
		}
	}

	o.logf("running migrations")
	if err := cp.Do(ctx, nil, nil, "run", "--rm", "migrate"); err != nil {
		return rep, err
	}
	o.logf("starting the stack")
	if err := cp.Do(ctx, nil, nil, "up", "-d", "--wait"); err != nil {
		return rep, err
	}

	appDB := env["EASYFTP_DB_NAME"]
	if appDB == "" {
		appDB = "easyftp"
	}
	if rep.RestoredHead, err = queryHead(ctx, cp); err != nil {
		return rep, err
	}
	hashAt := ""
	if m.AuditHead != nil {
		hashAt, err = cp.PSQL(ctx, appDB, fmt.Sprintf("SELECT coalesce(encode(chain_hash,'hex'),'') FROM audit.events WHERE chain_seq = %d LIMIT 1", m.AuditHead.Seq))
		if err != nil {
			return rep, err
		}
	}
	o.logf("verifying the audit chain")
	var vout bytes.Buffer
	verr := cp.Do(ctx, nil, &vout, "exec", "-T", "worker", "easyftp", "audit", "verify")
	rep.AuditVerifyOut = vout.String()
	if verr != nil {
		return rep, fmt.Errorf("audit verify failed after restore: %w\n%s", verr, rep.AuditVerifyOut)
	}
	if err := CheckHead(m.AuditHead, rep.RestoredHead, hashAt); err != nil {
		return rep, err
	}
	return rep, nil
}

func (o *RestoreOptions) rsyncBack(ctx context.Context, src, dst string) error {
	var eb strings.Builder
	r := o.Runner
	if r == nil {
		r = ExecRunner{}
	}
	if err := os.MkdirAll(dst, 0o750); err != nil {
		return err
	}
	if err := r.Run(ctx, nil, io.Discard, &eb, "rsync", "-a", "--numeric-ids", src+"/", dst+"/"); err != nil {
		return fmt.Errorf("rsync: %w: %s", err, lastLines(eb.String(), 4))
	}
	return nil
}

// sqlLit quotes s as a SQL string literal.
func sqlLit(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// syncRolePasswords makes the database roles match the restored secrets. A
// fresh Postgres directory was initialised from them already; an existing one
// may hold other passwords. Statements travel over stdin, not argv.
func syncRolePasswords(ctx context.Context, cp *Compose, secretsDir string) error {
	roles := [][2]string{
		{"easyftp_owner", "db_owner_password"}, {"easyftp_app", "db_app_password"},
		{"easyftp_worker", "db_worker_password"}, {"easyftp_readonly", "db_readonly_password"},
		{"sftpgo", "db_sftpgo_password"},
	}
	var sql bytes.Buffer
	sql.WriteString("SET password_encryption = 'scram-sha-256';\n")
	for _, r := range roles {
		b, err := os.ReadFile(filepath.Join(secretsDir, r[1]))
		if err != nil {
			return fmt.Errorf("read secret %s: %w", r[1], err)
		}
		fmt.Fprintf(&sql, "ALTER ROLE %s PASSWORD %s;\n", r[0], sqlLit(strings.TrimRight(string(b), "\r\n")))
	}
	return cp.Do(ctx, &sql, nil, "exec", "-T", "postgres", "psql", "-X", "-q", "-U", "postgres", "-d", "postgres", "-v", "ON_ERROR_STOP=1", "-f", "-")
}

func recreateAndRestore(ctx context.Context, cp *Compose, db, owner string, connect []string, dump string) error {
	qdb := `"` + strings.ReplaceAll(db, `"`, `""`) + `"`
	var sql bytes.Buffer
	fmt.Fprintf(&sql, "DROP DATABASE IF EXISTS %s WITH (FORCE);\nCREATE DATABASE %s OWNER %s;\n", qdb, qdb, owner)
	fmt.Fprintf(&sql, "REVOKE CONNECT ON DATABASE %s FROM PUBLIC;\nGRANT CONNECT ON DATABASE %s TO %s;\n", qdb, qdb, strings.Join(connect, ", "))
	if err := cp.Do(ctx, &sql, nil, "exec", "-T", "postgres", "psql", "-X", "-q", "-U", "postgres", "-d", "postgres", "-v", "ON_ERROR_STOP=1", "-f", "-"); err != nil {
		return err
	}
	f, err := os.Open(dump)
	if err != nil {
		return err
	}
	defer f.Close()
	return cp.Do(ctx, f, nil, "exec", "-T", "postgres", "pg_restore", "-U", "postgres", "-d", db, "--exit-on-error")
}
