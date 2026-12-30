// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/diskfloor"
	"github.com/paulmataruso/easyftp/internal/encshare"
	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/mail"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/scan"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

type encSent struct {
	to, template string
	data         map[string]any
}

type encMail struct {
	mu     sync.Mutex
	during func() // runs while an email is being sent
	sent   []encSent
	err    error
}

func (m *encMail) SendNow(_ context.Context, to, template string, data map[string]any) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.during != nil {
		m.during()
	}
	if m.err != nil {
		return m.err
	}
	m.sent = append(m.sent, encSent{to, template, data})
	return nil
}
func (m *encMail) Test(context.Context, string) error                { return nil }
func (m *encMail) Status(context.Context) (mail.Status, error)       { return mail.Status{}, nil }
func (m *encMail) Retry(context.Context, pgtype.UUID) (int64, error) { return 0, nil }
func (m *encMail) SealPassword(string) (string, error)               { return "", nil }

// TestEncryptedShareFlow drives create, unlock and decrypt, the code lockout and
// the ways a link stops working, against a real database.
func TestEncryptedShareFlow(t *testing.T) {
	w := filesSeed(t, false)
	ctx := context.Background()
	pool := w.e.pool
	sql := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	w.e.app.API.d.Clock = func() time.Time { return now }
	mailer := &encMail{}
	w.e.app.API.d.Ext.Mail = mailer

	content := strings.Repeat("secret drawing ", 200_000) // about 3 chunks
	doc := w.put(w.projA, "/tender-plan.txt", content)
	base := "/files/" + ids.String(doc.ID) + "/encrypted-shares"
	body := func(extra map[string]any) map[string]any {
		b := map[string]any{"recipient_email": "Jane@Example.test", "message": "Call me"}
		for k, v := range extra {
			b[k] = v
		}
		return b
	}

	expect(t, w.cMasterA.do("POST", base, body(nil)), 404, "not_found") // no share right
	sql(`UPDATE app.project_grants SET can_share=true WHERE project_id=$1`, w.projA)
	expect(t, w.cMstB.do("POST", base, body(nil)), 404, "not_found")
	noCSRF := *w.cMasterA
	noCSRF.csrf = ""
	expect(t, noCSRF.do("POST", base, body(nil)), 403, "csrf_invalid")
	setEmailConfigured(t, pool, false)
	expect(t, w.cMasterA.do("POST", base, body(nil)), 409, "email_not_configured")
	setEmailConfigured(t, pool, true)
	for _, bad := range []map[string]any{{"recipient_email": "a@b.test, c@d.test"}, {"expires_in_days": 31}, {"max_opens": 101}} {
		expect(t, w.cMasterA.do("POST", base, body(bad)), 400, "validation_failed")
	}
	w.e.app.API.floorOnce.Do(func() {})
	w.e.app.API.floor = &diskfloor.Floor{Statfs: func(string) (uint64, uint64, error) { return 1, 1 << 30, nil }}
	expect(t, w.cMasterA.do("POST", base, body(nil)), 507, "insufficient_storage")
	w.e.app.API.floor = &diskfloor.Floor{Statfs: func(string) (uint64, uint64, error) { return 1 << 40, 1 << 40, nil }}

	type created struct {
		ID, Link, Code string
		EmailSent      bool `json:"email_sent"`
		CodeEmailed    bool `json:"code_emailed"`
	}
	create := func(extra map[string]any) (created, []byte) {
		t.Helper()
		w.e.app.API.limits = newLimiter()
		rec := w.cMasterA.do("POST", base, body(extra))
		expect(t, rec, 201, "")
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Error("create response is cacheable")
		}
		var c created
		if err := json.Unmarshal(rec.Body.Bytes(), &c); err != nil {
			t.Fatal(err)
		}
		m := regexp.MustCompile(`^` + regexp.QuoteMeta(testOrigin) + `/enc/` + c.ID + `#k=([A-Za-z0-9_-]{43})$`).FindStringSubmatch(c.Link)
		if m == nil {
			t.Fatalf("link %q", c.Link)
		}
		key, err := base64.RawURLEncoding.DecodeString(m[1])
		if err != nil {
			t.Fatal(err)
		}
		return c, key
	}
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
	unlock := func(id, code string) *httptest.ResponseRecorder {
		w.e.app.API.limits = newLimiter()
		return anon("POST", "/enc/"+id+"/unlock", map[string]any{"code": code})
	}
	wrong := func(code string) string {
		if code[0] == '0' {
			return "1" + code[1:]
		}
		return "0" + code[1:]
	}

	// No encryption slot is held while the email goes out.
	mailer.during = func() {
		if held := w.e.app.API.encSealing.Load(); held != 0 {
			t.Errorf("encryption slots held during SendNow: %d", held)
		}
	}
	c, key := create(map[string]any{"max_opens": 2, "email_code": true})
	if !c.EmailSent || !c.CodeEmailed || len(mailer.sent) != 2 || mailer.sent[0].to != "jane@example.test" ||
		mailer.sent[0].data["link"] != c.Link || mailer.sent[1].data["code"] != c.Code {
		t.Fatalf("mail: %+v %+v", c, mailer.sent)
	}
	// Neither the key nor the code is anywhere in the database.
	secret := c.Link[strings.Index(c.Link, "#k=")+3:]
	plainCode := strings.ReplaceAll(c.Code, "-", "")
	for _, table := range []string{"app.encrypted_shares", "app.email_outbox", "audit.events"} {
		for _, s := range []string{secret, c.Code, plainCode} {
			if n := w.e.count(`SELECT count(*) FROM `+table+` x WHERE x::text LIKE '%'||$1||'%'`, s); n != 0 {
				t.Errorf("secret stored in %s", table)
			}
		}
	}
	blobPath := w.root + "/encrypted/" + c.ID
	blob, err := os.ReadFile(blobPath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(blob, []byte("secret drawing")) || bytes.Contains(blob, []byte("tender-plan")) {
		t.Fatal("blob holds plaintext")
	}

	// What the recipient sees before the code.
	rec := anon("GET", "/enc/"+c.ID, nil)
	expect(t, rec, 200, "")
	for _, want := range []string{`"filename_known":false`, `"needs_code":true`, `"opens_left":2`, `"sender_name":"Filesmastera"`, `"Call me"`} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("view lacks %s: %s", want, rec.Body)
		}
	}
	for _, hidden := range []string{ids.String(doc.ID), ids.String(w.projA), "tender-plan", "jane@"} {
		if strings.Contains(rec.Body.String(), hidden) {
			t.Errorf("view leaks %s: %s", hidden, rec.Body)
		}
	}
	expect(t, anon("GET", "/enc/"+ids.New(), nil), 404, "not_found")
	expect(t, unlock(ids.New(), c.Code), 404, "not_found")

	// Unlock, then decrypt with the key from the link. Case and hyphen are free.
	rec = unlock(c.ID, strings.ToLower(plainCode))
	expect(t, rec, 200, "")
	if rec.Header().Get("Content-Type") != "application/octet-stream" || !bytes.Equal(rec.Body.Bytes(), blob) {
		t.Fatal("unlock did not return the blob")
	}
	var plain bytes.Buffer
	meta, err := encshare.Decrypt(&plain, rec.Body, key)
	if err != nil || plain.String() != content || meta.Name != "tender-plan.txt" || !strings.HasPrefix(meta.Type, "text/plain") {
		t.Fatalf("decrypt: %v %+v %d", err, meta, plain.Len())
	}

	// Wrong codes: four refusals, then a lock that also refuses the right code.
	for i := range 4 {
		rec = unlock(c.ID, wrong(c.Code))
		expect(t, rec, 400, "enc_wrong_code")
		if want := `"attempts_left":` + string(rune('4'-i)); !strings.Contains(rec.Body.String(), want) {
			t.Errorf("attempt %d: %s", i, rec.Body)
		}
	}
	expect(t, unlock(c.ID, wrong(c.Code)), 429, "enc_locked")
	rec = unlock(c.ID, c.Code)
	expect(t, rec, 429, "enc_locked")
	if rec.Header().Get("Retry-After") == "" {
		t.Error("no Retry-After")
	}
	now = now.Add(encLockFor + time.Second)
	expect(t, unlock(c.ID, wrong(c.Code)), 400, "enc_wrong_code") // the count restarted
	expect(t, unlock(c.ID, c.Code), 200, "")                      // second and last open
	expect(t, unlock(c.ID, c.Code), 410, "enc_used_up")
	expect(t, anon("GET", "/enc/"+c.ID, nil), 410, "enc_used_up")
	if n := w.e.count(`SELECT count(*) FROM audit.events WHERE event_type='file.encrypted_share.opened'`); n < 2 {
		t.Errorf("opened events: %d", n)
	}
	if n := w.e.count(`SELECT count(*) FROM audit.events WHERE event_type='file.encrypted_share.failed'`); n < 6 {
		t.Errorf("failed events: %d", n)
	}

	// The creator's current rights, the kill switch and the audit store.
	c2, _ := create(nil)
	sql(`UPDATE app.project_grants SET can_share=false WHERE project_id=$1`, w.projA)
	expect(t, unlock(c2.ID, c2.Code), 410, "enc_unavailable")
	sql(`UPDATE app.project_grants SET can_share=true WHERE project_id=$1`, w.projA)
	w.kill.tripped = true
	expect(t, unlock(c2.ID, c2.Code), 503, "audit_unavailable")
	w.kill.tripped = false
	w.e.writer.fail.Store(true)
	if rec := unlock(c2.ID, c2.Code); rec.Code == 200 {
		t.Fatal("content served without an audit record")
	}
	w.e.writer.fail.Store(false)
	if n := w.e.count(`SELECT open_count FROM app.encrypted_shares WHERE id=$1`, c2.ID); n != 0 {
		t.Errorf("open counted without audit: %d", n)
	}

	// Owner list and revoke.
	w.e.app.API.limits = newLimiter()
	rec = w.cMasterA.do("GET", base, nil)
	expect(t, rec, 200, "")
	if !strings.Contains(rec.Body.String(), c2.ID) || strings.Contains(rec.Body.String(), c2.Code) || strings.Contains(rec.Body.String(), "#k=") {
		t.Errorf("list: %s", rec.Body)
	}
	if rec := w.cMemberA.do("GET", base, nil); strings.Contains(rec.Body.String(), c2.ID) {
		t.Errorf("another user sees the share: %s", rec.Body)
	}
	revoke := "/encrypted-shares/" + c2.ID + "/revoke"
	expect(t, w.cMemberA.do("POST", revoke, nil), 404, "not_found")
	expect(t, w.cMstB.do("POST", revoke, nil), 404, "not_found")
	expect(t, w.cMasterA.do("POST", revoke, nil), 200, "")
	expect(t, w.cMasterA.do("POST", revoke, nil), 409, "encrypted_share_closed")
	expect(t, unlock(c2.ID, c2.Code), 410, "enc_revoked")
	if _, err := os.Stat(w.root + "/encrypted/" + c2.ID); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("revoked blob still there: %v", err)
	}

	// The creator's live ciphertext is capped.
	c5, _ := create(nil)
	sql(`UPDATE app.encrypted_shares SET cipher_bytes=$2 WHERE id=$1`, c5.ID, int64(encMaxStoredBytes)-100)
	w.e.app.API.limits = newLimiter()
	expect(t, w.cMasterA.do("POST", base, body(nil)), 409, "encrypted_storage_limit")
	// Under the cap before encrypting, over it with the ciphertext overhead: refused at the insert, blob removed.
	sql(`UPDATE app.encrypted_shares SET cipher_bytes=$2 WHERE id=$1`, c5.ID, int64(0))
	held := w.e.count(`SELECT sum(cipher_bytes)::bigint FROM app.encrypted_shares WHERE status IN ('sent','opened') AND blob_deleted_at IS NULL`)
	sql(`UPDATE app.encrypted_shares SET cipher_bytes=$2 WHERE id=$1`, c5.ID, int64(encMaxStoredBytes)-int64(held)-int64(len(content)))
	blobs := func() int {
		e, err := os.ReadDir(w.root + "/encrypted")
		if err != nil {
			t.Fatal(err)
		}
		return len(e)
	}
	before := blobs()
	expect(t, w.cMasterA.do("POST", base, body(nil)), 409, "encrypted_storage_limit")
	if after := blobs(); after != before {
		t.Errorf("refused send left a blob: %d, was %d", after, before)
	}
	// A revoked share no longer counts.
	expect(t, w.cMasterA.do("POST", "/encrypted-shares/"+c5.ID+"/revoke", nil), 200, "")
	create(nil)

	// The scan gate answers for the version that was sent. Once the file holds
	// other content, a clean result for that content says nothing about it.
	set := files.DefaultSettings(true)
	gate := w.e.app.API.d.Ext.Scan
	w.e.app.API.d.Ext.Scan = &scan.Gate{DB: w.e.app.API.d.DB, Settings: files.StaticSettings(set)}
	sql(`UPDATE app.file_nodes SET scan_status='clean' WHERE id=$1`, doc.ID)
	c6, _ := create(nil)
	expect(t, anon("GET", "/enc/"+c6.ID, nil), 200, "")
	sql(`UPDATE app.file_nodes SET sha256=sha256('other'::bytea), version_no=version_no+1 WHERE id=$1`, doc.ID)
	expect(t, anon("GET", "/enc/"+c6.ID, nil), 410, "enc_unavailable")
	expect(t, unlock(c6.ID, c6.Code), 410, "enc_unavailable")
	sql(`UPDATE app.file_nodes SET sha256=$2, version_no=version_no-1 WHERE id=$1`, doc.ID, doc.Sha256)
	expect(t, anon("GET", "/enc/"+c6.ID, nil), 200, "")
	sql(`UPDATE app.file_nodes SET scan_status='pending' WHERE id=$1`, doc.ID)
	expect(t, anon("GET", "/enc/"+c6.ID, nil), 410, "enc_unavailable")
	sql(`UPDATE app.file_nodes SET scan_status='clean' WHERE id=$1`, doc.ID)
	w.e.app.API.d.Ext.Scan = gate

	// A failed email still hands the sender the link and code.
	mailer.err = errors.New("smtp down")
	c3, _ := create(map[string]any{"expires_in_days": 1, "email_code": true})
	mailer.err = nil
	if c3.EmailSent || c3.CodeEmailed || c3.Code == "" {
		t.Fatalf("failed mail: %+v", c3)
	}

	// Expiry, and the sweep that removes dead and orphaned blobs.
	now = now.Add(25 * time.Hour)
	expect(t, anon("GET", "/enc/"+c3.ID, nil), 410, "enc_expired")
	expect(t, unlock(c3.ID, c3.Code), 410, "enc_expired")
	orphan, partial := w.root+"/encrypted/"+ids.New(), w.root+"/encrypted/"+ids.New()+".tmp"
	for _, p := range []string{orphan, partial} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c4, _ := create(nil)
	if _, err := encshare.Sweep(ctx, sqlc.New(pool), w.svc.FS.Root(), now.Add(25*time.Hour)); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{blobPath, w.root + "/encrypted/" + c3.ID, orphan, partial} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("not swept: %s (%v)", p, err)
		}
	}
	if _, err := os.Stat(w.root + "/encrypted/" + c4.ID); err != nil {
		t.Errorf("live blob swept: %v", err)
	}
	expect(t, anon("GET", "/enc/"+c4.ID, nil), 200, "")

	if got := logPath("/api/v1/enc/" + c4.ID + "/unlock"); strings.Contains(got, c4.ID) {
		t.Errorf("id in log path: %s", got)
	}
}
