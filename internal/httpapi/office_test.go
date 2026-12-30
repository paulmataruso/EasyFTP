// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/audit/writer"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/office"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store/authzstore"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// TestOfficeEditAndConvert drives the whole flow against a real database, with a
// stand-in for the Document Server.
func TestOfficeEditAndConvert(t *testing.T) {
	w := filesSeed(t, false)
	ctx := context.Background()
	t.Cleanup(func() {
		_, _ = w.e.pool.Exec(context.Background(), "DELETE FROM app.office_edit_sessions")
		_, _ = w.e.pool.Exec(context.Background(), "DELETE FROM app.conversion_jobs")
	})
	secret := []byte("office-test-secret-office-test-secret")
	const appURL = "http://app:8080"

	// dsJWT signs like the Document Server does.
	dsJWT := func(payload map[string]any) string {
		tok, err := office.SignJWT(secret, map[string]any{"payload": payload}, time.Now(), time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		return "Bearer " + tok
	}
	// fetch is the Document Server downloading one of the app's links.
	fetch := func(link, auth string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", strings.TrimPrefix(link, appURL), nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		rec := httptest.NewRecorder()
		w.e.h.ServeHTTP(rec, req)
		return rec
	}
	var saved, converted string
	ds := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/converter":
			var b map[string]any
			_ = json.NewDecoder(r.Body).Decode(&b)
			src := fetch(b["url"].(string), dsJWT(map[string]any{"url": b["url"]}))
			converted = "pdf of " + src.Body.String()
			_, _ = io.WriteString(rw, `{"endConvert":true,"fileUrl":"http://`+r.Host+`/cache/pdf"}`)
		case "/cache/fail":
			rw.WriteHeader(http.StatusInternalServerError)
		case "/cache/pdf":
			_, _ = io.WriteString(rw, converted)
		default:
			_, _ = io.WriteString(rw, saved)
		}
	}))
	defer ds.Close()

	pool := w.e.pool
	perms := office.DBPerms(pool, authz.Authorizer{Store: authzstore.New(pool)})
	dsc := &office.Client{BaseURL: ds.URL, Secret: secret}
	record := func(ctx context.Context, ev *audit.Event) error { return writer.Record(ctx, pool, ev) }
	staging := filepath.Join(w.root, "staging", "office")
	linkKey := []byte("app-only-link-key-app-only-link-key")
	w.e.app.API.d.Ext.Office = &OfficeDeps{Secret: secret, LinkKey: linkKey, AppURL: appURL, Saver: &office.Saver{
		Sessions: sqlc.New(pool), Files: w.svc, DS: dsc, Perms: perms, Tx: office.PGTx, Record: record, StagingDir: staging}}

	doc := w.put(w.projA, "/report.docx", "original")
	base := "/files/" + ids.String(doc.ID)

	type session struct {
		Mode   string
		Config struct {
			Token    string
			Document struct {
				Key, URL, FileType string
			}
			DocumentType string
			EditorConfig struct{ Mode, CallbackURL string }
		}
	}
	open := func(c *client, path string) session {
		var s session
		rec := c.do("POST", path+"/office-session", nil)
		expect(t, rec, 200, "")
		if err := json.Unmarshal(rec.Body.Bytes(), &s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	first := open(w.cMasterA, base)
	if first.Mode != "edit" || first.Config.EditorConfig.CallbackURL == "" || first.Config.Document.FileType != "docx" || first.Config.DocumentType != "word" {
		t.Fatalf("session: %+v", first)
	}
	if _, err := office.VerifyJWT(secret, first.Config.Token, time.Now()); err != nil {
		t.Fatal("config token:", err)
	}
	link := first.Config.Document.URL

	// Content: only the Document Server, only once, no session needed.
	if rec := fetch(link, ""); rec.Code != 403 {
		t.Fatalf("unsigned download: %d", rec.Code)
	}
	if rec := fetch(link, dsJWT(map[string]any{"url": link})); rec.Code != 200 || rec.Body.String() != "original" {
		t.Fatalf("download: %d %s", rec.Code, rec.Body)
	}
	if rec := fetch(link, dsJWT(map[string]any{"url": link})); rec.Code != 403 {
		t.Fatalf("second download: %d", rec.Code)
	}

	// The Document Server's secret cannot mint a content link.
	forged := appURL + office.ContentPath + office.SignLink(secret, office.Link{Kind: office.LinkContent, NodeID: ids.String(doc.ID)}, time.Now(), time.Minute)
	if rec := fetch(forged, dsJWT(map[string]any{"url": forged})); rec.Code != 403 {
		t.Fatalf("forged link: %d %s", rec.Code, rec.Body)
	}

	// A co-editor shares the key; a viewer (read only project) gets no callback.
	second := open(w.cMemberA, base)
	if second.Config.Document.Key != first.Config.Document.Key {
		t.Fatal("co-editors must share the document key")
	}
	ro := w.put(w.projA2, "/locked.docx", "read only")
	view := open(w.cMasterA, "/files/"+ids.String(ro.ID))
	if view.Mode != "view" || view.Config.EditorConfig.CallbackURL != "" {
		t.Fatalf("read only: %+v", view)
	}
	// Another client's user sees nothing; a signed-in POST still needs CSRF.
	expect(t, w.cMstB.do("POST", base+"/office-session", nil), 404, "not_found")
	noCSRF := *w.cMasterA
	noCSRF.csrf = ""
	expect(t, noCSRF.do("POST", base+"/office-session", nil), 403, "csrf_invalid")

	// The callback: no cookie, no Origin, no CSRF token.
	callback := func(body map[string]any, auth string) *httptest.ResponseRecorder {
		j, _ := json.Marshal(body)
		req := httptest.NewRequest("POST", strings.TrimPrefix(first.Config.EditorConfig.CallbackURL, appURL), strings.NewReader(string(j)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", auth)
		rec := httptest.NewRecorder()
		w.e.h.ServeHTTP(rec, req)
		return rec
	}
	cb := func(status int, extra map[string]any) {
		t.Helper()
		body := map[string]any{"key": first.Config.Document.Key, "status": status}
		for k, v := range extra {
			body[k] = v
		}
		rec := callback(body, dsJWT(body))
		if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != `{"error":0}` {
			t.Fatalf("callback %d: %d %s", status, rec.Code, rec.Body)
		}
	}
	if rec := callback(map[string]any{"status": 2}, "Bearer nonsense"); rec.Code != 403 {
		t.Fatalf("forged callback: %d %s", rec.Code, rec.Body)
	}
	cb(1, map[string]any{"users": []string{w.masterA, w.memberA}})
	status := w.cMasterA.do("GET", base+"/office-session", nil)
	expect(t, status, 200, "")
	if s := status.Body.String(); !strings.Contains(s, `"editing":true`) || !strings.Contains(s, "Filesmembera") || !strings.Contains(s, `"pdf"`) {
		t.Fatalf("status: %s", s)
	}
	list := w.cMasterA.do("GET", "/projects/"+ids.String(w.projA)+"/office-sessions", nil)
	expect(t, list, 200, "")
	if !strings.Contains(list.Body.String(), ids.String(doc.ID)) {
		t.Fatalf("sessions: %s", list.Body)
	}

	// A save that fails for now is answered 503 so that it is retried, and the
	// session stays open.
	fail := map[string]any{"key": first.Config.Document.Key, "status": 2, "url": "http://172.16.0.45/onlyoffice/cache/fail", "filetype": "docx", "users": []string{w.memberA}}
	expect(t, callback(fail, dsJWT(fail)), 503, "unavailable")
	if s := w.cMasterA.do("GET", base+"/office-session", nil).Body.String(); !strings.Contains(s, `"editing":true`) {
		t.Fatalf("lock lost on a transient failure: %s", s)
	}

	saved = "edited text"
	save := map[string]any{"url": "http://172.16.0.45/onlyoffice/cache/x", "filetype": "docx", "users": []string{w.memberA}}
	cb(2, save)
	cb(2, save) // a repeat changes nothing
	n, err := w.svc.Get(ctx, doc.ID)
	if err != nil || n.VersionNo != 2 || n.SizeBytes.Int64 != int64(len(saved)) || n.ModifiedBy != mustPG(w.memberA) {
		t.Fatalf("saved node: %+v %v", n, err)
	}
	if v, err := w.svc.ListVersions(ctx, doc.ID); err != nil || len(v) != 1 {
		t.Fatalf("versions: %d %v", len(v), err)
	}
	for _, typ := range []string{"file.office.opened", "file.office.saved", "file.version.created", "file.upload.completed"} {
		if w.e.count(`SELECT count(*) FROM audit.events WHERE event_type=$1 AND object_id=$2`, typ, doc.ID) == 0 {
			t.Errorf("no %s event", typ)
		}
	}
	if s := w.cMasterA.do("GET", base+"/office-session", nil).Body.String(); !strings.Contains(s, `"editing":false`) {
		t.Fatalf("lock not released: %s", s)
	}
	if third := open(w.cMasterA, base); third.Config.Document.Key == first.Config.Document.Key {
		t.Fatal("the key must change with the content")
	}

	// Conversion: queued by the API, performed by the worker's runner.
	runner := &office.Runner{Jobs: sqlc.New(pool), Files: w.svc, Open: w.svc.OpenFile, DS: dsc, Perms: perms, Tx: office.PGTx,
		Record: record, LinkKey: linkKey, AppURL: appURL, StagingDir: staging}
	img := w.put(w.projA, "/photo.png", pngBytes(t))
	convert := func(id pgtype.UUID) string {
		var j struct{ ID, Status string }
		rec := w.cMasterA.do("POST", "/files/"+ids.String(id)+"/convert", map[string]any{"target": "pdf"})
		expect(t, rec, 202, "")
		_ = json.Unmarshal(rec.Body.Bytes(), &j)
		again := w.cMasterA.do("POST", "/files/"+ids.String(id)+"/convert", map[string]any{"target": "pdf"})
		if !strings.Contains(again.Body.String(), j.ID) {
			t.Fatal("a pending request must return the same job")
		}
		return j.ID
	}
	expect(t, w.cMasterA.do("POST", "/files/"+ids.String(img.ID)+"/convert", map[string]any{"target": "docx"}), 415, "convert_unsupported")
	expect(t, w.cMasterA.do("POST", "/files/"+ids.String(ro.ID)+"/convert", map[string]any{"target": "pdf"}), 404, "not_found")
	jobs := []string{convert(img.ID), convert(doc.ID)}
	for range jobs {
		if ran, err := runner.RunOnce(ctx); err != nil || !ran {
			t.Fatal(ran, err)
		}
	}
	for i, id := range jobs {
		rec := w.cMasterA.do("GET", "/conversions/"+id, nil)
		expect(t, rec, 200, "")
		if !strings.Contains(rec.Body.String(), `"succeeded"`) || !strings.Contains(rec.Body.String(), "result_node_id") {
			t.Fatalf("job %d: %s", i, rec.Body)
		}
	}
	for _, p := range []string{"/photo.pdf", "/report.pdf"} {
		if w.e.count(`SELECT count(*) FROM app.file_nodes WHERE project_id=$1 AND path=$2`, w.projA, p) != 1 {
			t.Errorf("%s missing", p)
		}
	}
	if converted != "pdf of edited text" {
		t.Errorf("converter source: %q", converted)
	}
	l := w.cMasterA.do("GET", base+"/conversions", nil)
	expect(t, l, 200, "")
	if !strings.Contains(l.Body.String(), jobs[1]) {
		t.Fatalf("list: %s", l.Body)
	}
	if err := office.Reap(ctx, sqlc.New(pool), dsc, time.Now()); err != nil {
		t.Fatal(err)
	}

	// Quota. The source passes the request's estimate, the larger result does not.
	setQuota := func(n int64) {
		t.Helper()
		if _, err := pool.Exec(ctx, `UPDATE app.projects SET quota_bytes=$2 WHERE id=$1`, w.projA, n); err != nil {
			t.Fatal(err)
		}
	}
	usage := func() int64 {
		q, err := sqlc.New(pool).UploadsProjectQuota(ctx, w.projA)
		if err != nil {
			t.Fatal(err)
		}
		return q.UsedBytes
	}
	small := w.put(w.projA, "/small.docx", "tiny")
	before := usage()
	setQuota(before + small.SizeBytes.Int64 + 2) // "pdf of tiny" is longer
	jid := convert(small.ID)
	if ran, err := runner.RunOnce(ctx); err != nil || !ran {
		t.Fatal(ran, err)
	}
	if s := w.cMasterA.do("GET", "/conversions/"+jid, nil).Body.String(); !strings.Contains(s, `"quota_exceeded"`) {
		t.Fatalf("job over quota: %s", s)
	}
	if usage() != before || w.e.count(`SELECT count(*) FROM app.file_nodes WHERE project_id=$1 AND path='/small.pdf'`, w.projA) != 0 {
		t.Fatal("an over quota conversion wrote something")
	}
	if _, err := os.Stat(filepath.Join(w.root, "projects")); err == nil {
		_ = filepath.WalkDir(w.root, func(p string, d fs.DirEntry, _ error) error {
			if d != nil && d.Name() == "small.pdf" {
				t.Errorf("output left on disk: %s", p)
			}
			return nil
		})
	}

	// Over quota: an open session can still be joined and saved, a new one cannot start.
	setQuota(usage() + 1)
	open(w.cMasterA, "/files/"+ids.String(small.ID)) // below quota: starts
	setQuota(1)
	open(w.cMemberA, "/files/"+ids.String(small.ID))                       // joins
	expect(t, w.cMasterA.do("POST", base+"/office-session", nil), 200, "") // third's session on the report
	other := w.put(w.projA, "/other.docx", "x")
	expect(t, w.cMasterA.do("POST", "/files/"+ids.String(other.ID)+"/office-session", nil), 409, "quota_exceeded")
	expect(t, w.cMasterA.do("POST", "/files/"+ids.String(other.ID)+"/office-session", map[string]any{"mode": "view"}), 200, "")
}
