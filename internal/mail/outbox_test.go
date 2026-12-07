// SPDX-License-Identifier: AGPL-3.0-only

package mail

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store/storetest"
)

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := storetest.Pool(t)
	clean := func() {
		for _, q := range []string{"DELETE FROM app.email_outbox", "DELETE FROM app.notifications", "DELETE FROM app.settings"} {
			if _, err := pool.Exec(context.Background(), q); err != nil {
				t.Fatal(err)
			}
		}
	}
	clean()
	t.Cleanup(clean)
	return pool
}

func newMailer(pool *pgxpool.Pool, cfg Config) *Mailer {
	return &Mailer{DB: pool, Config: func(context.Context) (Config, error) { return cfg, nil },
		BaseURL: func() string { return "https://files.example.test" },
		Backoff: func(int) time.Duration { return 0 }, MaxAttempts: 3, Log: newTextLogger(io.Discard)}
}

func enq(t *testing.T, pool *pgxpool.Pool, to, key string) bool {
	t.Helper()
	ok, err := Enqueue(context.Background(), pool, Message{To: to, Template: TplPasswordReset, DedupeKey: key,
		Data: map[string]any{"name": "N", "token": "secret-token-123", "expires": "soon"}})
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func count(t *testing.T, pool *pgxpool.Pool, where string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), "SELECT count(*) FROM app.email_outbox WHERE "+where).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestEnqueueIsTransactional(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	tx, _ := pool.BeginTx(ctx, pgx.TxOptions{})
	if _, err := Enqueue(ctx, tx, Message{To: "a@example.test", Template: TplTest}); err != nil {
		t.Fatal(err)
	}
	_ = tx.Rollback(ctx)
	if n := count(t, pool, "true"); n != 0 {
		t.Fatalf("rolled-back enqueue left %d rows", n)
	}
	tx, _ = pool.BeginTx(ctx, pgx.TxOptions{})
	_, _ = Enqueue(ctx, tx, Message{To: "a@example.test", Template: TplTest})
	_ = tx.Commit(ctx)
	if n := count(t, pool, "status='pending'"); n != 1 {
		t.Fatalf("committed enqueue: %d rows", n)
	}
}

func TestEnqueueValidation(t *testing.T) {
	pool := testPool(t)
	for _, m := range []Message{{To: "a@example.test", Template: "nope"}, {To: "not an address", Template: TplTest},
		{To: "a@example.test\r\nBcc: x@y.test", Template: TplTest}} {
		if _, err := Enqueue(context.Background(), pool, m); err == nil {
			t.Errorf("expected error for %+v", m)
		}
	}
}

func TestDedupe(t *testing.T) {
	pool := testPool(t)
	if !enq(t, pool, "a@example.test", "k1") || enq(t, pool, "a@example.test", "k1") {
		t.Fatal("second enqueue with same key must be a no-op")
	}
	if !enq(t, pool, "a@example.test", "k2") || !enq(t, pool, "a@example.test", "") || !enq(t, pool, "a@example.test", "") {
		t.Fatal("distinct and empty keys must insert")
	}
	if n := count(t, pool, "true"); n != 4 {
		t.Fatalf("want 4 rows, got %d", n)
	}
}

func TestSendClearsPayloadAndLogsNoBody(t *testing.T) {
	pool := testPool(t)
	f := newFakeSMTP(t, false)
	m := newMailer(pool, f.config(SecurityStartTLS))
	m.Sender = f.sender()
	var logs strings.Builder
	m.Log = newTextLogger(&logs)
	enq(t, pool, "alice@example.test", "")
	res, err := m.ProcessBatch(context.Background())
	if err != nil || res.Sent != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	msgs := f.messages()
	if len(msgs) != 1 || !strings.Contains(msgs[0].Data, "reset") {
		t.Fatalf("not delivered: %+v", msgs)
	}
	if !strings.Contains(strings.ReplaceAll(msgs[0].Data, "=\r\n", ""), "secret-token-123") {
		t.Error("token must be in the email body")
	}
	var payload string
	_ = pool.QueryRow(context.Background(), "SELECT payload::text FROM app.email_outbox").Scan(&payload)
	if strings.Contains(payload, "secret") {
		t.Errorf("payload retained after send: %s", payload)
	}
	l := logs.String()
	if strings.Contains(l, "secret-token") || strings.Contains(l, "alice@") || !strings.Contains(l, "recipient_domain=example.test") || !strings.Contains(l, "template=password_reset") {
		t.Errorf("log content wrong: %s", l)
	}
}

