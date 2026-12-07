// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/scan"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// ---------------------------------------------------------------- harness

type sharesLockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *sharesLockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *sharesLockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

type sharesSettingsRef struct{ s *files.Settings }

func (r sharesSettingsRef) Load(context.Context) (files.Settings, error) { return *r.s, nil }

type sharesWorld struct {
	t    *testing.T
	e    *env
	svc  *files.Service
	set  *files.Settings
	logs *sharesLockedBuf
	root string
	cid  string // client A
	pid  string // project of client A
	cm   string // client A master
	adm  string
}

var sharesFileTables = []string{"quarantine_items", "file_versions", "trash_items", "recent_items", "stars", "file_nodes", "project_usage", "share_links"}

func sharesNew(t *testing.T, tlsMode string, clam bool) *sharesWorld {
	t.Helper()
	w := &sharesWorld{t: t, logs: &sharesLockedBuf{}}
	set := files.DefaultSettings(clam)
	w.set = &set
	w.e = newEnv(t, tlsMode, func(d *Deps, o *Options) {
		w.root = t.TempDir()
		fs, err := files.OpenFS(w.root)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = fs.Close() })
		w.svc = files.New(d.DB.(files.DB), fs, sharesSettingsRef{w.set}, nil)
		d.Ext.Files = w.svc
		d.Ext.Scan = &scan.Gate{DB: d.DB, Settings: sharesSettingsRef{w.set}}
		d.Log = slog.New(slog.NewJSONHandler(w.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	for _, tbl := range sharesFileTables {
		_, _ = w.e.pool.Exec(context.Background(), "DELETE FROM app."+tbl)
	}
	t.Cleanup(func() { // runs before storetest's reset (LIFO)
		for _, tbl := range sharesFileTables {
			_, _ = w.e.pool.Exec(context.Background(), "DELETE FROM app."+tbl)
		}
	})
	w.e.h = ShareCookieMiddleware(w.e.h)
	w.adm = w.e.createUser(userSpec{username: "root1", password: strongPW})
	w.cid = w.seedClient("Alpha", "alpha")
	w.cm = w.seedClientUser(w.cid, "alpha-master", "master", "master@alpha.test")
	w.pid = w.seedProject("P-A", w.cid)
	w.grant(w.pid, w.cid, true)
	return w
}

func (w *sharesWorld) seedClient(name, code string) string {
	w.t.Helper()
	id := ids.NewUUID()
	if _, err := store.Queries(w.e.pool).CreateClient(context.Background(), sqlc.CreateClientParams{ID: id, Name: name, Code: code,
		AllowedProtocols: []string{}, SharingEnabled: true, UploadRequestsEnabled: true}); err != nil {
		w.t.Fatal(err)
	}
	return ids.String(id)
}

func (w *sharesWorld) seedClientUser(cid, username, role, email string) string {
	w.t.Helper()
	h, err := w.e.hasher.Hash(context.Background(), strongPW)
	if err != nil {
		w.t.Fatal(err)
	}
	id := ids.NewUUID()
	p := sqlc.CreateUserParams{ID: id, Kind: "client", Username: username, DisplayName: username, Status: "active", ClientID: ids.MustParse(cid),
		PasswordHash: pgText(h), AllowedProtocols: []string{}, ClientRole: pgText(role), SecurityStamp: ids.NewUUID()}
	if email != "" {
		p.Email = pgText(email)
	}
	if role == "member" {
		p.MemberAccessMode = pgText("all_client_projects")
	}
	if _, err := store.Queries(w.e.pool).CreateUser(context.Background(), p); err != nil {
		w.t.Fatal(err)
	}
	return ids.String(id)
}

func (w *sharesWorld) seedProject(code, cid string) string {
	w.t.Helper()
	id := ids.NewUUID()
	if _, err := store.Queries(w.e.pool).CreateProject(context.Background(), sqlc.CreateProjectParams{ID: id, Code: code, Name: code,
		PrimaryClientID: ids.MustParse(cid), SharingEnabled: true, StorageKey: ids.NewUUID()}); err != nil {
		w.t.Fatal(err)
	}
	p, err := w.svc.GetProject(context.Background(), id)
	if err != nil {
		w.t.Fatal(err)
	}
	if err := w.svc.EnsureProjectDirs(p.Key); err != nil {
		w.t.Fatal(err)
	}
	return ids.String(id)
}

func (w *sharesWorld) grant(pid, cid string, canShare bool) string {
	w.t.Helper()
	id := ids.New()
	if _, err := w.e.pool.Exec(context.Background(), `INSERT INTO app.project_grants (id, project_id, principal_type, principal_id, profile, can_share, created_by)
		VALUES ($1,$2,'client',$3,'full',$4,$5)`, mustPG(id), mustPG(pid), mustPG(cid), canShare, mustPG(w.adm)); err != nil {
		w.t.Fatal(err)
	}
	return id
}

func (w *sharesWorld) sql(q string, args ...any) {
	w.t.Helper()
	if _, err := w.e.pool.Exec(context.Background(), q, args...); err != nil {
		w.t.Fatal(err)
	}
}

func (w *sharesWorld) actor() files.Actor {
	return files.Actor{UserID: w.adm, Username: "root1", Role: "admin", Source: "web", RequestID: "req-shares"}
}

func (w *sharesWorld) folder(pid, name string) files.Node {
	w.t.Helper()
	n, err := w.svc.CreateFolder(context.Background(), w.actor(), mustPG(pid), pgtype.UUID{}, name)
	if err != nil {
		w.t.Fatal(err)
	}
	return n
}

func (w *sharesWorld) upload(pid, p, content string) files.Node {
	w.t.Helper()
	tid := ids.New()
	staged := w.stage(tid, content)
	r, err := w.svc.IngestFromStaging(context.Background(), files.IngestParams{ProjectID: mustPG(pid), Path: p, StagingFile: staged,
		Actor: w.actor(), Conflict: files.ConflictFail, TransferID: tid})
	if err != nil {
		w.t.Fatalf("upload %s: %v", p, err)
	}
	return r.Node
}

func (w *sharesWorld) stage(name, content string) string {
	w.t.Helper()
	if err := os.WriteFile(filepath.Join(w.root, "staging", "tus", name), []byte(content), 0o640); err != nil {
		w.t.Fatal(err)
	}
	return "tus/" + name
}

// login signs in a seeded user and returns the cookie client.
func (w *sharesWorld) login(username string) *client {
	w.t.Helper()
	c := w.e.client()
	if rec := c.login(username, strongPW); rec.Code != 200 {
		w.t.Fatalf("login %s: %d %s", username, rec.Code, rec.Body)
	}
	return c
}

func sharesJSON[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %d %s: %v", rec.Code, rec.Body, err)
	}
	return v
}

// create creates a share and returns it with its token.
func (w *sharesWorld) create(c *client, body map[string]any) gen.ShareCreated {
	w.t.Helper()
	rec := c.do("POST", "/shares", body)
	if rec.Code != 201 {
		w.t.Fatalf("create share: %d %s", rec.Code, rec.Body)
	}
	return sharesJSON[gen.ShareCreated](w.t, rec)
}

// sharesPub is an anonymous visitor with its own ef_share cookie jar.
type sharesPub struct {
	t  *testing.T
	h  http.Handler
	ip string
	ck *http.Cookie
}

func (w *sharesWorld) pub(ip string) *sharesPub {
	return &sharesPub{t: w.t, h: w.e.h, ip: ip}
}

func (p *sharesPub) do(method, path string, body any, hdr ...string) *httptest.ResponseRecorder {
	p.t.Helper()
	var rd io.Reader = strings.NewReader("")
	if body != nil {
		j, _ := json.Marshal(body)
		rd = bytes.NewReader(j)
	}
	req := httptest.NewRequest(method, "/api/v1"+path, rd)
	req.RemoteAddr = p.ip + ":5000"
	req.Header.Set("Origin", testOrigin)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if p.ck != nil {
		req.AddCookie(&http.Cookie{Name: p.ck.Name, Value: p.ck.Value})
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	p.h.ServeHTTP(rec, req)
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == ShareCookieName {
			p.ck = ck
		}
	}
	return rec
}

func (w *sharesWorld) denied(shareID, reason string) int {
	return w.e.count(`SELECT count(*) FROM audit.events WHERE event_type='share.link.accessed' AND outcome='denied' AND object_id=$1 AND failure_reason=$2`,
		mustPG(shareID), reason)
}

func (w *sharesWorld) events(typ, shareID string) int {
	return w.e.count(`SELECT count(*) FROM audit.events WHERE event_type=$1 AND object_id=$2`, typ, mustPG(shareID))
}

// ------------------------------------------------------------------ tests

func TestSharesLifecycle(t *testing.T) {
	w := sharesNew(t, "http", false)
	docs := w.folder(w.pid, "docs")
	a := w.upload(w.pid, "/docs/a.txt", "alpha content")
	w.upload(w.pid, "/docs/b.txt", "bravo")
	sub := w.folder(w.pid, "other")
	_ = sub
	c := w.login("alpha-master")

	// own creator gets an outbox row for the download notification
	cr := w.create(c, map[string]any{"node_id": ids.String(docs.ID), "kind": "download", "label": "Docs", "password": "hunter2hunter2",
		"notify_on_download": true, "expires_at": time.Now().Add(48 * time.Hour).UTC().Format(time.RFC3339)})
	tok, sid := cr.Token, cr.Share.Id.String()
	if len(tok) < 40 || !strings.HasSuffix(cr.Url, "/s/"+tok) {
		t.Fatalf("token/url: %q %q", tok, cr.Url)
	}
	if cr.Share.Status != gen.ShareStatusActive || !cr.Share.PasswordProtected || cr.Share.Node.FileCount == nil || *cr.Share.Node.FileCount != 2 {
		t.Fatalf("share: %+v", cr.Share)
	}
	if w.events("share.link.created", sid) != 1 {
		t.Fatal("no share.link.created audit")
	}
	if w.e.count(`SELECT count(*) FROM app.share_links WHERE token_hash = sha256($1::bytea)`, []byte(tok)) != 1 {
		t.Fatal("token is not stored as its SHA-256")
	}

	// list, get
	lst := sharesJSON[gen.ShareLinkPage](t, c.do("GET", "/shares", nil))
	if len(lst.Items) != 1 || lst.Items[0].Id != cr.Share.Id {
		t.Fatalf("list: %+v", lst)
	}
	expect(t, c.do("GET", "/shares/"+sid, nil), 200, "")
	expect(t, c.do("GET", "/shares?status=revoked", nil), 200, "")

	// public: protected until unlocked
	v := w.pub("203.0.113.5")
	ps := sharesJSON[gen.PublicShare](t, v.do("GET", "/public/shares/"+tok, nil))
	if !ps.RequiresPassword || ps.Unlocked || ps.Name != "" {
		t.Fatalf("locked view leaks: %+v", ps)
	}
	expect(t, v.do("GET", "/public/shares/"+tok+"/nodes", nil), 404, "not_found")
	expect(t, v.do("POST", "/public/shares/"+tok+"/unlock", gen.UnlockShareRequest{Password: "wrong-wrong"}), 400, "validation_failed")
	rec := v.do("POST", "/public/shares/"+tok+"/unlock", gen.UnlockShareRequest{Password: "hunter2hunter2"})
	expect(t, rec, 200, "")
	ps = sharesJSON[gen.PublicShare](t, rec)
	if !ps.Unlocked || ps.Name != "docs" || ps.FileCount == nil || *ps.FileCount != 2 {
		t.Fatalf("unlocked view: %+v", ps)
	}
	list := sharesJSON[gen.PublicNodeListing](t, v.do("GET", "/public/shares/"+tok+"/nodes", nil))
	if len(list.Items) != 2 || len(list.Breadcrumbs) != 1 || list.Breadcrumbs[0].Name != "docs" {
		t.Fatalf("listing: %+v", list)
	}
	// parent_id outside the subtree is 404
	expect(t, v.do("GET", "/public/shares/"+tok+"/nodes?parent_id="+ids.String(sub.ID), nil), 404, "not_found")

	// download, then a ranged resume that does not count again
	dl := v.do("GET", "/public/shares/"+tok+"/files/"+ids.String(a.ID)+"/content", nil)
	if dl.Code != 200 || dl.Body.String() != "alpha content" {
		t.Fatalf("download: %d %q", dl.Code, dl.Body)
	}
	if !strings.Contains(dl.Header().Get("Content-Disposition"), "a.txt") || dl.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("headers: %v", dl.Header())
	}
	part := v.do("GET", "/public/shares/"+tok+"/files/"+ids.String(a.ID)+"/content", nil, "Range", "bytes=6-")
	if part.Code != 206 || part.Body.String() != "content" {
		t.Fatalf("range: %d %q", part.Code, part.Body)
	}
	if n := w.e.count(`SELECT download_count FROM app.share_links WHERE id=$1`, mustPG(sid)); n != 1 {
		t.Fatalf("download_count %d, want 1", n)
	}
	if w.e.count(`SELECT count(*) FROM audit.events WHERE event_type='file.download.started' AND actor_type='share_link' AND project_id=$1`, mustPG(w.pid)) != 2 ||
		w.e.count(`SELECT count(*) FROM audit.events WHERE event_type='file.download.completed' AND actor_type='share_link' AND project_id=$1`, mustPG(w.pid)) != 2 {
		t.Fatal("download audit events missing")
	}
	if w.e.count(`SELECT count(*) FROM app.email_outbox WHERE template='share_downloaded'`) != 1 {
		t.Fatal("notify.ShareDownloaded not enqueued exactly once")
	}

	// zip of the whole link
	zr := v.do("POST", "/public/shares/"+tok+"/downloads", gen.PublicZipRequest{})
	if zr.Code != 200 || zr.Header().Get("Content-Type") != "application/zip" {
		t.Fatalf("zip: %d %v", zr.Code, zr.Header())
	}
	z, err := zip.NewReader(bytes.NewReader(zr.Body.Bytes()), int64(zr.Body.Len()))
	if err != nil || len(z.File) != 2 || !strings.HasPrefix(z.File[0].Name, "docs/") {
		t.Fatalf("zip contents: %v %v", err, z)
	}
	if w.events("file.download.bulk.started", sid) != 1 {
		t.Fatal("bulk audit missing")
	}

	// accesses sanitised
	acc := sharesJSON[gen.ShareAccessPage](t, c.do("GET", "/shares/"+sid+"/accesses", nil))
	if len(acc.Items) < 3 {
		t.Fatalf("accesses: %+v", acc)
	}
	if strings.Contains(c.do("GET", "/shares/"+sid+"/accesses", nil).Body.String(), "203.0.113.5") {
		t.Fatal("access list leaks the visitor IP")
	}

	// update: password removed, label changed
	up := c.do("PATCH", "/shares/"+sid, map[string]any{"label": "Renamed", "password": ""})
	expect(t, up, 200, "")
	if l := sharesJSON[gen.ShareLink](t, up); l.PasswordProtected || l.Label == nil || *l.Label != "Renamed" {
		t.Fatalf("update: %+v", l)
	}
	if w.events("share.link.updated", sid) != 1 {
		t.Fatal("no share.link.updated audit")
	}

	// revoke: immediate, then 404 everywhere and idempotent
	expect(t, c.do("POST", "/shares/"+sid+"/revoke", gen.RevokeShareRequest{Reason: ptr("done")}), 200, "")
	expect(t, c.do("POST", "/shares/"+sid+"/revoke", gen.RevokeShareRequest{}), 200, "")
	if w.events("share.link.revoked", sid) != 1 {
		t.Fatal("expected exactly one revoke event")
	}
	nv := w.pub("203.0.113.6")
	expect(t, nv.do("GET", "/public/shares/"+tok, nil), 404, "not_found")
	expect(t, nv.do("GET", "/public/shares/"+tok+"/files/"+ids.String(a.ID)+"/content", nil), 404, "not_found")
	if w.denied(sid, "revoked") == 0 {
		t.Fatal("revoked access not audited")
	}
	rl := sharesJSON[gen.ShareLink](t, c.do("GET", "/shares/"+sid, nil))
	if rl.Status != gen.ShareStatusRevoked || rl.RevokeReason == nil || *rl.RevokeReason != "done" {
		t.Fatalf("revoked link: %+v", rl)
	}
}

