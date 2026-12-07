// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/audit/writer"
	"github.com/paulmataruso/easyftp/internal/diskfloor"
	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// uploadsEnv is the world of the uploads, trash, versions and quarantine tests:
// one admin, two clients (A and B) with masters, and projects with different grants.
type uploadsEnv struct {
	*env
	svc      *files.Service
	root     string
	staging  string
	tus      http.Handler
	failSvc  atomic.Bool // makes the storage core's audit writes fail
	admin    *client
	adminID  string
	clientA  pgtype.UUID
	clientB  pgtype.UUID
	pFull    files.Project // A: full profile
	pContrib files.Project // A: contributor (upload and overwrite, no delete)
	pUpOnly  files.Project // A: upload_only
	pRO      files.Project // A: read_only
	pB       files.Project // B only
	masterA  *client
	masterB  *client
	masterAI string
}

func uploadsSetup(t *testing.T) *uploadsEnv {
	t.Helper()
	root := t.TempDir()
	fs, err := files.OpenFS(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fs.Close() })
	u := &uploadsEnv{root: root, staging: filepath.Join(root, "staging", "tus")}
	e := newEnv(t, "http", func(d *Deps, _ *Options) {
		db, ok := d.DB.(files.DB)
		if !ok {
			t.Fatal("pool is not a files.DB")
		}
		u.svc = files.New(db, fs, files.StaticSettings(files.DefaultSettings(false)), nil)
		inner := u.svc.AuditWrite
		u.svc.AuditWrite = func(ctx context.Context, tx pgx.Tx, ev *audit.Event) error {
			if u.failSvc.Load() {
				return &writer.Error{Kind: writer.ErrStore}
			}
			return inner(ctx, tx, ev)
		}
		d.Ext.Files, d.Ext.UploadStagingDir = u.svc, u.staging
	})
	u.env = e
	// Runs before the storetest reset (LIFO): file tables are not in its list.
	t.Cleanup(func() {
		for _, tbl := range []string{"quarantine_items", "file_versions", "trash_items", "recent_items", "stars", "file_nodes", "project_usage", "transfers", "jobs"} {
			_, _ = e.pool.Exec(context.Background(), "DELETE FROM app."+tbl)
		}
	})
	u.tus = NewUploadHandler(e.app)
	u.adminID = e.createUser(userSpec{username: "admin", password: strongPW})
	u.admin = e.client()
	expect(t, u.admin.login("admin", strongPW), 200, "")

	q := store.Queries(e.pool)
	ctx := context.Background()
	mkClient := func(name string) pgtype.UUID {
		id := ids.NewUUID()
		if _, err := q.CreateClient(ctx, sqlc.CreateClientParams{ID: id, Name: name, Code: name + "-" + ids.New()[:6],
			AllowedProtocols: []string{"sftp"}, SharingEnabled: true, UploadRequestsEnabled: true}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	u.clientA, u.clientB = mkClient("Acme"), mkClient("Birch")
	mkProject := func(code string, owner pgtype.UUID, profile string) files.Project {
		pid, key := ids.NewUUID(), ids.NewUUID()
		if _, err := q.CreateProject(ctx, sqlc.CreateProjectParams{ID: pid, Code: code + "-" + ids.New()[:6], Name: "Project " + code,
			PrimaryClientID: owner, SharingEnabled: true, StorageKey: key}); err != nil {
			t.Fatal(err)
		}
		if profile != "" {
			if _, err := q.CreateProjectGrant(ctx, sqlc.CreateProjectGrantParams{ID: ids.NewUUID(), ProjectID: pid, PrincipalType: "client",
				PrincipalID: owner, Profile: profile, CreatedBy: ids.NewUUID()}); err != nil {
				t.Fatal(err)
			}
		}
		p, err := u.svc.GetProject(ctx, pid)
		if err != nil {
			t.Fatal(err)
		}
		if err := u.svc.EnsureProjectDirs(p.Key); err != nil {
			t.Fatal(err)
		}
		return p
	}
	u.pFull = mkProject("full", u.clientA, "full")
	u.pContrib = mkProject("contrib", u.clientA, "contributor")
	u.pUpOnly = mkProject("uponly", u.clientA, "upload_only")
	u.pRO = mkProject("ro", u.clientA, "read_only")
	u.pB = mkProject("b", u.clientB, "full")
	master := func(name string, cid pgtype.UUID) string {
		h, err := e.hasher.Hash(ctx, strongPW)
		if err != nil {
			t.Fatal(err)
		}
		id := ids.NewUUID()
		if _, err := q.CreateUser(ctx, sqlc.CreateUserParams{ID: id, Kind: "client", Username: name, DisplayName: name, Status: "active",
			ClientID: cid, ClientRole: pgText("master"), PasswordHash: pgText(h), AllowedProtocols: []string{}, SecurityStamp: ids.NewUUID()}); err != nil {
			t.Fatal(err)
		}
		return ids.String(id)
	}
	u.masterAI = master("mastera", u.clientA)
	master("masterb", u.clientB)
	u.masterA, u.masterB = e.client(), e.client()
	expect(t, u.masterA.login("mastera", strongPW), 200, "")
	expect(t, u.masterB.login("masterb", strongPW), 200, "")
	return u
}

func uploadsJSON(t *testing.T, rec *httptest.ResponseRecorder, v any) {
	t.Helper()
	if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
		t.Fatalf("decode %d %s: %v", rec.Code, rec.Body, err)
	}
}

