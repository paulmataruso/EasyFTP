// SPDX-License-Identifier: AGPL-3.0-only

// Package filestest is the shared harness of the storage-core integration tests:
// a real PostgreSQL (EASYFTP_TEST_DATABASE_URL), a temp data root and helpers
// to create projects, stage uploads and count audit events.
package filestest

import (
	"context"
	"crypto/sha256"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
	"github.com/paulmataruso/easyftp/internal/store/storetest"
)

// Env is one test environment.
type Env struct {
	T        *testing.T
	Pool     *pgxpool.Pool
	Q        *sqlc.Queries
	Svc      *files.Service
	FS       *files.FS
	Root     string
	Proj     files.Project
	Actor    files.Actor
	Settings *files.Settings
}

var fileTables = []string{"quarantine_items", "file_versions", "trash_items", "recent_items", "stars", "file_nodes", "project_usage"}

func clean(ctx context.Context, p *pgxpool.Pool) {
	for _, t := range fileTables {
		_, _ = p.Exec(ctx, "DELETE FROM app."+t)
	}
}

// New builds an environment with one client and one project. clam switches the
// ClamAV setting (scan_status pending vs skipped).
func New(t *testing.T, clam bool) *Env {
	t.Helper()
	ctx := context.Background()
	if url := os.Getenv(storetest.EnvURL); url != "" {
		if p, err := pgxpool.New(ctx, url); err == nil {
			clean(ctx, p)
			p.Close()
		}
	}
	pool := storetest.Pool(t)
	t.Cleanup(func() { clean(context.Background(), pool) }) // runs before storetest's reset (LIFO)
	root := t.TempDir()
	fs, err := files.OpenFS(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fs.Close() })
	set := files.DefaultSettings(clam)
	e := &Env{T: t, Pool: pool, Q: sqlc.New(pool), FS: fs, Root: root, Settings: &set}
	e.Svc = files.New(pool, fs, settingsRef{&set}, nil)
	e.Proj = e.NewProject("main")
	e.Actor = files.Actor{UserID: ids.New(), Username: "alice", Role: "staff", Source: "web", RequestID: "req-1"}
	return e
}

type settingsRef struct{ s *files.Settings }

func (r settingsRef) Load(context.Context) (files.Settings, error) { return *r.s, nil }

// NewProject creates a client and a project with its directories.
func (e *Env) NewProject(code string) files.Project {
	e.T.Helper()
	ctx := context.Background()
	cid := ids.NewUUID()
	if _, err := e.Q.CreateClient(ctx, sqlc.CreateClientParams{ID: cid, Name: "Client " + code, Code: code + "-" + ids.New()[:8], AllowedProtocols: []string{"sftp"}, SharingEnabled: true}); err != nil {
		e.T.Fatal(err)
	}
	pid, key := ids.NewUUID(), ids.NewUUID()
	if _, err := e.Q.CreateProject(ctx, sqlc.CreateProjectParams{ID: pid, Code: code + "-" + ids.New()[:8], Name: code, PrimaryClientID: cid,
		SharingEnabled: true, StorageKey: key}); err != nil {
		e.T.Fatal(err)
	}
	p, err := e.Svc.GetProject(ctx, pid)
	if err != nil {
		e.T.Fatal(err)
	}
	if err := e.Svc.EnsureProjectDirs(p.Key); err != nil {
		e.T.Fatal(err)
	}
	return p
}

// Live is the absolute path of a project path on disk.
func (e *Env) Live(p files.Project, path string) string {
	return filepath.Join(e.Root, "projects", p.Key, "files", filepath.FromSlash(path))
}

// Stage writes a file into staging/tus and returns its staging-relative name.
func (e *Env) Stage(name string, content []byte) string {
	e.T.Helper()
	if err := os.WriteFile(filepath.Join(e.Root, "staging", "tus", name), content, 0o640); err != nil {
		e.T.Fatal(err)
	}
	return "tus/" + name
}

// Upload stages content and ingests it at path.
func (e *Env) Upload(p files.Project, path string, content []byte, mode files.Conflict) (files.IngestResult, error) {
	e.T.Helper()
	sum := sha256.Sum256(content)
	st := e.Stage(ids.New()+"-"+string(rune('a'+sum[0]%26)), content)
	return e.Svc.IngestFromStaging(context.Background(), files.IngestParams{ProjectID: p.ID, Path: path, StagingFile: st,
		Actor: e.Actor, Conflict: mode, TransferID: ids.New()})
}

// MustUpload is Upload that fails the test on error.
func (e *Env) MustUpload(p files.Project, path string, content string) files.Node {
	e.T.Helper()
	r, err := e.Upload(p, path, []byte(content), files.ConflictFail)
	if err != nil {
		e.T.Fatalf("upload %s: %v", path, err)
	}
	return r.Node
}

// MustFolder creates a folder under parent (invalid = root).
func (e *Env) MustFolder(p files.Project, parent pgtype.UUID, name string) files.Node {
	e.T.Helper()
	n, err := e.Svc.CreateFolder(context.Background(), e.Actor, p.ID, parent, name)
	if err != nil {
		e.T.Fatalf("folder %s: %v", name, err)
	}
	return n
}

// Events counts audit events of a project, optionally of one type.
func (e *Env) Events(p files.Project, typ string) int {
	e.T.Helper()
	var n int
	q := "SELECT count(*) FROM audit.events WHERE project_id = $1::uuid"
	args := []any{p.IDString()}
	if typ != "" {
		q += " AND event_type = $2"
		args = append(args, typ)
	}
	if err := e.Pool.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		e.T.Fatal(err)
	}
	return n
}

// EventTypes lists the audit event types of a project in recorded order.
func (e *Env) EventTypes(p files.Project) []string {
	e.T.Helper()
	rows, err := e.Pool.Query(context.Background(), "SELECT event_type FROM audit.events WHERE project_id = $1::uuid ORDER BY occurred_at, id", p.IDString())
	if err != nil {
		e.T.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		out = append(out, s)
	}
	return out
}

// Read returns a live file's content.
func (e *Env) Read(p files.Project, path string) string {
	e.T.Helper()
	b, err := os.ReadFile(e.Live(p, path))
	if err != nil {
		e.T.Fatal(err)
	}
	return string(b)
}

// Exists reports whether a live path exists on disk.
func (e *Env) Exists(p files.Project, path string) bool {
	_, err := os.Lstat(e.Live(p, path))
	return err == nil
}