func TestSharesSingleFileWithoutParent(t *testing.T) {
	w := sharesNew(t, "http", false)
	f := w.upload(w.pid, "/solo.txt", "solo")
	c := w.login("alpha-master")
	cr := w.create(c, map[string]any{"node_id": ids.String(f.ID), "kind": "download"})
	v := w.pub("203.0.113.7")
	l := sharesJSON[gen.PublicNodeListing](t, v.do("GET", "/public/shares/"+cr.Token+"/nodes", nil))
	if len(l.Items) != 1 || l.Items[0].Id != sharesUUIDOf(f.ID) || l.Items[0].Kind != gen.NodeKindFile {
		t.Fatalf("single file listing: %+v", l)
	}
	if rec := v.do("GET", "/public/shares/"+cr.Token+"/files/"+ids.String(f.ID)+"/content", nil); rec.Body.String() != "solo" {
		t.Fatalf("download: %d %q", rec.Code, rec.Body)
	}
	other := w.upload(w.pid, "/other.txt", "x")
	expect(t, v.do("GET", "/public/shares/"+cr.Token+"/files/"+ids.String(other.ID)+"/content", nil), 404, "not_found")
}

func sharesUUIDOf(u pgtype.UUID) gen.Uuid { return gen.Uuid(u.Bytes) }