func TestRetryThenSuccess(t *testing.T) {
	pool := testPool(t)
	f := newFakeSMTP(t, false)
	f.fail(2, "451 greylisted")
	m := newMailer(pool, f.config(SecurityNone))
	enq(t, pool, "a@example.test", "")
	ctx := context.Background()
	for i, want := range []Result{{Retried: 1}, {Retried: 1}, {Sent: 1}} {
		got, err := m.ProcessBatch(ctx)
		if err != nil || got != want {
			t.Fatalf("round %d: got %+v err %v want %+v", i, got, err, want)
		}
	}
	var attempts int
	_ = pool.QueryRow(ctx, "SELECT attempts FROM app.email_outbox").Scan(&attempts)
	if attempts != 3 || count(t, pool, "status='sent'") != 1 {
		t.Fatalf("attempts %d", attempts)
	}
}

func TestBackoffDelaysRetry(t *testing.T) {
	pool := testPool(t)
	f := newFakeSMTP(t, false)
	f.fail(1, "451 later")
	m := newMailer(pool, f.config(SecurityNone))
	m.Backoff = func(int) time.Duration { return time.Hour }
	enq(t, pool, "a@example.test", "")
	if res, _ := m.ProcessBatch(context.Background()); res.Retried != 1 {
		t.Fatalf("%+v", res)
	}
	if res, _ := m.ProcessBatch(context.Background()); res != (Result{}) {
		t.Fatalf("message retried before its backoff elapsed: %+v", res)
	}
	var next time.Time
	_ = pool.QueryRow(context.Background(), "SELECT next_attempt_at FROM app.email_outbox").Scan(&next)
	if time.Until(next) < 59*time.Minute {
		t.Fatalf("next attempt too soon: %v", next)
	}
}

func TestBackoffCurve(t *testing.T) {
	prev := time.Duration(0)
	for a := 1; a <= 10; a++ {
		d := Backoff(a)
		if d < BackoffBase || d > BackoffCap+BackoffCap/10 {
			t.Fatalf("attempt %d: %v out of range", a, d)
		}
		if a <= 4 && d <= prev {
			t.Fatalf("not increasing at %d", a)
		}
		prev = d
	}
	if d := Backoff(1); d > BackoffBase+BackoffBase/10 {
		t.Fatalf("first delay %v", d)
	}
}

func seedAdmin(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	_, err := pool.Exec(context.Background(), `INSERT INTO app.users (id, kind, username, email, display_name, status, security_stamp)
		VALUES ($1,'admin','root','root@example.test','Root','active',$2)`, ids.NewUUID(), ids.NewUUID())
	if err != nil {
		t.Fatal(err)
	}
}

func TestFailsAfterMaxAttemptsAndNotifiesAdmin(t *testing.T) {
	pool := testPool(t)
	storetest.Reset(t, pool)
	seedAdmin(t, pool)
	f := newFakeSMTP(t, false)
	f.fail(100, "451 nope")
	m := newMailer(pool, f.config(SecurityNone)) // MaxAttempts 3
	enq(t, pool, "a@example.test", "")
	for i := 0; i < 5; i++ {
		_, _ = m.ProcessBatch(context.Background())
	}
	if count(t, pool, "status='failed' AND attempts=3 AND last_error LIKE '%451%'") != 1 {
		t.Fatal("message not marked failed after 3 attempts")
	}
	var n int
	_ = pool.QueryRow(context.Background(), "SELECT count(*) FROM app.notifications WHERE type='email_delivery_failed' AND payload::text NOT LIKE '%a@example%'").Scan(&n)
	if n != 1 {
		t.Fatalf("want one admin notification, got %d", n)
	}
	st, _ := m.Status(context.Background())
	if st.Failed != 1 || st.Pending != 0 {
		t.Fatalf("%+v", st)
	}
}

