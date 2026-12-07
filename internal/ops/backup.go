// SPDX-License-Identifier: AGPL-3.0-only

package ops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Data modes for backups.
const (
	DataNone  = "none"
	DataTar   = "tar"
	DataRsync = "rsync"
)

// BackupPrefix names backup directories.
const BackupPrefix = "easyftp-backup-"

// Part file names.
const (
	partConfig  = "config.tar"
	partEnv     = "dotenv"
	partArchive = "audit-archive.tar"
	partAppDB   = "easyftp.dump"
	partSFTPGo  = "sftpgo.dump"
	partData    = "data.tar"
	partDataDir = "data"
)

// dataSkips are derived data directories left out of data backups (docker.md section 4).
var dataSkips = []string{"staging/tus", "staging/sftpgo-tmp", "previews"}

// BackupOptions configures Backup.
type BackupOptions struct {
	Dir       string
	Out       string // default <Dir>/backups
	DeployDir string
	Project   string
	DataMode  string // none, tar, rsync
	Keep      int    // retain this many backups (0 = keep all)
	Version   string
	Commit    string
	Runner    Runner
	Log       io.Writer
	Now       func() time.Time
}

// BackupResult reports what was written.
type BackupResult struct {
	Dir      string
	Manifest *Manifest
	Pruned   []string
}

func (o *BackupOptions) logf(format string, a ...any) {
	if o.Log != nil {
		fmt.Fprintf(o.Log, format+"\n", a...)
	}
}