func TestSharesCreatorPermissionRevoked(t *testing.T) {
	cases := []struct {
		name, reason string
		breakIt      func(w *sharesWorld)
	}{
		{"grant revoked", "creator_permission_lost", func(w *sharesWorld) {
			w.sql(`UPDATE app.project_grants SET revoked_at=now(), revoked_by=$2 WHERE project_id=$1`, mustPG(w.pid), mustPG(w.adm))
		}},
		{"creator suspended", "creator_suspended", func(w *sharesWorld) {
			w.sql(`UPDATE app.users SET status='suspended' WHERE id=$1`, mustPG(w.cm))
		}},
		{"global switch off", "sharing_disabled_global", func(w *sharesWorld) {
			w.sql(`INSERT INTO app.settings (section, value, version, updated_at) VALUES ('sharing', '{"enabled": false}', 1, now())`)
		}},
		{"project switch off", "sharing_disabled_project", func(w *sharesWorld) {
			w.sql(`UPDATE app.projects SET sharing_enabled=false WHERE id=$1`, mustPG(w.pid))
		}},
		{"grant can_share off", "sharing_withheld_by_grant", func(w *sharesWorld) {
			w.sql(`UPDATE app.project_grants SET can_share=false WHERE project_id=$1`, mustPG(w.pid))
		}},
		{"client switch off", "sharing_disabled_client", func(w *sharesWorld) {
			w.sql(`UPDATE app.clients SET sharing_enabled=false WHERE id=$1`, mustPG(w.cid))
		}},
		{"client suspended", "client_inactive", func(w *sharesWorld) {
			w.sql(`UPDATE app.clients SET status='suspended' WHERE id=$1`, mustPG(w.cid))
		}},
		{"shared node deleted", "node_missing", func(w *sharesWorld) {
			w.sql(`DELETE FROM app.file_nodes WHERE project_id=$1`, mustPG(w.pid))
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := sharesNew(t, "http", false)
			docs := w.folder(w.pid, "docs")
			f := w.upload(w.pid, "/docs/a.txt", "alpha")
			c := w.login("alpha-master")
			cr := w.create(c, map[string]any{"node_id": ids.String(docs.ID), "kind": "download"})
			sid := cr.Share.Id.String()
			v := w.pub("203.0.113.8")
			expect(t, v.do("GET", "/public/shares/"+cr.Token, nil), 200, "")
			if rec := v.do("GET", "/public/shares/"+cr.Token+"/files/"+ids.String(f.ID)+"/content", nil); rec.Code != 200 {
				t.Fatalf("baseline download: %d", rec.Code)
			}
			tc.breakIt(w)
			for _, p := range []string{"", "/nodes", "/files/" + ids.String(f.ID) + "/content"} {
				expect(t, v.do("GET", "/public/shares/"+cr.Token+p, nil), 404, "not_found")
			}
			expect(t, v.do("POST", "/public/shares/"+cr.Token+"/downloads", gen.PublicZipRequest{}), 404, "not_found")
			if w.denied(sid, tc.reason) == 0 {
				t.Fatalf("no denied audit with reason %s", tc.reason)
			}
		})
	}
}