func TestPermanentFailureIsImmediate(t *testing.T) {
	pool := testPool(t)
	f := newFakeSMTP(t, false)
	f.fail(1, "550 no such user")
	m := newMailer(pool, f.config(SecurityNone))
	enq(t, pool, "a@example.test", "")
	if res, _ := m.ProcessBatch(context.Background()); res.Failed != 1 {
		t.Fatalf("%+v", res)
	}
	if count(t, pool, "status='failed' AND attempts=1") != 1 {
		t.Fatal("expected immediate failure")
	}
	// admin retry puts it back
	var id [16]byte
	_ = id
	var rid string
	_ = pool.QueryRow(context.Background(), "SELECT id::text FROM app.email_outbox").Scan(&rid)
	u, _ := ids.Parse(rid)
	n, err := newMailer(pool, Config{}).Retry(context.Background(), u)
	if err != nil || n != 1 || count(t, pool, "status='pending' AND attempts=0") != 1 {
		t.Fatalf("retry: %d %v", n, err)
	}
}

func TestDisabledModeHoldsMessages(t *testing.T) {
	pool := testPool(t)
	m := newMailer(pool, Config{})
	enq(t, pool, "a@example.test", "")
	res, err := m.ProcessBatch(context.Background())
	if err != nil || res != (Result{}) {
		t.Fatalf("%+v %v", res, err)
	}
	st, _ := m.Status(context.Background())
	if st.Configured || st.Message != "Email not configured" || st.Pending != 1 || st.OldestPending == nil {
		t.Fatalf("%+v", st)
	}
	if err := m.Test(context.Background(), "a@example.test"); err == nil {
		t.Fatal("Test must fail when unconfigured")
	}
	// configuring drains the backlog
	f := newFakeSMTP(t, false)
	m.Config = func(context.Context) (Config, error) { return f.config(SecurityNone), nil }
	if res, _ := m.ProcessBatch(context.Background()); res.Sent != 1 {
		t.Fatalf("%+v", res)
	}
}

func TestTestEmail(t *testing.T) {
	pool := testPool(t)
	f := newFakeSMTP(t, false)
	m := newMailer(pool, f.config(SecurityStartTLS))
	m.Sender = f.sender()
	if err := m.Test(context.Background(), "admin@example.test"); err != nil {
		t.Fatal(err)
	}
	if ms := f.messages(); len(ms) != 1 || ms[0].To != "admin@example.test" {
		t.Fatalf("%+v", ms)
	}
	if count(t, pool, "true") != 0 {
		t.Fatal("test email must bypass the outbox")
	}
}