// ------------------------------------------------------------------ tus client

func uploadsMeta(kv ...string) string {
	var parts []string
	for i := 0; i+1 < len(kv); i += 2 {
		parts = append(parts, kv[i]+" "+base64.StdEncoding.EncodeToString([]byte(kv[i+1])))
	}
	return strings.Join(parts, ",")
}

// tusReq performs one tus request as c against the upload handler.
func (u *uploadsEnv) tusReq(c *client, method, target string, body io.Reader, size int64, hdr ...string) *httptest.ResponseRecorder {
	u.t.Helper()
	if body == nil {
		body = http.NoBody
	}
	req := httptest.NewRequest(method, target, body)
	req.ContentLength = size
	req.RemoteAddr = c.ip + ":4000"
	req.Header.Set("Tus-Resumable", "1.0.0")
	if c.origin != "" {
		req.Header.Set("Origin", c.origin)
	}
	if c.csrf != "" {
		req.Header.Set("X-CSRF-Token", c.csrf)
	}
	if c.cookie != nil {
		req.AddCookie(&http.Cookie{Name: c.cookie.Name, Value: c.cookie.Value})
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	u.tus.ServeHTTP(rec, req)
	return rec
}

// tusCreate creates an upload and returns the response (Location holds the URL).
func (u *uploadsEnv) tusCreate(c *client, length int, meta ...string) *httptest.ResponseRecorder {
	return u.tusReq(c, "POST", "/uploads/", nil, 0, "Upload-Length", strconv.Itoa(length), "Upload-Metadata", uploadsMeta(meta...))
}

func (u *uploadsEnv) tusPatch(c *client, loc string, offset int, data string, hdr ...string) *httptest.ResponseRecorder {
	h := append([]string{"Upload-Offset", strconv.Itoa(offset), "Content-Type", "application/offset+octet-stream"}, hdr...)
	return u.tusReq(c, "PATCH", loc, strings.NewReader(data), int64(len(data)), h...)
}

func (u *uploadsEnv) tusOffset(c *client, loc string) int {
	u.t.Helper()
	rec := u.tusReq(c, "HEAD", loc, nil, 0)
	if rec.Code != 200 {
		u.t.Fatalf("HEAD %s: %d %s", loc, rec.Code, rec.Body)
	}
	n, _ := strconv.Atoi(rec.Header().Get("Upload-Offset"))
	return n
}

// uploadsAll uploads data in one create plus one PATCH and returns the final response.
func (u *uploadsEnv) uploadsAll(c *client, p files.Project, name, data string, conflict string) *httptest.ResponseRecorder {
	u.t.Helper()
	rec := u.tusCreate(c, len(data), "project_id", p.IDString(), "filename", name, "conflict", conflict)
	if rec.Code != 201 {
		return rec
	}
	return u.tusPatch(c, rec.Header().Get("Location"), 0, data)
}

func (u *uploadsEnv) events(p files.Project, typ string) int {
	u.t.Helper()
	return u.count(`SELECT count(*) FROM audit.events WHERE project_id=$1::uuid AND event_type=$2`, p.IDString(), typ)
}

func (u *uploadsEnv) node(p files.Project, path string) (files.Node, error) {
	return u.svc.GetByPath(context.Background(), p.ID, path)
}

func (u *uploadsEnv) stagingFiles() int {
	ents, _ := os.ReadDir(u.staging)
	return len(ents)
}

func (u *uploadsEnv) live(p files.Project, path string) string {
	b, err := os.ReadFile(filepath.Join(u.root, "projects", p.Key, "files", filepath.FromSlash(path)))
	if err != nil {
		u.t.Fatal(err)
	}
	return string(b)
}

// uploadsSeed puts a file into the index through the storage core.
func (u *uploadsEnv) uploadsSeed(p files.Project, path, content string, mode files.Conflict) files.Node {
	u.t.Helper()
	name := ids.New()
	if err := os.WriteFile(filepath.Join(u.staging, name), []byte(content), 0o640); err != nil {
		u.t.Fatal(err)
	}
	r, err := u.svc.IngestFromStaging(context.Background(), files.IngestParams{ProjectID: p.ID, Path: path, StagingFile: "tus/" + name,
		Actor: u.adminActor(), Conflict: mode, TransferID: ids.New()})
	if err != nil {
		u.t.Fatalf("seed %s: %v", path, err)
	}
	return r.Node
}

func (u *uploadsEnv) adminActor() files.Actor {
	return files.Actor{UserID: u.adminID, Username: "admin", Role: "admin", Source: "web", RequestID: "test"}
}

// ------------------------------------------------------------------- tests

func TestUploadsFullTusFlowWithResume(t *testing.T) {
	u := uploadsSetup(t)
	data := "0123456789abcdefghijklmnopqrst" // 30 bytes, 3 chunks of 10
	rec := u.tusCreate(u.masterA, len(data), "project_id", u.pContrib.IDString(), "filename", "report.txt", "conflict", "keep_both")
	if rec.Code != 201 {
		t.Fatalf("create %d %s", rec.Code, rec.Body)
	}
	loc := rec.Header().Get("Location")
	if !strings.HasPrefix(loc, "/uploads/") || rec.Header().Get("Tus-Resumable") != "1.0.0" || rec.Header().Get("Upload-Offset") != "0" {
		t.Fatalf("bad create headers: %v", rec.Header())
	}
	tid := strings.TrimPrefix(loc, "/uploads/")
	if u.events(u.pContrib, "file.upload.started") != 1 {
		t.Fatal("file.upload.started not audited")
	}
	// Chunk 1.
	if rec := u.tusPatch(u.masterA, loc, 0, data[:10]); rec.Code != 204 || rec.Header().Get("Upload-Offset") != "10" {
		t.Fatalf("chunk 1: %d %s %v", rec.Code, rec.Body, rec.Header())
	}
	// Chunk 2 dies after 4 bytes (a simulated disconnect).
	req := httptest.NewRequest("PATCH", loc, io.MultiReader(strings.NewReader(data[10:14]), errReader{}))
	req.ContentLength = 10
	req.RemoteAddr = "192.0.2.10:4000"
	req.Header.Set("Tus-Resumable", "1.0.0")
	req.Header.Set("Origin", testOrigin)
	req.Header.Set("X-CSRF-Token", u.masterA.csrf)
	req.AddCookie(&http.Cookie{Name: u.masterA.cookie.Name, Value: u.masterA.cookie.Value})
	req.Header.Set("Upload-Offset", "10")
	req.Header.Set("Content-Type", "application/offset+octet-stream")
	rr := httptest.NewRecorder()
	u.tus.ServeHTTP(rr, req)
	if rr.Code < 400 {
		t.Fatalf("interrupted PATCH should fail, got %d", rr.Code)
	}
	// HEAD tells where to resume; the 4 bytes that arrived are kept.
	off := u.tusOffset(u.masterA, loc)
	if off != 14 {
		t.Fatalf("resume offset %d, want 14", off)
	}
	// A stale offset is refused.
	if rec := u.tusPatch(u.masterA, loc, 10, data[10:20]); rec.Code != 409 {
		t.Fatalf("stale offset: %d %s", rec.Code, rec.Body)
	}
	sum := sha256.Sum256([]byte(data[14:20]))
	if rec := u.tusPatch(u.masterA, loc, 14, data[14:20], "Upload-Checksum", "sha256 "+base64.StdEncoding.EncodeToString(sum[:])); rec.Code != 204 {
		t.Fatalf("resume chunk: %d %s", rec.Code, rec.Body)
	}
	if u.count(`SELECT count(*) FROM app.transfers WHERE id=$1 AND state='in_progress' AND bytes_transferred=20`, mustPG(tid)) != 1 {
		t.Fatal("transfer row not in_progress with 20 bytes")
	}
	// Final chunk completes the upload.
	if rec := u.tusPatch(u.masterA, loc, 20, data[20:]); rec.Code != 204 || rec.Header().Get("Upload-Offset") != "30" {
		t.Fatalf("final chunk: %d %s", rec.Code, rec.Body)
	}
	n, err := u.node(u.pContrib, "/report.txt")
	if err != nil || n.Kind != "file" || n.SizeBytes.Int64 != 30 {
		t.Fatalf("node not indexed: %+v %v", n, err)
	}
	if got := u.live(u.pContrib, "/report.txt"); got != data {
		t.Fatalf("content %q", got)
	}
	if u.events(u.pContrib, "file.upload.completed") != 1 || u.events(u.pContrib, "file.upload.started") != 1 {
		t.Fatal("expected exactly one started and one completed event")
	}
	if u.count(`SELECT count(*) FROM audit.events WHERE event_type='file.upload.completed' AND transfer_id=$1`, mustPG(tid)) != 1 {
		t.Fatal("completed event does not carry the transfer id")
	}
	if u.count(`SELECT count(*) FROM app.transfers WHERE id=$1 AND state='completed' AND ended_at IS NOT NULL`, mustPG(tid)) != 1 {
		t.Fatal("transfer not completed")
	}
	if u.stagingFiles() != 0 {
		t.Fatalf("staging not clean: %d files", u.stagingFiles())
	}
	if rec := u.tusReq(u.masterA, "HEAD", loc, nil, 0); rec.Code != 404 {
		t.Fatalf("HEAD after finish: %d", rec.Code)
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("connection reset") }

func TestUploadsCreationWithUploadAndSubfolders(t *testing.T) {
	u := uploadsSetup(t)
	data := "folder upload"
	rec := u.tusReq(u.masterA, "POST", "/uploads/", strings.NewReader(data), int64(len(data)),
		"Upload-Length", strconv.Itoa(len(data)), "Content-Type", "application/offset+octet-stream",
		"Upload-Metadata", uploadsMeta("project_id", u.pFull.IDString(), "filename", "x.txt", "relative_path", "docs/2026"))
	if rec.Code != 201 || rec.Header().Get("Upload-Offset") != strconv.Itoa(len(data)) {
		t.Fatalf("creation-with-upload: %d %s %v", rec.Code, rec.Body, rec.Header())
	}
	if n, err := u.node(u.pFull, "/docs/2026/x.txt"); err != nil || n.SizeBytes.Int64 != int64(len(data)) {
		t.Fatalf("not indexed: %v", err)
	}
	if u.events(u.pFull, "folder.created") != 2 {
		t.Fatalf("expected 2 folder.created, got %d", u.events(u.pFull, "folder.created"))
	}
	// upload_only has create_dirs, contributor too; read-only does not.
	rec = u.tusCreate(u.masterA, 1, "project_id", u.pRO.IDString(), "filename", "x", "relative_path", "a")
	expect(t, rec, 404, "not_found")
	rec = u.tusCreate(u.masterA, 1, "project_id", u.pFull.IDString(), "filename", "x", "relative_path", "../evil")
	expect(t, rec, 400, "validation_failed")
}

func TestUploadsAuthorization(t *testing.T) {
	u := uploadsSetup(t)
	// Another client's project: 404, nothing created.
	rec := u.tusCreate(u.masterB, 5, "project_id", u.pFull.IDString(), "filename", "a.txt")
	expect(t, rec, 404, "not_found")
	if u.count(`SELECT count(*) FROM app.transfers`) != 0 || u.stagingFiles() != 0 {
		t.Fatal("a denied upload left state behind")
	}
	// Read-only grant: no upload permission is 404 too (denials never reveal anything).
	expect(t, u.tusCreate(u.masterA, 5, "project_id", u.pRO.IDString(), "filename", "a.txt"), 404, "not_found")
	// upload_only lacks overwrite: replace is denied, keep_both works.
	expect(t, u.tusCreate(u.masterA, 5, "project_id", u.pUpOnly.IDString(), "filename", "a.txt", "conflict", "replace"), 404, "not_found")
	if rec := u.tusCreate(u.masterA, 5, "project_id", u.pUpOnly.IDString(), "filename", "a.txt", "conflict", "keep_both"); rec.Code != 201 {
		t.Fatalf("upload_only create: %d %s", rec.Code, rec.Body)
	}
	// A folder node of another project is not a destination.
	other := u.uploadsSeed(u.pB, "/b.txt", "b", files.ConflictFail)
	expect(t, u.tusCreate(u.masterA, 5, "project_id", u.pFull.IDString(), "filename", "a.txt", "parent_node_id", ids.String(other.ID)), 404, "not_found")
	// No session, no CSRF, wrong origin.
	anon := u.env.client()
	expect(t, u.tusCreate(anon, 5, "project_id", u.pFull.IDString(), "filename", "a.txt"), 401, "unauthenticated")
	bad := *u.masterA
	bad.csrf = "nope"
	expect(t, u.tusCreate(&bad, 5, "project_id", u.pFull.IDString(), "filename", "a.txt"), 403, "csrf_invalid")
	bad2 := *u.masterA
	bad2.origin = "http://evil.example"
	expect(t, u.tusCreate(&bad2, 5, "project_id", u.pFull.IDString(), "filename", "a.txt"), 403, "origin_invalid")
	// The upload id is bound to its creator: B gets 404 for A's upload (HEAD, PATCH, DELETE).
	rec = u.tusCreate(u.masterA, 5, "project_id", u.pFull.IDString(), "filename", "mine.txt")
	loc := rec.Header().Get("Location")
	if r := u.tusReq(u.masterB, "HEAD", loc, nil, 0); r.Code != 404 {
		t.Fatalf("HEAD by other user: %d", r.Code)
	}
	expect(t, u.tusPatch(u.masterB, loc, 0, "12345"), 404, "not_found")
	expect(t, u.tusReq(u.masterB, "DELETE", loc, nil, 0), 404, "not_found")
	if u.tusOffset(u.masterA, loc) != 0 {
		t.Fatal("owner lost the upload")
	}
	// Garbage ids and a missing Tus-Resumable header.
	expect(t, u.tusReq(u.masterA, "HEAD", "/uploads/../../etc/passwd", nil, 0), 404, "")
	req := httptest.NewRequest("POST", "/uploads/", nil)
	req.Header.Set("Origin", testOrigin)
	req.Header.Set("X-CSRF-Token", u.masterA.csrf)
	req.AddCookie(&http.Cookie{Name: u.masterA.cookie.Name, Value: u.masterA.cookie.Value})
	rr := httptest.NewRecorder()
	u.tus.ServeHTTP(rr, req)
	expect(t, rr, 412, "tus_version")
	// An unknown upload-request link is the uniform 404, with or without a session.
	expect(t, u.tusCreate(anon, 5, "share_token", "abc", "filename", "a.txt"), 404, "not_found")
	expect(t, u.tusCreate(u.masterA, 5, "share_token", "abc", "filename", "a.txt"), 404, "not_found")
}

func TestUploadsQuota(t *testing.T) {
	u := uploadsSetup(t)
	if _, err := u.pool.Exec(context.Background(), `UPDATE app.projects SET quota_bytes=20 WHERE id=$1`, u.pFull.ID); err != nil {
		t.Fatal(err)
	}
	expect(t, u.tusCreate(u.masterA, 30, "project_id", u.pFull.IDString(), "filename", "big.bin"), 409, "quota_exceeded")
	if u.count(`SELECT count(*) FROM app.transfers`) != 0 || u.events(u.pFull, "file.upload.started") != 0 {
		t.Fatal("refused upload recorded state")
	}
	// Open uploads reserve their declared size.
	if rec := u.tusCreate(u.masterA, 15, "project_id", u.pFull.IDString(), "filename", "one.bin"); rec.Code != 201 {
		t.Fatalf("first: %d %s", rec.Code, rec.Body)
	}
	expect(t, u.tusCreate(u.masterA, 15, "project_id", u.pFull.IDString(), "filename", "two.bin"), 409, "quota_exceeded")
	// Existing content counts: fill the project, then even a small upload is refused.
	u.uploadsSeed(u.pContrib, "/seed.bin", strings.Repeat("x", 10), files.ConflictFail)
	if _, err := u.pool.Exec(context.Background(), `UPDATE app.projects SET quota_bytes=12 WHERE id=$1`, u.pContrib.ID); err != nil {
		t.Fatal(err)
	}
	expect(t, u.tusCreate(u.masterA, 5, "project_id", u.pContrib.IDString(), "filename", "more.bin"), 409, "quota_exceeded")
	if rec := u.tusCreate(u.masterA, 2, "project_id", u.pContrib.IDString(), "filename", "fits.bin"); rec.Code != 201 {
		t.Fatalf("fits: %d %s", rec.Code, rec.Body)
	}
}

func TestUploadsLimitsAndNames(t *testing.T) {
	u := uploadsSetup(t)
	if _, err := u.pool.Exec(context.Background(),
		`INSERT INTO app.settings (section, value, version, updated_at) VALUES ('upload', '{"max_file_bytes":10,"denied_extensions":["exe"],"chunk_mib":32,"abandon_after_hours":24,"max_concurrent_uploads":4,"default_conflict":"prompt"}', 1, now())`); err != nil {
		t.Fatal(err)
	}
	rec0 := u.tusCreate(u.masterA, 11, "project_id", u.pFull.IDString(), "filename", "a.txt")
	expect(t, rec0, 413, "file_too_large")
	if d, _ := problemOf(t, rec0)["detail"].(string); d != "That file is too large. Files can be up to 10 bytes." {
		t.Fatalf("file_too_large detail: %q", d)
	}
	rec0 = u.tusCreate(u.masterA, 5, "project_id", u.pFull.IDString(), "filename", "run.EXE")
	expect(t, rec0, 400, "name_invalid")
	if d, _ := problemOf(t, rec0)["detail"].(string); d != "Files of type .exe are not allowed here." {
		t.Fatalf("extension detail: %q", d)
	}
	rec := u.tusCreate(u.masterA, 5, "project_id", u.pFull.IDString(), "filename", "bad:name.txt")
	expect(t, rec, 400, "name_invalid")
	if p := problemOf(t, rec); p["metadata"] == nil {
		t.Fatalf("name_invalid carries no rule: %v", p)
	}
	expect(t, u.tusCreate(u.masterA, 5, "project_id", u.pFull.IDString()), 400, "validation_failed")
	expect(t, u.tusCreate(u.masterA, 5, "project_id", "nope", "filename", "a"), 400, "validation_failed")
	expect(t, u.tusCreate(u.masterA, 5, "project_id", u.pFull.IDString(), "filename", "a", "conflict", "overwrite"), 400, "validation_failed")
	// Overrunning the declared length is refused and not kept.
	rec = u.tusCreate(u.masterA, 5, "project_id", u.pFull.IDString(), "filename", "a.txt")
	loc := rec.Header().Get("Location")
	expect(t, u.tusPatch(u.masterA, loc, 0, "123456"), 413, "file_too_large")
	if u.tusOffset(u.masterA, loc) != 0 {
		t.Fatal("oversized chunk was kept")
	}
	// Checksum mismatch rolls the chunk back.
	rec = u.tusPatch(u.masterA, loc, 0, "123", "Upload-Checksum", "sha256 "+base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if rec.Code != 460 || u.tusOffset(u.masterA, loc) != 0 {
		t.Fatalf("checksum mismatch: %d %s", rec.Code, rec.Body)
	}
	// OPTIONS advertises the extensions.
	opt := u.tusReq(u.masterA, "OPTIONS", "/uploads/", nil, 0)
	if opt.Code != 204 || !strings.Contains(opt.Header().Get("Tus-Extension"), "termination") {
		t.Fatalf("OPTIONS: %d %v", opt.Code, opt.Header())
	}
}

func TestUploadsConflictModes(t *testing.T) {
	u := uploadsSetup(t)
	orig := u.uploadsSeed(u.pContrib, "/a.txt", "original", files.ConflictFail)
	// fail: refused at creation.
	expect(t, u.tusCreate(u.masterA, 3, "project_id", u.pContrib.IDString(), "filename", "a.txt", "conflict", "fail"), 409, "name_conflict")
	expect(t, u.tusCreate(u.masterA, 3, "project_id", u.pContrib.IDString(), "filename", "A.TXT", "conflict", "fail"), 409, "name_conflict") // case-insensitive
	// skip: the file exists, nothing is uploaded.
	expect(t, u.tusCreate(u.masterA, 3, "project_id", u.pContrib.IDString(), "filename", "a.txt", "conflict", "skip"), 409, "skipped")
	if u.count(`SELECT count(*) FROM app.transfers`) != 0 {
		t.Fatal("refused creations left transfers")
	}
	// keep_both: a new node "a (1).txt".
	if rec := u.uploadsAll(u.masterA, u.pContrib, "a.txt", "second", "keep_both"); rec.Code != 204 {
		t.Fatalf("keep_both: %d %s", rec.Code, rec.Body)
	}
	kb, err := u.node(u.pContrib, "/a (1).txt")
	if err != nil || kb.ID == orig.ID {
		t.Fatalf("keep_both node: %+v %v", kb, err)
	}
	if u.live(u.pContrib, "/a.txt") != "original" || u.live(u.pContrib, "/a (1).txt") != "second" {
		t.Fatal("keep_both content wrong")
	}
	// replace: same node id, the old content becomes a version.
	if rec := u.uploadsAll(u.masterA, u.pContrib, "a.txt", "third!", "replace"); rec.Code != 204 {
		t.Fatalf("replace: %d %s", rec.Code, rec.Body)
	}
	rep, err := u.node(u.pContrib, "/a.txt")
	if err != nil || rep.ID != orig.ID || u.live(u.pContrib, "/a.txt") != "third!" {
		t.Fatalf("replace result: %+v %v", rep, err)
	}
	vs, _ := u.svc.ListVersions(context.Background(), orig.ID)
	if len(vs) != 1 {
		t.Fatalf("expected 1 version, got %d", len(vs))
	}
	// A folder in the way is a conflict in every mode.
	_, _ = u.svc.CreateFolder(context.Background(), u.adminActor(), u.pContrib.ID, pgtype.UUID{}, "dir")
	expect(t, u.tusCreate(u.masterA, 3, "project_id", u.pContrib.IDString(), "filename", "dir", "conflict", "keep_both"), 409, "name_conflict")
	// A race: the file appears between create and finish, mode fail -> name_conflict, upload dropped, failure audited.
	rec := u.tusCreate(u.masterA, 3, "project_id", u.pContrib.IDString(), "filename", "race.txt", "conflict", "fail")
	loc := rec.Header().Get("Location")
	u.uploadsSeed(u.pContrib, "/race.txt", "winner", files.ConflictFail)
	expect(t, u.tusPatch(u.masterA, loc, 0, "abc"), 409, "name_conflict")
	if u.events(u.pContrib, "file.upload.failed") != 1 || u.stagingFiles() != 0 {
		t.Fatalf("failure not recorded cleanly: failed=%d staging=%d", u.events(u.pContrib, "file.upload.failed"), u.stagingFiles())
	}
}

func TestUploadsCancel(t *testing.T) {
	u := uploadsSetup(t)
	rec := u.tusCreate(u.masterA, 10, "project_id", u.pFull.IDString(), "filename", "c.txt")
	loc := rec.Header().Get("Location")
	tid := strings.TrimPrefix(loc, "/uploads/")
	if r := u.tusPatch(u.masterA, loc, 0, "12345"); r.Code != 204 {
		t.Fatal(r.Body)
	}
	if u.stagingFiles() != 2 { // data and sidecar
		t.Fatalf("staging files %d", u.stagingFiles())
	}
	if r := u.tusReq(u.masterA, "DELETE", loc, nil, 0); r.Code != 204 {
		t.Fatalf("DELETE: %d %s", r.Code, r.Body)
	}
	if u.events(u.pFull, "file.upload.cancelled") != 1 {
		t.Fatal("file.upload.cancelled not audited")
	}
	if u.stagingFiles() != 0 {
		t.Fatal("staging not removed")
	}
	if u.count(`SELECT count(*) FROM app.transfers WHERE id=$1 AND state='cancelled'`, mustPG(tid)) != 1 {
		t.Fatal("transfer not cancelled")
	}
	expect(t, u.tusReq(u.masterA, "HEAD", loc, nil, 0), 404, "")
	if _, err := u.node(u.pFull, "/c.txt"); err == nil {
		t.Fatal("cancelled upload is visible")
	}
}

func TestUploadsAuditFailureRollsBack(t *testing.T) {
	u := uploadsSetup(t)
	u.writer.fail.Store(true)
	expect(t, u.tusCreate(u.masterA, 5, "project_id", u.pFull.IDString(), "filename", "a.txt"), 503, "audit_unavailable")
	u.writer.fail.Store(false)
	if u.count(`SELECT count(*) FROM app.transfers`) != 0 || u.stagingFiles() != 0 {
		t.Fatal("create is not atomic with its audit event")
	}
	// Cancellation: when the event cannot be written the upload stays.
	rec := u.tusCreate(u.masterA, 5, "project_id", u.pFull.IDString(), "filename", "a.txt")
	loc := rec.Header().Get("Location")
	u.writer.fail.Store(true)
	expect(t, u.tusReq(u.masterA, "DELETE", loc, nil, 0), 503, "audit_unavailable")
	u.writer.fail.Store(false)
	if u.tusOffset(u.masterA, loc) != 0 || u.events(u.pFull, "file.upload.cancelled") != 0 {
		t.Fatal("cancel without audit must not happen")
	}
	// Finish: the storage core's audit write fails, the file is not published, the upload can be retried.
	u.failSvc.Store(true)
	expect(t, u.tusPatch(u.masterA, loc, 0, "hello"), 503, "audit_unavailable")
	u.failSvc.Store(false)
	if _, err := u.node(u.pFull, "/a.txt"); err == nil {
		t.Fatal("file published without its audit event")
	}
	if u.tusOffset(u.masterA, loc) != 5 {
		t.Fatal("staging file lost after a transient failure")
	}
	if rec := u.tusReq(u.masterA, "PATCH", loc, nil, 0, "Upload-Offset", "5", "Content-Type", "application/offset+octet-stream"); rec.Code != 204 {
		t.Fatalf("retry finish: %d %s", rec.Code, rec.Body)
	}
	if u.events(u.pFull, "file.upload.completed") != 1 || u.live(u.pFull, "/a.txt") != "hello" {
		t.Fatal("retry did not complete the upload")
	}
}

func TestUploadsAbandonedPurge(t *testing.T) {
	u := uploadsSetup(t)
	old := u.tusCreate(u.masterA, 10, "project_id", u.pFull.IDString(), "filename", "old.txt").Header().Get("Location")
	fresh := u.tusCreate(u.masterA, 10, "project_id", u.pFull.IDString(), "filename", "fresh.txt").Header().Get("Location")
	u.tusPatch(u.masterA, old, 0, "12345")
	oid := strings.TrimPrefix(old, "/uploads/")
	past := time.Now().Add(-48 * time.Hour)
	for _, name := range []string{oid, oid + ".info"} {
		if err := os.Chtimes(filepath.Join(u.staging, name), past, past); err != nil {
			t.Fatal(err)
		}
	}
	// An orphan data file with no sidecar and no transfer row.
	orphan := ids.New()
	if err := os.WriteFile(filepath.Join(u.staging, orphan), []byte("x"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Join(u.staging, orphan), past, past); err != nil {
		t.Fatal(err)
	}
	n, err := PurgeAbandonedUploads(context.Background(), u.app)
	if err != nil || n != 2 {
		t.Fatalf("purge: %d %v", n, err)
	}
	if u.events(u.pFull, "file.upload.abandoned") != 1 {
		t.Fatal("file.upload.abandoned not audited")
	}
	if u.count(`SELECT count(*) FROM app.transfers WHERE id=$1 AND state='cancelled'`, mustPG(oid)) != 1 {
		t.Fatal("transfer row not cancelled")
	}
	if u.count(`SELECT count(*) FROM audit.events WHERE event_type='file.upload.abandoned' AND transfer_id=$1`, mustPG(oid)) != 1 {
		t.Fatal("abandoned event has no transfer id")
	}
	if u.tusOffset(u.masterA, fresh) != 0 {
		t.Fatal("a fresh upload was purged")
	}
	expect(t, u.tusReq(u.masterA, "HEAD", old, nil, 0), 404, "")
}

func TestUploadsConfig(t *testing.T) {
	u := uploadsSetup(t)
	rec := u.masterA.do("GET", "/uploads/config", nil)
	expect(t, rec, 200, "")
	var cfg map[string]any
	uploadsJSON(t, rec, &cfg)
	if cfg["tus_endpoint"] != "/uploads/" || cfg["chunk_size_bytes"].(float64) != 32<<20 || cfg["max_upload_bytes"] != nil {
		t.Fatalf("config: %v", cfg)
	}
	keys, _ := cfg["metadata_keys"].([]any)
	if len(keys) < 5 {
		t.Fatalf("metadata keys: %v", keys)
	}
	expect(t, u.env.client().do("GET", "/uploads/config", nil), 401, "unauthenticated")
}

func TestUploadsUnavailableWithoutStorage(t *testing.T) {
	e := newEnv(t, "http")
	h := NewUploadHandler(e.app)
	c := e.client()
	e.createUser(userSpec{username: "admin", password: strongPW})
	expect(t, c.login("admin", strongPW), 200, "")
	req := httptest.NewRequest("POST", "/uploads/", nil)
	req.Header.Set("Origin", testOrigin)
	req.Header.Set("X-CSRF-Token", c.csrf)
	req.AddCookie(&http.Cookie{Name: c.cookie.Name, Value: c.cookie.Value})
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	expect(t, rr, 503, "unavailable")
	_ = bytes.MinRead
}

func TestUploadsUploadRequestAnonymous(t *testing.T) {
	u := uploadsSetup(t)
	ctx := context.Background()
	drop, err := u.svc.CreateFolder(ctx, u.adminActor(), u.pFull.ID, pgtype.UUID{}, "drop")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := u.pool.Exec(ctx, `UPDATE app.project_grants SET can_share=true WHERE project_id=$1`, u.pFull.ID); err != nil {
		t.Fatal(err)
	}
	rec := u.masterA.do("POST", "/shares", map[string]any{"node_id": ids.String(drop.ID), "kind": "upload_request", "max_upload_bytes": 10})
	if rec.Code != 201 {
		t.Fatalf("create share: %d %s", rec.Code, rec.Body)
	}
	var cr struct {
		Token string `json:"token"`
		Share struct {
			ID string `json:"id"`
		} `json:"share"`
	}
	uploadsJSON(t, rec, &cr)
	anon := u.client() // no session
	meta := func(name string) []string { return []string{"share_token", cr.Token, "filename", name} }

	// An anonymous upload through the link works and is attributed to the link.
	rec = u.tusCreate(anon, 5, meta("hello.txt")...)
	if rec.Code != 201 {
		t.Fatalf("create %d %s", rec.Code, rec.Body)
	}
	if rec := u.tusPatch(anon, rec.Header().Get("Location"), 0, "hello"); rec.Code != 204 {
		t.Fatalf("patch %d %s", rec.Code, rec.Body)
	}
	if _, err := u.node(u.pFull, "/drop/hello.txt"); err != nil {
		t.Fatalf("file not ingested: %v", err)
	}
	for _, typ := range []string{"file.upload.started", "file.upload.completed"} {
		if n := u.count(`SELECT count(*) FROM audit.events WHERE event_type=$1 AND actor_type='share_link' AND actor_username=$2`, typ, "share:"+cr.Share.ID); n != 1 {
			t.Fatalf("%s with a share_link actor: %d", typ, n)
		}
	}
	// An optional uploader email that is not an address is refused with a reason.
	if rec := u.tusCreate(anon, 5, "share_token", cr.Token, "filename", "mail.txt", "uploader_email", "bad"); rec.Code != 400 || !strings.Contains(rec.Body.String(), "valid email") {
		t.Fatalf("bad uploader_email: %d %s", rec.Code, rec.Body)
	}
	if rec := u.tusCreate(anon, 5, "share_token", cr.Token, "filename", "mail.txt", "uploader_email", "ok@example.test"); rec.Code != 201 {
		t.Fatalf("good uploader_email: %d %s", rec.Code, rec.Body)
	}
	// Limits: the link's per-file cap, no project override, no replacing, other links.
	if rec := u.tusCreate(anon, 11, meta("big.bin")...); rec.Code != 413 {
		t.Fatalf("over the link cap: %d %s", rec.Code, rec.Body)
	}
	if rec := u.tusCreate(anon, 3, "share_token", "nonexistent-token-nonexistent", "filename", "x.txt"); rec.Code != 404 {
		t.Fatalf("unknown link: %d", rec.Code)
	}
	if rec := u.tusCreate(anon, 3, "project_id", u.pFull.IDString(), "filename", "x.txt"); rec.Code != 401 {
		t.Fatalf("anonymous without a link: %d", rec.Code)
	}
	rec = u.tusCreate(anon, 5, meta("hello.txt")...) // same name: kept both, never replaced
	if rec.Code != 201 {
		t.Fatalf("second create %d %s", rec.Code, rec.Body)
	}
	if rec := u.tusPatch(anon, rec.Header().Get("Location"), 0, "other"); rec.Code != 204 {
		t.Fatalf("second patch %d %s", rec.Code, rec.Body)
	}
	if u.live(u.pFull, "/drop/hello.txt") != "hello" {
		t.Fatal("an anonymous upload replaced an existing file")
	}

	// A link revoked while the upload runs is refused at finish.
	rec = u.tusCreate(anon, 6, meta("late.txt")...)
	if rec.Code != 201 {
		t.Fatalf("create %d %s", rec.Code, rec.Body)
	}
	loc := rec.Header().Get("Location")
	if rec := u.tusPatch(anon, loc, 0, "abc"); rec.Code != 204 {
		t.Fatalf("partial patch %d %s", rec.Code, rec.Body)
	}
	if _, err := u.pool.Exec(ctx, `UPDATE app.share_links SET revoked_at=now() WHERE id=$1::uuid`, cr.Share.ID); err != nil {
		t.Fatal(err)
	}
	if rec := u.tusPatch(anon, loc, 3, "def"); rec.Code != 404 {
		t.Fatalf("finish after revocation: %d %s", rec.Code, rec.Body)
	}
	if _, err := u.node(u.pFull, "/drop/late.txt"); err == nil {
		t.Fatal("a file arrived through a revoked link")
	}
	if rec := u.tusCreate(anon, 3, meta("again.txt")...); rec.Code != 404 {
		t.Fatalf("create on a revoked link: %d", rec.Code)
	}
}

// The upload free-space floor follows the `storage` settings section: 5 % by
// default, lowerable by an admin (storage.md section 9).
func TestUploadsDiskFloorFollowsStorageSettings(t *testing.T) {
	u := uploadsSetup(t)
	const gib = uint64(1 << 30)
	free := 4 * gib // 4 % of a 100 GiB filesystem
	u.app.API.core.floor = &diskfloor.Floor{Dir: u.staging, TTL: time.Millisecond, Load: diskfloor.FromDB(u.pool),
		Statfs: func(string) (uint64, uint64, error) { return free, 100 * gib, nil }}
	create := func() *httptest.ResponseRecorder {
		return u.tusCreate(u.masterA, 10, "project_id", u.pFull.IDString(), "filename", "f"+ids.New()[:6]+".bin")
	}
	rec507 := create()
	expect(t, rec507, 507, "insufficient_storage") // default 5 %
	if d, _ := problemOf(t, rec507)["detail"].(string); d == "" {
		t.Fatal("insufficient_storage has no detail")
	}
	set := func(v string) {
		if _, err := u.pool.Exec(context.Background(), `INSERT INTO app.settings (section, value, version, updated_at) VALUES ('storage', $1, 1, now())
			ON CONFLICT (section) DO UPDATE SET value = EXCLUDED.value`, v); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	set(`{"disk_free_floor_percent":2}`)
	if rec := create(); rec.Code != 201 {
		t.Fatalf("2%% floor with 4%% free: %d %s", rec.Code, rec.Body)
	}
	set(`{"disk_free_floor_percent":2,"disk_free_floor_bytes":` + "5368709120" + `}`) // absolute 5 GiB wins
	expect(t, create(), 507, "insufficient_storage")
}