func TestSharesExpiredRevokedOverLimit(t *testing.T) {
	w := sharesNew(t, "http", false)
	f := w.upload(w.pid, "/a.txt", "alpha")
	c := w.login("alpha-master")
	mk := func(extra map[string]any) gen.ShareCreated {
		b := map[string]any{"node_id": ids.String(f.ID), "kind": "download"}
		for k, v := range extra {
			b[k] = v
		}
		return w.create(c, b)
	}
	v := w.pub("203.0.113.9")

	exp := mk(map[string]any{"expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)})
	expect(t, v.do("GET", "/public/shares/"+exp.Token, nil), 200, "")
	w.sql(`UPDATE app.share_links SET expires_at = now() - interval '1 minute' WHERE id=$1`, mustPG(exp.Share.Id.String()))
	expect(t, v.do("GET", "/public/shares/"+exp.Token, nil), 404, "not_found")
	if w.denied(exp.Share.Id.String(), "expired") == 0 {
		t.Fatal("expiry not audited")
	}
	if l := sharesJSON[gen.ShareLink](t, c.do("GET", "/shares/"+exp.Share.Id.String(), nil)); l.Status != gen.ShareStatusExpired {
		t.Fatalf("status %s", l.Status)
	}

	rev := mk(nil)
	expect(t, c.do("POST", "/shares/"+rev.Share.Id.String()+"/revoke", gen.RevokeShareRequest{}), 200, "")
	expect(t, v.do("GET", "/public/shares/"+rev.Token, nil), 404, "not_found")

	lim := mk(map[string]any{"max_downloads": 1})
	url := "/public/shares/" + lim.Token + "/files/" + ids.String(f.ID) + "/content"
	expect(t, v.do("GET", url, nil), 200, "")
	expect(t, v.do("GET", url, nil), 404, "not_found")
	if w.denied(lim.Share.Id.String(), "download_limit") == 0 {
		t.Fatal("over-limit not audited")
	}

	// an unknown token is the same 404, audited without a link id
	expect(t, v.do("GET", "/public/shares/"+strings.Repeat("x", 43), nil), 404, "not_found")
	if w.e.count(`SELECT count(*) FROM audit.events WHERE event_type='security.access.denied' AND failure_reason='unknown_share_token'`) == 0 {
		t.Fatal("unknown token not audited")
	}
	// a 404 body is identical for unknown and revoked
	a, b := v.do("GET", "/public/shares/"+rev.Token, nil), v.do("GET", "/public/shares/"+strings.Repeat("y", 43), nil)
	pa, pb := problemOf(t, a), problemOf(t, b)
	delete(pa, "instance")
	delete(pb, "instance")
	if a.Code != b.Code || pa["code"] != pb["code"] || pa["title"] != pb["title"] {
		t.Fatalf("revoked and unknown differ: %v %v", pa, pb)
	}
}

func TestSharesPasswordBruteForce(t *testing.T) {
	w := sharesNew(t, "http", false)
	f := w.upload(w.pid, "/a.txt", "alpha")
	c := w.login("alpha-master")
	cr := w.create(c, map[string]any{"node_id": ids.String(f.ID), "kind": "download", "password": "correct-password"})
	sid := cr.Share.Id.String()
	v := w.pub("203.0.113.10")
	for i := 1; i < sharesMaxAttempts; i++ {
		expect(t, v.do("POST", "/public/shares/"+cr.Token+"/unlock", gen.UnlockShareRequest{Password: "nope-nope-" + string(rune('a'+i))}), 400, "validation_failed")
	}
	last := v.do("POST", "/public/shares/"+cr.Token+"/unlock", gen.UnlockShareRequest{Password: "nope-nope-z"})
	expect(t, last, 429, "share_locked")
	if last.Header().Get("Retry-After") == "" {
		t.Fatal("no Retry-After")
	}
	// even the right password is refused while locked, from any address
	expect(t, v.do("POST", "/public/shares/"+cr.Token+"/unlock", gen.UnlockShareRequest{Password: "correct-password"}), 429, "share_locked")
	expect(t, w.pub("198.51.100.77").do("POST", "/public/shares/"+cr.Token+"/unlock", gen.UnlockShareRequest{Password: "correct-password"}), 429, "share_locked")
	if ps := sharesJSON[gen.PublicShare](t, v.do("GET", "/public/shares/"+cr.Token, nil)); ps.LockedOut == nil || !*ps.LockedOut {
		t.Fatalf("locked_out not reported: %+v", ps)
	}
	if l := sharesJSON[gen.ShareLink](t, c.do("GET", "/shares/"+sid, nil)); l.Status != gen.ShareStatusLocked {
		t.Fatalf("status %s", l.Status)
	}
	if w.events("share.password.failed", sid) != sharesMaxAttempts || w.events("share.link.locked", sid) != 1 {
		t.Fatalf("audit: failed=%d locked=%d", w.events("share.password.failed", sid), w.events("share.link.locked", sid))
	}
	// the lock expires; the right password then unlocks
	w.sql(`UPDATE app.share_links SET locked_at = now() - interval '1 hour' WHERE id=$1`, mustPG(sid))
	expect(t, v.do("POST", "/public/shares/"+cr.Token+"/unlock", gen.UnlockShareRequest{Password: "correct-password"}), 200, "")
	if w.e.count(`SELECT failed_password_attempts FROM app.share_links WHERE id=$1`, mustPG(sid)) != 0 {
		t.Fatal("counter not reset")
	}
}

func TestSharesPerIPRateLimit(t *testing.T) {
	w := sharesNew(t, "http", false)
	v := w.pub("203.0.113.11")
	var limited bool
	for i := 0; i < 400 && !limited; i++ {
		limited = v.do("GET", "/public/shares/"+strings.Repeat("z", 43), nil).Code == 429
	}
	if !limited {
		t.Fatal("no per-IP rate limit on public share reads")
	}
}

func TestSharesEmailOTP(t *testing.T) {
	w := sharesNew(t, "http", false)
	docs := w.folder(w.pid, "docs")
	w.upload(w.pid, "/docs/a.txt", "alpha")
	c := w.login("alpha-master")
	cr := w.create(c, map[string]any{"node_id": ids.String(docs.ID), "kind": "download", "require_email_otp": true, "allowed_email_domains": []string{"partner.test"}})
	sid := cr.Share.Id.String()
	v := w.pub("203.0.113.12")
	base := "/public/shares/" + cr.Token

	if ps := sharesJSON[gen.PublicShare](t, v.do("GET", base, nil)); !ps.RequiresEmailOtp || ps.Unlocked || ps.Name != "" {
		t.Fatalf("view: %+v", ps)
	}
	expect(t, v.do("GET", base+"/nodes", nil), 404, "not_found")
	// a domain that is not allowed still gets 202 but no mail
	expect(t, v.do("POST", base+"/otp", gen.ShareOtpRequest{Email: "eve@evil.test"}), 202, "")
	if w.e.count(`SELECT count(*) FROM app.email_outbox WHERE template='share_email_otp'`) != 0 {
		t.Fatal("mail sent to a disallowed domain")
	}
	expect(t, v.do("POST", base+"/otp", gen.ShareOtpRequest{Email: "bob@partner.test"}), 202, "")
	var payload []byte
	if err := w.e.pool.QueryRow(context.Background(), `SELECT payload FROM app.email_outbox WHERE template='share_email_otp'`).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	var data map[string]any
	_ = json.Unmarshal(payload, &data)
	code, _ := data["code"].(string)
	if len(code) != 6 {
		t.Fatalf("otp payload: %v", data)
	}
	wrong := "000000"
	if code == wrong {
		wrong = "000001"
	}
	expect(t, v.do("POST", base+"/otp/verify", gen.ShareOtpVerify{Email: "bob@partner.test", Code: wrong}), 400, "validation_failed")
	expect(t, v.do("POST", base+"/otp/verify", gen.ShareOtpVerify{Email: "eve@evil.test", Code: code}), 400, "validation_failed")
	rec := v.do("POST", base+"/otp/verify", gen.ShareOtpVerify{Email: "bob@partner.test", Code: code})
	expect(t, rec, 200, "")
	if ps := sharesJSON[gen.PublicShare](t, rec); !ps.Unlocked || ps.Name != "docs" {
		t.Fatalf("after verify: %+v", ps)
	}
	expect(t, v.do("GET", base+"/nodes", nil), 200, "")
	// single use
	expect(t, w.pub("203.0.113.13").do("POST", base+"/otp/verify", gen.ShareOtpVerify{Email: "bob@partner.test", Code: code}), 400, "validation_failed")
	// a cookie from another visitor's jar does not exist: no cookie, no access
	expect(t, w.pub("203.0.113.14").do("GET", base+"/nodes", nil), 404, "not_found")
	if w.events("share.email_otp.sent", sid) != 1 || w.events("share.email_otp.verified", sid) != 1 || w.events("share.email_otp.failed", sid) < 3 {
		t.Fatalf("otp audit: sent=%d verified=%d failed=%d", w.events("share.email_otp.sent", sid), w.events("share.email_otp.verified", sid), w.events("share.email_otp.failed", sid))
	}
	// the OTP code never reaches the audit log
	if w.e.count(`SELECT count(*) FROM audit.events e WHERE to_jsonb(e)::text LIKE '%' || $1 || '%' AND e.event_type LIKE 'share.%'`, code) != 0 {
		t.Fatal("otp code in the audit log")
	}
	// brute force: too many wrong codes are throttled
	var throttled bool
	for i := 0; i < 30 && !throttled; i++ {
		throttled = w.pub("203.0.113.15").do("POST", base+"/otp/verify", gen.ShareOtpVerify{Email: "bob@partner.test", Code: "12345" + string(rune('0'+i%10))}).Code == 429
	}
	if !throttled {
		t.Fatal("otp verification is not rate limited")
	}
}

func TestSharesCookieFlagsPerTLSMode(t *testing.T) {
	for _, tc := range []struct {
		mode   string
		secure bool
	}{{"http", false}, {"acme", true}, {"selfsigned", true}} {
		t.Run(tc.mode, func(t *testing.T) {
			w := sharesNew(t, tc.mode, false)
			f := w.upload(w.pid, "/a.txt", "alpha")
			c := w.login("alpha-master")
			cr := w.create(c, map[string]any{"node_id": ids.String(f.ID), "kind": "download", "password": "correct-password"})
			rec := w.pub("203.0.113.16").do("POST", "/public/shares/"+cr.Token+"/unlock", gen.UnlockShareRequest{Password: "correct-password"})
			expect(t, rec, 200, "")
			// One cookie for the share's API path and one for /uploads/ (tus),
			// with the same signed value and flags.
			var ck, up *http.Cookie
			for _, x := range rec.Result().Cookies() {
				if x.Name != "ef_share" {
					continue
				}
				switch x.Path {
				case "/api/v1/public/shares/" + cr.Token:
					ck = x
				case "/uploads/":
					up = x
				default:
					t.Fatalf("unexpected ef_share path %q", x.Path)
				}
			}
			if ck == nil || up == nil {
				t.Fatalf("want both ef_share cookies, got api=%v uploads=%v", ck != nil, up != nil)
			}
			for _, x := range []*http.Cookie{ck, up} {
				if !x.HttpOnly || x.Secure != tc.secure || x.SameSite != http.SameSiteLaxMode ||
					x.MaxAge <= 0 || x.MaxAge > 3600 || x.Domain != "" || x.Value != ck.Value {
					t.Fatalf("cookie flags: %+v", x)
				}
			}
			// the cookie is bound to the link: a cookie from another link does not unlock this one
			other := w.create(c, map[string]any{"node_id": ids.String(f.ID), "kind": "download", "password": "other-password"})
			pv := &sharesPub{t: t, h: w.e.h, ip: "203.0.113.17", ck: ck}
			expect(t, pv.do("GET", "/public/shares/"+other.Token+"/nodes", nil), 404, "not_found")
			// a tampered cookie does not unlock
			pv.ck = &http.Cookie{Name: "ef_share", Value: ck.Value[:len(ck.Value)-2] + "AA"}
			expect(t, pv.do("GET", "/public/shares/"+cr.Token+"/nodes", nil), 404, "not_found")
			// changing the password voids the old cookie
			pv.ck = ck
			expect(t, pv.do("GET", "/public/shares/"+cr.Token+"/nodes", nil), 200, "")
			expect(t, c.do("PATCH", "/shares/"+cr.Share.Id.String(), map[string]any{"password": "brand-new-password"}), 200, "")
			expect(t, pv.do("GET", "/public/shares/"+cr.Token+"/nodes", nil), 404, "not_found")
		})
	}
}

func TestSharesTokenNeverLoggedOrAudited(t *testing.T) {
	w := sharesNew(t, "http", false)
	docs := w.folder(w.pid, "docs")
	a := w.upload(w.pid, "/docs/a.txt", "alpha")
	c := w.login("alpha-master")
	cr := w.create(c, map[string]any{"node_id": ids.String(docs.ID), "kind": "download", "password": "pw-canary-secret-1", "notify_on_download": true})
	v := w.pub("203.0.113.18")
	base := "/public/shares/" + cr.Token
	v.do("GET", base, nil)
	v.do("POST", base+"/unlock", gen.UnlockShareRequest{Password: "wrong-canary-secret-2"})
	v.do("POST", base+"/unlock", gen.UnlockShareRequest{Password: "pw-canary-secret-1"})
	v.do("GET", base+"/nodes", nil)
	v.do("GET", base+"/files/"+ids.String(a.ID)+"/content", nil)
	v.do("POST", base+"/downloads", gen.PublicZipRequest{})
	c.do("POST", "/shares/"+cr.Share.Id.String()+"/revoke", gen.RevokeShareRequest{})
	v.do("GET", base, nil)

	for _, secret := range []string{cr.Token, "pw-canary-secret-1", "wrong-canary-secret-2"} {
		if strings.Contains(w.logs.String(), secret) {
			t.Fatalf("secret %q in the logs", secret)
		}
		if n := w.e.count(`SELECT count(*) FROM audit.events e WHERE to_jsonb(e)::text LIKE '%' || $1 || '%'`, secret); n != 0 {
			t.Fatalf("secret %q in %d audit rows", secret, n)
		}
	}
	// the token is hashed at rest and the password is an argon2 hash
	if w.e.count(`SELECT count(*) FROM app.share_links WHERE password_hash LIKE '$argon2id$%'`) != 1 {
		t.Fatal("password not stored as argon2id")
	}
}

func TestSharesAuthorizationAndIsolation(t *testing.T) {
	w := sharesNew(t, "http", false)
	f := w.upload(w.pid, "/a.txt", "alpha")
	member := w.seedClientUser(w.cid, "alpha-member", "member", "")
	_ = member
	cb := w.seedClient("Beta", "beta")
	w.seedClientUser(cb, "beta-master", "master", "")
	pb := w.seedProject("P-B", cb)
	w.grant(pb, cb, true)
	fb := w.upload(pb, "/b.txt", "beta")

	am, bm, mem := w.login("alpha-master"), w.login("beta-master"), w.login("alpha-member")
	cr := w.create(mem, map[string]any{"node_id": ids.String(f.ID), "kind": "download"})
	sid := cr.Share.Id.String()

	// B can neither share A's file nor see its link
	expect(t, bm.do("POST", "/shares", map[string]any{"node_id": ids.String(f.ID), "kind": "download"}), 404, "not_found")
	expect(t, bm.do("GET", "/shares/"+sid, nil), 404, "not_found")
	expect(t, bm.do("PATCH", "/shares/"+sid, map[string]any{"label": "x"}), 404, "not_found")
	expect(t, bm.do("POST", "/shares/"+sid+"/revoke", gen.RevokeShareRequest{}), 404, "not_found")
	expect(t, bm.do("GET", "/shares/"+sid+"/accesses", nil), 404, "not_found")
	expect(t, bm.do("GET", "/shares?scope=team", nil), 200, "")
	if l := sharesJSON[gen.ShareLinkPage](t, bm.do("GET", "/shares?scope=team", nil)); len(l.Items) != 0 {
		t.Fatalf("B's team scope sees A's links: %+v", l)
	}
	// capability-gated admin endpoints are 404 for clients
	expect(t, bm.do("GET", "/admin/shares", nil), 404, "not_found")
	expect(t, am.do("POST", "/admin/shares/"+sid+"/revoke", gen.RevokeShareRequest{}), 404, "not_found")

	// A's master sees and manages the member's link; the member cannot see the master's
	if l := sharesJSON[gen.ShareLinkPage](t, am.do("GET", "/shares?scope=team", nil)); len(l.Items) != 1 {
		t.Fatalf("master team scope: %+v", l)
	}
	if l := sharesJSON[gen.ShareLinkPage](t, am.do("GET", "/shares", nil)); len(l.Items) != 0 {
		t.Fatalf("master mine: %+v", l)
	}
	expect(t, am.do("GET", "/shares/"+sid, nil), 200, "")
	expect(t, mem.do("GET", "/shares?scope=team", nil), 404, "not_found")
	expect(t, am.do("PATCH", "/shares/"+sid, map[string]any{"label": "x"}), 404, "not_found") // update: creator or manage_all only
	// nobody shares a file in a project they cannot reach
	expect(t, am.do("POST", "/shares", map[string]any{"node_id": ids.String(fb.ID), "kind": "download"}), 404, "not_found")
	expect(t, am.do("POST", "/shares", map[string]any{"node_id": ids.New(), "kind": "download"}), 404, "not_found")

	// the portal admin manages everything
	adm := w.login("root1")
	if l := sharesJSON[gen.ShareLinkPage](t, adm.do("GET", "/admin/shares", nil)); len(l.Items) != 1 {
		t.Fatalf("admin list: %+v", l)
	}
	expect(t, adm.do("GET", "/admin/shares?q=a.txt", nil), 200, "")
	expect(t, adm.do("GET", "/shares/"+sid+"/accesses", nil), 200, "")
	expect(t, adm.do("POST", "/admin/shares/"+sid+"/revoke", gen.RevokeShareRequest{Reason: ptr("policy")}), 200, "")
	if w.events("share.link.revoked", sid) != 1 {
		t.Fatal("admin revoke not audited")
	}
	expect(t, w.pub("203.0.113.19").do("GET", "/public/shares/"+cr.Token, nil), 404, "not_found")
}

func TestSharesAuditFailureRollsBack(t *testing.T) {
	w := sharesNew(t, "http", false)
	f := w.upload(w.pid, "/a.txt", "alpha")
	c := w.login("alpha-master")
	w.e.writer.fail.Store(true)
	expect(t, c.do("POST", "/shares", map[string]any{"node_id": ids.String(f.ID), "kind": "download"}), 503, "audit_unavailable")
	w.e.writer.fail.Store(false)
	if w.e.count(`SELECT count(*) FROM app.share_links`) != 0 {
		t.Fatal("share created despite the audit failure")
	}
	cr := w.create(c, map[string]any{"node_id": ids.String(f.ID), "kind": "download"})
	sid := cr.Share.Id.String()
	w.e.writer.fail.Store(true)
	expect(t, c.do("PATCH", "/shares/"+sid, map[string]any{"label": "x"}), 503, "audit_unavailable")
	expect(t, c.do("POST", "/shares/"+sid+"/revoke", gen.RevokeShareRequest{}), 503, "audit_unavailable")
	w.e.writer.fail.Store(false)
	if w.e.count(`SELECT count(*) FROM app.share_links WHERE id=$1 AND revoked_at IS NULL AND label IS NULL`, mustPG(sid)) != 1 {
		t.Fatal("update or revoke persisted despite the audit failure")
	}
}

func TestSharesValidationAndPolicy(t *testing.T) {
	w := sharesNew(t, "http", false)
	docs := w.folder(w.pid, "docs")
	f := w.upload(w.pid, "/docs/a.txt", "alpha")
	c := w.login("alpha-master")
	post := func(b map[string]any) *httptest.ResponseRecorder { return c.do("POST", "/shares", b) }
	did, fid := ids.String(docs.ID), ids.String(f.ID)
	expect(t, post(map[string]any{"node_id": fid, "kind": "upload_request"}), 400, "validation_failed") // folders only
	expect(t, post(map[string]any{"node_id": did, "kind": "download", "expires_at": time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)}), 400, "validation_failed")
	expect(t, post(map[string]any{"node_id": did, "kind": "download", "expires_at": time.Now().Add(400 * 24 * time.Hour).UTC().Format(time.RFC3339)}), 400, "validation_failed")
	expect(t, post(map[string]any{"node_id": did, "kind": "download", "password": "short"}), 400, "validation_failed")
	expect(t, post(map[string]any{"node_id": did, "kind": "download", "allowed_email_domains": []string{"not a domain"}}), 400, "validation_failed")
	expect(t, post(map[string]any{"node_id": did, "kind": "download", "max_upload_bytes": 5}), 400, "validation_failed")
	// policy: expiry and password required
	w.sql(`INSERT INTO app.settings (section, value, version, updated_at) VALUES ('sharing', '{"enabled": true, "require_expiry": true, "max_expiry_days": 7, "require_password": true, "allow_upload_requests": false}', 1, now())`)
	expect(t, post(map[string]any{"node_id": did, "kind": "download"}), 400, "validation_failed")
	expect(t, post(map[string]any{"node_id": did, "kind": "download", "expires_at": time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339)}), 400, "validation_failed")
	expect(t, post(map[string]any{"node_id": did, "kind": "download", "password": "long-enough-pw", "expires_at": time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339)}), 201, "")
	expect(t, post(map[string]any{"node_id": did, "kind": "upload_request"}), 409, "sharing_disabled")
	// switches: a visible project with sharing off is a 409
	w.sql(`DELETE FROM app.settings`)
	w.sql(`UPDATE app.projects SET sharing_enabled=false WHERE id=$1`, mustPG(w.pid))
	expect(t, post(map[string]any{"node_id": did, "kind": "download"}), 409, "sharing_disabled")
	w.sql(`UPDATE app.projects SET sharing_enabled=true WHERE id=$1`, mustPG(w.pid))
	w.sql(`UPDATE app.project_grants SET can_share=false WHERE project_id=$1`, mustPG(w.pid))
	expect(t, post(map[string]any{"node_id": did, "kind": "download"}), 404, "not_found")
	w.sql(`UPDATE app.project_grants SET can_share=true WHERE project_id=$1`, mustPG(w.pid))
	w.sql(`UPDATE app.clients SET sharing_enabled=false WHERE id=$1`, mustPG(w.cid))
	expect(t, post(map[string]any{"node_id": did, "kind": "download"}), 409, "sharing_disabled")
}