// Backup creates a backup directory under Out. The stack must be running
// (the databases are dumped through the postgres container). The directory is
// assembled as <name>.partial and renamed into place only when complete.
func Backup(ctx context.Context, o BackupOptions) (*BackupResult, error) {
	if o.Out == "" {
		o.Out = filepath.Join(o.Dir, "backups")
	}
	if o.DataMode == "" {
		o.DataMode = DataNone
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	cp := &Compose{Dir: o.Dir, DeployDir: o.DeployDir, Project: o.Project, Runner: o.Runner}
	env, err := cp.Env()
	if err != nil {
		return nil, fmt.Errorf("read %s/.env (run `easyftp init` first): %w", o.Dir, err)
	}
	if err := os.MkdirAll(o.Out, 0o700); err != nil {
		return nil, err
	}

	now := o.Now().UTC()
	name := BackupPrefix + now.Format("20060102T150405Z")
	final := filepath.Join(o.Out, name)
	tmp := final + ".partial"
	if _, err := os.Stat(final); err == nil {
		return nil, fmt.Errorf("%s already exists", final)
	}
	if err := os.Mkdir(tmp, 0o700); err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			os.RemoveAll(tmp)
		}
	}()

	m := &Manifest{Format: ManifestFormat, CreatedAt: now.Format(time.RFC3339), EasyFTP: o.Version, Commit: o.Commit,
		DataMode: o.DataMode, TLSMode: env["EASYFTP_TLS_MODE"]}

	// Positions are read before the dump, so the dump holds at least this chain head.
	if m.SchemaVersion, err = querySchemaVersion(ctx, cp); err != nil {
		return nil, fmt.Errorf("stack is not running or database unreachable: %w", err)
	}
	if m.Postgres, err = cp.PSQL(ctx, "postgres", "SHOW server_version"); err != nil {
		return nil, err
	}
	if m.AuditHead, err = queryHead(ctx, cp); err != nil {
		return nil, err
	}

	appDB, sgDB := env["EASYFTP_DB_NAME"], env["EASYFTP_SFTPGO_DB_NAME"]
	if appDB == "" {
		appDB = "easyftp"
	}
	if sgDB == "" {
		sgDB = "sftpgo"
	}
	for _, d := range []struct{ db, file, kind string }{{appDB, partAppDB, "db-app"}, {sgDB, partSFTPGo, "db-sftpgo"}} {
		o.logf("dumping database %s", d.db)
		p, err := dumpDB(ctx, cp, d.db, filepath.Join(tmp, d.file))
		if err != nil {
			return nil, fmt.Errorf("pg_dump %s: %w", d.db, err)
		}
		p.Name, p.Kind = d.file, d.kind
		m.Parts = append(m.Parts, p)
	}

	o.logf("archiving config and secrets")
	sum, n, err := TarTree(filepath.Join(o.Dir, "config"), filepath.Join(tmp, partConfig), nil)
	if err != nil {
		return nil, fmt.Errorf("archive config: %w", err)
	}
	m.Parts = append(m.Parts, Part{Name: partConfig, Kind: "config", SHA256: sum, Bytes: n})
	if err := copyFile0600(filepath.Join(o.Dir, ".env"), filepath.Join(tmp, partEnv)); err != nil {
		return nil, err
	}
	sum, n, _ = HashFile(filepath.Join(tmp, partEnv))
	m.Parts = append(m.Parts, Part{Name: partEnv, Kind: "env", SHA256: sum, Bytes: n})

	if st, err := os.Stat(filepath.Join(o.Dir, "audit-archive")); err == nil && st.IsDir() {
		o.logf("archiving audit-archive (archives and anchors.jsonl)")
		sum, n, err := TarTree(filepath.Join(o.Dir, "audit-archive"), filepath.Join(tmp, partArchive), nil)
		if err != nil {
			return nil, fmt.Errorf("archive audit-archive: %w", err)
		}
		m.Parts = append(m.Parts, Part{Name: partArchive, Kind: "audit-archive", SHA256: sum, Bytes: n})
	} else {
		m.Warnings = append(m.Warnings, "audit-archive directory not found; no archives or anchors were backed up")
	}

	switch o.DataMode {
	case DataTar:
		o.logf("archiving data (excluding staging and previews)")
		skip := map[string]bool{}
		for _, s := range dataSkips {
			skip[s] = true
		}
		sum, n, err := TarTree(filepath.Join(o.Dir, "data"), filepath.Join(tmp, partData), skip)
		if err != nil {
			return nil, fmt.Errorf("archive data: %w", err)
		}
		m.Parts = append(m.Parts, Part{Name: partData, Kind: "data", SHA256: sum, Bytes: n})
	case DataRsync:
		o.logf("snapshotting data with rsync (hardlinks against the previous backup)")
		if err := rsyncData(ctx, o, filepath.Join(tmp, partDataDir)); err != nil {
			return nil, err
		}
		sum, err := TreeDigest(filepath.Join(tmp, partDataDir))
		if err != nil {
			return nil, err
		}
		m.Parts = append(m.Parts, Part{Name: partDataDir, Kind: "data", SHA256: sum, Mode: "tree",
			Note: "tree digest over path, size and mtime; file contents rely on rsync transfer checks"})
	case DataNone:
		m.Warnings = append(m.Warnings, "files in data/ were NOT backed up (use --include-data, or back up the data directory with your own snapshot tooling); a restore will bring back the database but not the files")
	default:
		return nil, fmt.Errorf("unknown data mode %q", o.DataMode)
	}
	m.Warnings = append(m.Warnings, "this backup contains secrets (config/secrets, audit signing key, SFTP host keys): store it encrypted and keep it off the host's failure domain")

	if errs := VerifyParts(tmp, m); len(errs) > 0 {
		return nil, fmt.Errorf("backup self-check failed: %v", errs[0])
	}
	if err := WriteManifest(tmp, m); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, final); err != nil {
		return nil, err
	}
	ok = true
	res := &BackupResult{Dir: final, Manifest: m}
	if o.Keep > 0 {
		res.Pruned, err = Prune(o.Out, o.Keep)
		if err != nil {
			return res, fmt.Errorf("backup written, retention failed: %w", err)
		}
	}
	return res, nil
}

func querySchemaVersion(ctx context.Context, cp *Compose) (int64, error) {
	env, _ := cp.Env()
	db := env["EASYFTP_DB_NAME"]
	if db == "" {
		db = "easyftp"
	}
	s, err := cp.PSQL(ctx, db, "SELECT coalesce(max(version_id),0) FROM goose_db_version WHERE is_applied")
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(s, 10, 64)
}