func TestConcurrentWorkersNeverSendTwice(t *testing.T) {
	pool := testPool(t)
	f := newFakeSMTP(t, false)
	const total = 60
	for i := 0; i < total; i++ {
		enq(t, pool, fmt.Sprintf("user%d@example.test", i), "")
	}
	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		m := newMailer(pool, f.config(SecurityNone))
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 6; i++ {
				if _, err := m.ProcessBatch(context.Background()); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	wg.Wait()
	seen := map[string]int{}
	for _, r := range f.messages() {
		seen[r.To]++
	}
	if len(seen) != total {
		t.Fatalf("delivered to %d of %d recipients", len(seen), total)
	}
	for to, n := range seen {
		if n != 1 {
			t.Errorf("%s received %d copies", to, n)
		}
	}
	if count(t, pool, "status='sent'") != total {
		t.Fatal("not all rows marked sent")
	}
}

func TestClaimSkipsLockedAndLeasedRows(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	enq(t, pool, "a@example.test", "")
	enq(t, pool, "b@example.test", "")
	// a transaction holds a row lock: a concurrent claim must skip it instead of waiting
	tx, _ := pool.BeginTx(ctx, pgx.TxOptions{})
	defer func() { _ = tx.Rollback(ctx) }()
	var id string
	if err := tx.QueryRow(ctx, "SELECT id::text FROM app.email_outbox ORDER BY created_at LIMIT 1 FOR UPDATE").Scan(&id); err != nil {
		t.Fatal(err)
	}
	f := newFakeSMTP(t, false)
	m := newMailer(pool, f.config(SecurityNone))
	res, err := m.ProcessBatch(ctx)
	if err != nil || res.Sent != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	// a leased (claimed, crashed) row is not picked up until its lease lapses
	_ = tx.Rollback(ctx)
	_, _ = pool.Exec(ctx, "UPDATE app.email_outbox SET locked_until = now() + interval '1 hour' WHERE status='pending'")
	if res, _ := m.ProcessBatch(ctx); res != (Result{}) {
		t.Fatalf("leased row was claimed: %+v", res)
	}
}

func TestPurgeAfterRetention(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	for _, st := range []string{"sent", "failed", "pending"} {
		_, err := pool.Exec(ctx, `INSERT INTO app.email_outbox (id,to_address,template,payload,status,created_at) VALUES ($1,'a@example.test','test','{}',$2, now() - interval '31 days')`, ids.NewUUID(), st)
		if err != nil {
			t.Fatal(err)
		}
	}
	enq(t, pool, "fresh@example.test", "")
	n, err := newMailer(pool, Config{}).Purge(ctx)
	if err != nil || n != 2 {
		t.Fatalf("purged %d: %v", n, err)
	}
	if count(t, pool, "true") != 2 {
		t.Fatal("old pending and fresh rows must stay")
	}
}

func TestSettingsConfigAndBranding(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	key := []byte("session-key")
	src := SettingsConfig(pool, key)
	if c, err := src(ctx); err != nil || c.Configured() {
		t.Fatalf("no section must mean not configured: %+v %v", c, err)
	}
	enc, _ := SealPassword(key, "pw")
	val, _ := json.Marshal(map[string]any{"enabled": true, "smtp_host": "mail.example.test", "smtp_port": 587,
		"smtp_security": "starttls", "smtp_username": "u", "smtp_password_enc": enc, "from_address": "noreply@example.test"})
	if _, err := pool.Exec(ctx, `INSERT INTO app.settings (section,value,version,updated_at) VALUES ('email',$1,1,now())`, val); err != nil {
		t.Fatal(err)
	}
	c, err := src(ctx)
	if err != nil || !c.Configured() || c.Password != "pw" || c.Username != "u" || c.Security != SecurityStartTLS {
		t.Fatalf("%+v %v", c, err)
	}
	b, err := LoadBranding(ctx, pool, "https://x.example.test/")
	if err != nil || b.CompanyName != "EasyFTP" || b.BaseURL != "https://x.example.test" {
		t.Fatalf("default branding: %+v %v", b, err)
	}
	_, err = pool.Exec(ctx, `INSERT INTO app.branding_state (state, company_name, brand_color, support_email, email_footer) VALUES ('published','Acme','#112233','help@acme.test','Footer')`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = pool.Exec(ctx, "DELETE FROM app.branding_state") }()
	b, _ = LoadBranding(ctx, pool, "https://x.example.test")
	if b.CompanyName != "Acme" || b.Color != "#112233" || !strings.Contains(b.SupportLine, "help@acme.test") || b.Footer != "Footer" {
		t.Fatalf("%+v", b)
	}
}

func newTextLogger(w io.Writer) *slog.Logger {
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelDebug}))
}