func TestSharesScanHold(t *testing.T) {
	w := sharesNew(t, "http", true) // ClamAV on: pending files are held (D9)
	docs := w.folder(w.pid, "docs")
	f := w.upload(w.pid, "/docs/a.txt", "alpha")
	c := w.login("alpha-master")
	expect(t, c.do("POST", "/shares", map[string]any{"node_id": ids.String(f.ID), "kind": "download"}), 409, "scan_hold")
	cr := w.create(c, map[string]any{"node_id": ids.String(docs.ID), "kind": "download"})
	v := w.pub("203.0.113.20")
	l := sharesJSON[gen.PublicNodeListing](t, v.do("GET", "/public/shares/"+cr.Token+"/nodes", nil))
	if len(l.Items) != 1 || l.Items[0].DownloadBlockedReason == nil {
		t.Fatalf("blocked reason missing: %+v", l)
	}
	expect(t, v.do("GET", "/public/shares/"+cr.Token+"/files/"+ids.String(f.ID)+"/content", nil), 409, "scan_hold")
	expect(t, v.do("POST", "/public/shares/"+cr.Token+"/downloads", gen.PublicZipRequest{}), 404, "not_found")
	if w.e.count(`SELECT download_count FROM app.share_links WHERE id=$1`, mustPG(cr.Share.Id.String())) != 0 {
		t.Fatal("a held file counted as a download")
	}
	w.sql(`UPDATE app.file_nodes SET scan_status='clean' WHERE id=$1`, f.ID)
	expect(t, v.do("GET", "/public/shares/"+cr.Token+"/files/"+ids.String(f.ID)+"/content", nil), 200, "")
}