func queryHead(ctx context.Context, cp *Compose) (*ChainHead, error) {
	env, _ := cp.Env()
	db := env["EASYFTP_DB_NAME"]
	if db == "" {
		db = "easyftp"
	}
	s, err := cp.PSQL(ctx, db, "SELECT last_seq || '|' || encode(last_hash,'hex') FROM audit.chain_head")
	if err != nil {
		return nil, err
	}
	return ParseHead(s)
}

// ParseHead parses "seq|hexhash"; empty input means an empty chain.
func ParseHead(s string) (*ChainHead, error) {
	if s == "" {
		return nil, nil
	}
	a, b, ok := strings.Cut(s, "|")
	if !ok {
		return nil, fmt.Errorf("unexpected chain head %q", s)
	}
	seq, err := strconv.ParseInt(a, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("unexpected chain head %q", s)
	}
	return &ChainHead{Seq: seq, Hash: b}, nil
}

func dumpDB(ctx context.Context, cp *Compose, db, dest string) (Part, error) {
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return Part{}, err
	}
	h := sha256.New()
	cw := &countWriter{w: io.MultiWriter(f, h)}
	err = cp.Do(ctx, nil, cw, "exec", "-T", "postgres", "pg_dump", "-U", "postgres", "-Fc", "-d", db)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && cw.n == 0 {
		err = fmt.Errorf("empty dump")
	}
	if err != nil {
		return Part{}, err
	}
	return Part{SHA256: hex.EncodeToString(h.Sum(nil)), Bytes: cw.n}, nil
}

func copyFile0600(src, dst string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, b, 0o600)
}

func rsyncData(ctx context.Context, o BackupOptions, dest string) error {
	args := []string{"-a", "--numeric-ids"}
	if prev := latestRsyncData(o.Out); prev != "" {
		args = append(args, "--link-dest="+prev)
	}
	for _, s := range dataSkips {
		args = append(args, "--exclude=/"+s+"/*")
	}
	src, err := filepath.Abs(filepath.Join(o.Dir, "data"))
	if err != nil {
		return err
	}
	args = append(args, src+"/", dest+"/")
	var errBuf strings.Builder
	r := o.Runner
	if r == nil {
		r = ExecRunner{}
	}
	if err := r.Run(ctx, nil, io.Discard, &errBuf, "rsync", args...); err != nil {
		return fmt.Errorf("rsync (is it installed? use --data-mode tar otherwise): %w: %s", err, lastLines(errBuf.String(), 4))
	}
	return nil
}

// latestRsyncData returns the newest completed backup's data/ directory, if any.
func latestRsyncData(out string) string {
	names := listBackups(out)
	for i := len(names) - 1; i >= 0; i-- {
		d := filepath.Join(out, names[i])
		if m, err := ReadManifest(d); err == nil && m.DataMode == DataRsync {
			abs, _ := filepath.Abs(filepath.Join(d, partDataDir))
			return abs
		}
	}
	return ""
}

// listBackups returns completed backup directory names, oldest first.
func listBackups(out string) []string {
	ents, err := os.ReadDir(out)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range ents {
		if e.IsDir() && strings.HasPrefix(e.Name(), BackupPrefix) && !strings.HasSuffix(e.Name(), ".partial") {
			if _, err := os.Stat(filepath.Join(out, e.Name(), ManifestName)); err == nil {
				names = append(names, e.Name())
			}
		}
	}
	sort.Strings(names) // UTC timestamps sort chronologically
	return names
}

// Prune deletes the oldest completed backups so that keep remain.
func Prune(out string, keep int) ([]string, error) {
	names := listBackups(out)
	var removed []string
	for len(names)-len(removed) > keep {
		n := names[len(removed)]
		if err := os.RemoveAll(filepath.Join(out, n)); err != nil {
			return removed, err
		}
		removed = append(removed, n)
	}
	return removed, nil
}
