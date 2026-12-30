// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulmataruso/easyftp/internal/esign"
	"github.com/paulmataruso/easyftp/internal/esign/esigntest"
	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
)

// TestSignatureFlow drives create, view, sign and the executed copy, and the
// ways a link stops working, against a real database.
func TestSignatureFlow(t *testing.T) {
	w := filesSeed(t, false)
	ctx := context.Background()
	pool := w.e.pool
	sql := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	cleanMail := func() {
		_, _ = pool.Exec(context.Background(), "DELETE FROM app.email_outbox WHERE template LIKE 'signature%'")
	}
	cleanMail()
	t.Cleanup(cleanMail)

	src := string(esigntest.PDF(2))
	doc := w.put(w.projA, "/contract.pdf", src)
	fake := w.put(w.projA, "/fake.pdf", "not a pdf at all")
	txt := w.put(w.projA, "/notes.txt", "hello")
	ro := w.put(w.projA2, "/locked.pdf", src)
	base := "/files/" + ids.String(doc.ID)
	field := map[string]any{"page": 2, "x": 0.1, "y": 0.7, "w": 0.4, "h": 0.08}
	body := func(f map[string]any) map[string]any {
		return map[string]any{"recipient_email": "Jane@Example.test", "field": f, "message": "Please sign"}
	}

	// Without the grant's share right nothing can be sent outside.
	expect(t, w.cMasterA.do("POST", base+"/signature-requests", body(field)), 404, "not_found")
	sql(`UPDATE app.project_grants SET can_share=true WHERE project_id=$1`, w.projA)
	sql(`UPDATE app.users SET email='sender@example.test' WHERE id=$1`, w.masterA)
	var email []byte
	_ = pool.QueryRow(ctx, `SELECT value FROM app.settings WHERE section='email'`).Scan(&email)
	sql(`DELETE FROM app.settings WHERE section='email'`)
	expect(t, w.cMasterA.do("POST", base+"/signature-requests", body(field)), 409, "email_not_configured")
	if email == nil {
		email = []byte(`{"enabled":true,"smtp_host":"smtp.example.test","smtp_port":587,"from_address":"files@example.test"}`)
	}
	sql(`INSERT INTO app.settings (section, value, version, updated_at) VALUES ('email', $1, 1, now())`, email)

	// A password-required sharing policy rules out bare-token links.
	var sharing []byte
	_ = pool.QueryRow(ctx, `SELECT value FROM app.settings WHERE section='sharing'`).Scan(&sharing)
	sql(`DELETE FROM app.settings WHERE section='sharing'`)
	sql(`INSERT INTO app.settings (section, value, version, updated_at) VALUES ('sharing', '{"require_password":true}', 1, now())`)
	expect(t, w.cMasterA.do("POST", base+"/signature-requests", body(field)), 409, "signing_not_allowed")
	sql(`DELETE FROM app.settings WHERE section='sharing'`)
	if sharing != nil {
		sql(`INSERT INTO app.settings (section, value, version, updated_at) VALUES ('sharing', $1, 1, now())`, sharing)
	}

	// A small file that inflates past the limit is refused to the sender.
	bomb := w.put(w.projA, "/bomb.pdf", string(esigntest.Bomb(esign.MaxDecodeBytes+1<<20)))
	rec0 := w.cMasterA.do("POST", "/files/"+ids.String(bomb.ID)+"/signature-requests",
		body(map[string]any{"page": 1, "x": 0.1, "y": 0.1, "w": 0.3, "h": 0.1}))
	expect(t, rec0, 415, "pdf_unsupported")
	if !strings.Contains(rec0.Body.String(), "decompresses") {
		t.Errorf("unclear refusal: %s", rec0.Body)
	}

	// Creation: permissions, file type and the box.
	expect(t, w.cMstB.do("POST", base+"/signature-requests", body(field)), 404, "not_found")
	expect(t, w.cMasterA.do("POST", "/files/"+ids.String(ro.ID)+"/signature-requests", body(field)), 404, "not_found")
	expect(t, w.cMasterA.do("POST", "/files/"+ids.String(txt.ID)+"/signature-requests", body(field)), 415, "pdf_required")
	expect(t, w.cMasterA.do("POST", "/files/"+ids.String(fake.ID)+"/signature-requests", body(field)), 415, "pdf_unsupported")
	for _, bad := range []map[string]any{
		{"page": 3, "x": 0.1, "y": 0.1, "w": 0.3, "h": 0.1},
		{"page": 1, "x": 0.8, "y": 0.1, "w": 0.3, "h": 0.1},
		{"page": 1, "x": 100, "y": 200, "w": 150, "h": 40},
	} {
		expect(t, w.cMasterA.do("POST", base+"/signature-requests", body(bad)), 400, "validation_failed")
	}
	noCSRF := *w.cMasterA
	noCSRF.csrf = ""
	expect(t, noCSRF.do("POST", base+"/signature-requests", body(field)), 403, "csrf_invalid")

	type request struct {
		ID, Status     string
		RecipientEmail string `json:"recipient_email"`
		SignerName     string `json:"signer_name"`
		SignerIP       string `json:"signer_ip"`
		ResultNodeID   string `json:"result_node_id"`
		CanCancel      bool   `json:"can_cancel"`
	}
	// create sends a request and returns it with the token from the queued e-mail.
	create := func() (request, string, string) {
		t.Helper()
		rec := w.cMasterA.do("POST", base+"/signature-requests", body(field))
		expect(t, rec, 201, "")
		var r request
		if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		var token, to string
		if err := pool.QueryRow(ctx, `SELECT payload->>'token', to_address FROM app.email_outbox WHERE dedupe_key=$1`,
			"signature-request:"+r.ID).Scan(&token, &to); err != nil {
			t.Fatal(err)
		}
		if to != "jane@example.test" || !esign.WellFormed(token) || strings.Contains(rec.Body.String(), token) {
			t.Fatalf("mail to %q, response %s", to, rec.Body)
		}
		return r, token, rec.Body.String()
	}
	// anon is the signer: no cookie, no CSRF token; a browser on the public origin.
	anon := func(method, path string, payload any) *httptest.ResponseRecorder {
		var b []byte
		if payload != nil {
			b, _ = json.Marshal(payload)
		}
		req := httptest.NewRequest(method, "/api/v1"+path, bytes.NewReader(b))
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if method != http.MethodGet {
			req.Header.Set("Origin", testOrigin)
		}
		rec := httptest.NewRecorder()
		w.e.h.ServeHTTP(rec, req)
		return rec
	}
	sign := func(token string, extra map[string]any) *httptest.ResponseRecorder {
		p := map[string]any{"signer_name": "Jane Signer", "signature_kind": "typed", "consent": true}
		for k, v := range extra {
			p[k] = v
		}
		return anon("POST", "/sign/"+token, p)
	}
	executed := func() int {
		return w.e.count(`SELECT count(*) FROM app.file_nodes WHERE project_id=$1 AND name LIKE 'contract (signed)%'`, w.projA)
	}

	r, token, _ := create()
	if r.Status != "sent" || !r.CanCancel {
		t.Fatalf("created: %+v", r)
	}
	if n := w.e.count(`SELECT count(*) FROM app.signature_requests WHERE encode(token_hash,'escape') LIKE '%'||$1||'%'`, token); n != 0 {
		t.Fatal("raw token stored")
	}

	// Unknown tokens.
	other, _, _ := esign.NewToken()
	for _, tok := range []string{other, "short", ids.String(doc.ID)} {
		expect(t, anon("GET", "/sign/"+tok, nil), 404, "not_found")
		expect(t, anon("GET", "/sign/"+tok+"/document", nil), 404, "not_found")
		expect(t, sign(tok, nil), 404, "not_found")
	}

	// View: what the signer needs and nothing internal.
	rec := anon("GET", "/sign/"+token, nil)
	expect(t, rec, 200, "")
	for _, want := range []string{`"jane@example.test"`, `"contract.pdf"`, `"viewed"`, `"page":2`, `"Please sign"`, `"sender_name":"Filesmastera"`} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("view lacks %s: %s", want, rec.Body)
		}
	}
	for _, secret := range []string{ids.String(doc.ID), ids.String(w.projA), ids.String(w.clientA), r.ID, "Project fa1"} {
		if strings.Contains(rec.Body.String(), secret) {
			t.Errorf("view leaks %s: %s", secret, rec.Body)
		}
	}
	expect(t, anon("GET", "/sign/"+token, nil), 200, "")

	// The kill switch closes every public operation.
	w.kill.tripped = true
	for _, res := range []*httptest.ResponseRecorder{anon("GET", "/sign/"+token, nil), anon("GET", "/sign/"+token+"/document", nil),
		sign(token, nil), anon("POST", "/sign/"+token+"/decline", map[string]any{})} {
		expect(t, res, 503, "audit_unavailable")
	}
	w.kill.tripped = false
	w.e.app.API.limits = newLimiter()

	// An attempt already running turns further ones away before any stamping.
	rid, err := ids.Parse(r.ID)
	if err != nil {
		t.Fatal(err)
	}
	w.e.app.API.signBusy.Store(rid.Bytes, struct{}{})
	expect(t, sign(token, nil), 409, "signature_busy")
	w.e.app.API.signBusy.Delete(rid.Bytes)

	// The document is exactly what was sent, even after the file changes.
	if got := anon("GET", "/sign/"+token+"/document", nil); got.Code != 200 || got.Body.String() != src || got.Header().Get("Content-Type") != "application/pdf" {
		t.Fatalf("document: %d %s", got.Code, got.Header())
	}

	// Refused signatures.
	expect(t, sign(token, map[string]any{"consent": false}), 400, "validation_failed")
	expect(t, sign(token, map[string]any{"signer_name": "   "}), 400, "validation_failed")
	expect(t, sign(token, map[string]any{"signer_name": "山田太郎"}), 400, "validation_failed")
	expect(t, sign(token, map[string]any{"signature_kind": "drawn"}), 400, "validation_failed")
	expect(t, sign(token, map[string]any{"signature_kind": "drawn", "signature_image": "data:image/png;base64,aGk="}), 400, "validation_failed")
	foreign := httptest.NewRequest("POST", "/api/v1/sign/"+token, strings.NewReader(`{}`))
	foreign.Header.Set("Content-Type", "application/json")
	foreign.Header.Set("Origin", "https://evil.example")
	frec := httptest.NewRecorder()
	w.e.h.ServeHTTP(frec, foreign)
	expect(t, frec, 403, "origin_invalid")

	// Two signatures at once: exactly one executes.
	w.e.app.API.limits = newLimiter()
	var wg sync.WaitGroup
	results := make([]*httptest.ResponseRecorder, 3)
	for i := range results {
		wg.Add(1)
		go func() { defer wg.Done(); results[i] = sign(token, nil) }()
	}
	wg.Wait()
	wins := 0
	for _, res := range results {
		switch res.Code {
		case 200:
			wins++
		case 410:
			expect(t, res, 410, "signature_signed")
		case 409:
			expect(t, res, 409, "signature_busy")
		default:
			t.Fatalf("sign: %d %s", res.Code, res.Body)
		}
	}
	if wins != 1 || executed() != 1 {
		t.Fatalf("wins %d, executed copies %d", wins, executed())
	}
	expect(t, sign(token, nil), 410, "signature_signed")
	expect(t, anon("GET", "/sign/"+token, nil), 410, "signature_signed")
	expect(t, anon("GET", "/sign/"+token+"/document", nil), 410, "signature_signed")

	// The owner sees the result.
	list := func(path string) []request {
		t.Helper()
		rec := w.cMasterA.do("GET", path, nil)
		expect(t, rec, 200, "")
		var l struct{ Items []request }
		if err := json.Unmarshal(rec.Body.Bytes(), &l); err != nil {
			t.Fatal(err)
		}
		return l.Items
	}
	items := list(base + "/signature-requests")
	if len(items) != 1 || items[0].Status != "signed" || items[0].SignerName != "Jane Signer" || items[0].SignerIP == "" || items[0].ResultNodeID == "" || items[0].CanCancel {
		t.Fatalf("list: %+v", items)
	}
	if got := list("/projects/" + ids.String(w.projA) + "/signature-requests"); len(got) != 1 {
		t.Fatalf("project list: %+v", got)
	}
	expect(t, w.cMstB.do("GET", "/projects/"+ids.String(w.projA)+"/signature-requests", nil), 404, "not_found")
	expect(t, w.cMstB.do("GET", base+"/signature-requests", nil), 404, "not_found")

	signedID, err := ids.Parse(items[0].ResultNodeID)
	if err != nil {
		t.Fatal(err)
	}
	f, node, err := w.svc.OpenFile(ctx, signedID)
	if err != nil {
		t.Fatal(err)
	}
	out, err := esign.ReadLimited(f)
	f.Close()
	if err != nil || node.Path != "/contract (signed).pdf" {
		t.Fatal(node.Path, err)
	}
	if pages, err := esign.Inspect(ctx, out); err != nil || pages != 2 || string(out) == src {
		t.Fatal(pages, err)
	}
	if after, err := w.svc.Get(ctx, doc.ID); err != nil || after.VersionNo != 1 {
		t.Fatal("the source changed")
	}
	// The download through the link was audited, as the anonymous signer.
	if n := w.e.count(`SELECT count(*) FROM audit.events WHERE event_type='file.previewed' AND object_id=$1 AND occurred_at >= $2
		AND actor_type='anonymous' AND metadata->>'signer_email'='jane@example.test' AND metadata->>'request_id'=$3`, doc.ID, w.start, r.ID); n != 1 {
		t.Errorf("document access: %d events", n)
	}
	for _, typ := range []string{"file.signature.requested", "file.signature.viewed", "file.signature.signed"} {
		if n := w.e.count(`SELECT count(*) FROM audit.events WHERE event_type=$1 AND object_id=$2 AND occurred_at >= $3`, typ, doc.ID, w.start); n != 1 {
			t.Errorf("%s: %d events", typ, n)
		}
	}
	if n := w.e.count(`SELECT count(*) FROM audit.events WHERE event_type='file.signature.signed' AND object_id=$1
		AND metadata->>'signer_email'='jane@example.test' AND metadata->>'signer_name'='Jane Signer' AND source_ip IS NOT NULL
		AND actor_type='anonymous'`, doc.ID); n != 1 {
		t.Errorf("signed event lacks the signer details")
	}
	if w.e.count(`SELECT count(*) FROM app.email_outbox WHERE template='signature_signed'`) != 1 {
		t.Error("creator not told")
	}

	// A drawn signature, on a file changed after sending: the sent version is
	// signed, and the copy gets a new name.
	r2, token2, _ := create()
	w.replace(doc, string(esigntest.PDF(1)))
	if got := anon("GET", "/sign/"+token2+"/document", nil); got.Code != 200 || got.Body.String() != src {
		t.Fatalf("changed document: %d", got.Code)
	}
	img := image.NewNRGBA(image.Rect(0, 0, 200, 60))
	for x := range 200 {
		img.Set(x, 30+x%10, color.Black)
	}
	var pngBuf bytes.Buffer
	_ = png.Encode(&pngBuf, img)
	w.e.app.API.limits = newLimiter()
	expect(t, sign(token2, map[string]any{"signer_name": "山田太郎", "signature_kind": "drawn",
		"signature_image": "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBuf.Bytes())}), 200, "")
	if executed() != 2 {
		t.Fatal("second copy missing")
	}

	// Lists name recipients and signers: only the sender, administrators and the
	// client's master see them, not everyone who may download the file.
	for who, c := range map[string]struct {
		cl   *client
		want int
	}{"member": {w.cMemberA, 0}, "admin": {w.cAdmin, 2}, "master": {w.cMasterA, 2}} {
		for _, path := range []string{base + "/signature-requests", "/projects/" + ids.String(w.projA) + "/signature-requests"} {
			rec := c.cl.do("GET", path, nil)
			expect(t, rec, 200, "")
			var l struct{ Items []request }
			if err := json.Unmarshal(rec.Body.Bytes(), &l); err != nil {
				t.Fatal(err)
			}
			if len(l.Items) != c.want {
				t.Errorf("%s %s: %d requests, want %d: %s", who, path, len(l.Items), c.want, rec.Body)
			}
		}
	}

	// From here on the current content is the one-page document.
	field["page"] = 1
	// Cancel.
	r3, token3, _ := create()
	expect(t, w.cMemberA.do("POST", "/signature-requests/"+r3.ID+"/cancel", nil), 404, "not_found")
	expect(t, w.cMasterA.do("POST", "/signature-requests/"+r3.ID+"/cancel", nil), 200, "")
	expect(t, w.cMasterA.do("POST", "/signature-requests/"+r3.ID+"/cancel", nil), 409, "signature_closed")
	expect(t, w.cMasterA.do("POST", "/signature-requests/"+r2.ID+"/cancel", nil), 409, "signature_closed")
	expect(t, sign(token3, nil), 410, "signature_canceled")

	// Decline.
	w.e.app.API.limits = newLimiter()
	_, token4, _ := create()
	expect(t, anon("POST", "/sign/"+token4+"/decline", map[string]any{"reason": "wrong contract"}), 200, "")
	expect(t, sign(token4, nil), 410, "signature_declined")

	// Expiry.
	r5, token5, _ := create()
	if _, err := pool.Exec(ctx, `UPDATE app.signature_requests SET expires_at=$2 WHERE id=$1`, r5.ID, time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	for _, rec := range []*httptest.ResponseRecorder{anon("GET", "/sign/"+token5, nil), anon("GET", "/sign/"+token5+"/document", nil), sign(token5, nil)} {
		expect(t, rec, 410, "signature_expired")
	}
	for _, it := range list(base + "/signature-requests") {
		if it.ID == r5.ID && (it.Status != "expired" || it.CanCancel) {
			t.Fatalf("expired: %+v", it)
		}
	}

	// Quota: nothing is written and the request stays open.
	w.e.app.API.limits = newLimiter()
	_, token6, _ := create()
	if _, err := pool.Exec(ctx, `UPDATE app.projects SET quota_bytes=1 WHERE id=$1`, w.projA); err != nil {
		t.Fatal(err)
	}
	expect(t, sign(token6, nil), 507, "insufficient_storage")
	expect(t, anon("GET", "/sign/"+token6, nil), 200, "")
	if executed() != 2 {
		t.Fatal("over quota signing wrote a file")
	}

	// An administrator can still cancel once the file is gone.
	w.e.app.API.limits = newLimiter()
	r7, token7, _ := create()
	if _, err := pool.Exec(ctx, `UPDATE app.signature_requests SET node_id=$2 WHERE id=$1`, r7.ID, ids.NewUUID()); err != nil {
		t.Fatal(err)
	}
	expect(t, anon("GET", "/sign/"+token7+"/document", nil), 410, "signature_unavailable")
	rec7 := w.cAdmin.do("POST", "/signature-requests/"+r7.ID+"/cancel", nil)
	expect(t, rec7, 200, "")
	if !strings.Contains(rec7.Body.String(), `"canceled"`) {
		t.Errorf("cancel: %s", rec7.Body)
	}

	// The link dies with the creator's right to share.
	if _, err := pool.Exec(ctx, `UPDATE app.clients SET sharing_enabled=false WHERE id=$1`, w.clientA); err != nil {
		t.Fatal(err)
	}
	expect(t, anon("GET", "/sign/"+token6, nil), 410, "signature_unavailable")
	expect(t, anon("GET", "/sign/"+token6+"/document", nil), 410, "signature_unavailable")
	expect(t, sign(token6, nil), 410, "signature_unavailable")
}

func TestSigningPathIsNotLogged(t *testing.T) {
	for in, want := range map[string]string{"/api/v1/sign/secret": "/api/v1/sign/***", "/api/v1/sign/secret/document": "/api/v1/sign/***/document", "/api/v1/meta": "/api/v1/meta"} {
		if got := logPath(in); got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
}

// replace stores new content for a file, keeping the old as a version.
func (w *filesWorld) replace(n files.Node, content string) {
	w.e.t.Helper()
	name := "tus/" + ids.New()
	if err := os.WriteFile(filepath.Join(w.root, "staging", name), []byte(content), 0o640); err != nil {
		w.e.t.Fatal(err)
	}
	if _, err := w.svc.ReplaceFromStaging(context.Background(), n.ID, files.IngestParams{ProjectID: n.ProjectID, Path: n.Path,
		StagingFile: name, Actor: w.actor(w.masterA), TransferID: ids.New()}); err != nil {
		w.e.t.Fatal(err)
	}
}