func TestSharesUploadRequest(t *testing.T) {
	w := sharesNew(t, "http", false)
	drop := w.folder(w.pid, "drop")
	f := w.upload(w.pid, "/secret.txt", "secret")
	_ = f
	c := w.login("alpha-master")
	cr := w.create(c, map[string]any{"node_id": ids.String(drop.ID), "kind": "upload_request", "max_upload_bytes": 1000, "password": "drop-password"})
	if cr.Share.Kind != gen.ShareKindUploadRequest || cr.Share.MaxUploadBytes == nil || *cr.Share.MaxUploadBytes != 1000 {
		t.Fatalf("share: %+v", cr.Share)
	}
	v := w.pub("203.0.113.21")
	base := "/public/shares/" + cr.Token
	ps := sharesJSON[gen.PublicShare](t, v.do("GET", base, nil))
	if ps.Kind != gen.ShareKindUploadRequest || ps.Unlocked {
		t.Fatalf("view: %+v", ps)
	}
	// an upload-request link never lists or reads anything
	expect(t, v.do("POST", base+"/unlock", gen.UnlockShareRequest{Password: "drop-password"}), 200, "")
	expect(t, v.do("GET", base+"/nodes", nil), 404, "not_found")
	expect(t, v.do("POST", base+"/downloads", gen.PublicZipRequest{}), 404, "not_found")
	expect(t, v.do("GET", base+"/files/"+ids.String(f.ID)+"/content", nil), 404, "not_found")

	srv := w.e.app.API
	// locked until the cookie is presented
	if _, _, err := srv.ShareUploadAuthorizer(context.Background(), cr.Token, "/"); err == nil {
		t.Fatal("authorizer accepted a protected link without the unlock cookie")
	}
	ctx := WithShareCookie(context.Background(), v.ck.Value)
	pid, actor, err := srv.ShareUploadAuthorizer(ctx, cr.Token, "sub/dir")
	if err != nil || pid != w.pid || actor.Source != "share" || actor.UserID != "" || !strings.HasPrefix(actor.Username, "share:") {
		t.Fatalf("authorizer: %q %+v %v", pid, actor, err)
	}
	tg, err := srv.ShareUploadTarget(ctx, cr.Token, "sub/dir")
	if err != nil || tg.Path != "/drop/sub/dir" || tg.MaxUploadBytes != 1000 || tg.ShareID != cr.Share.Id.String() {
		t.Fatalf("target: %+v %v", tg, err)
	}
	if _, _, err := srv.ShareUploadAuthorizer(ctx, cr.Token, "../secret"); err == nil {
		t.Fatal("authorizer accepted a path outside the shared folder")
	}
	// a download link is not an upload target
	dl := w.create(c, map[string]any{"node_id": ids.String(drop.ID), "kind": "download"})
	if _, _, err := srv.ShareUploadAuthorizer(context.Background(), dl.Token, ""); err == nil {
		t.Fatal("download link accepted as an upload target")
	}
	// the creator losing upload ends it
	w.sql(`UPDATE app.project_grants SET revoked_at=now(), revoked_by=$2 WHERE project_id=$1`, mustPG(w.pid), mustPG(w.adm))
	if _, _, err := srv.ShareUploadAuthorizer(ctx, cr.Token, ""); err == nil {
		t.Fatal("authorizer accepted a link whose creator lost access")
	}
}
