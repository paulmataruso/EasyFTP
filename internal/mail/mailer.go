// SPDX-License-Identifier: AGPL-3.0-only

package mail

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// Delivery policy.
const (
	DefaultMaxAttempts = 8
	BackoffBase        = time.Minute
	BackoffCap         = time.Hour
	RetentionDays      = 30
	leaseSeconds       = 180
	batchSize          = 20
)

// Backoff is the wait after the nth failed attempt: 1m, 2m, 4m ... capped at 1h, plus up to 10% jitter.
func Backoff(attempt int) time.Duration {
	d := BackoffBase
	for i := 1; i < attempt && d < BackoffCap; i++ {
		d *= 2
	}
	if d > BackoffCap {
		d = BackoffCap
	}
	return d + time.Duration(rand.Int64N(int64(d)/10+1))
}

// Mailer drains the outbox. Run ProcessBatch from the worker; any number of workers may run it.
type Mailer struct {
	DB          sqlc.DBTX
	Config      ConfigSource
	BaseURL     func() string // configured public URL; links in messages are built from it
	Sender      *Sender
	Log         *slog.Logger
	MaxAttempts int
	// Backoff overrides the retry delay (tests).
	Backoff func(attempt int) time.Duration
}

func (m *Mailer) max() int {
	if m.MaxAttempts > 0 {
		return m.MaxAttempts
	}
	return DefaultMaxAttempts
}

func (m *Mailer) log() *slog.Logger {
	if m.Log != nil {
		return m.Log
	}
	return slog.Default()
}

func (m *Mailer) branding(ctx context.Context) (Branding, error) {
	base := ""
	if m.BaseURL != nil {
		base = m.BaseURL()
	}
	return LoadBranding(ctx, m.DB, base)
}

// Result counts one ProcessBatch run.
type Result struct{ Sent, Retried, Failed int }

// ProcessBatch claims due messages and sends them. With SMTP unconfigured it does nothing and the
// outbox keeps holding messages.
func (m *Mailer) ProcessBatch(ctx context.Context) (Result, error) {
	var res Result
	cfg, err := m.Config(ctx)
	if err != nil {
		return res, err
	}
	if !cfg.Configured() {
		return res, nil
	}
	q := sqlc.New(m.DB)
	rows, err := q.ClaimEmails(ctx, sqlc.ClaimEmailsParams{LeaseSeconds: leaseSeconds, Batch: batchSize})
	if err != nil || len(rows) == 0 {
		return res, err
	}
	b, err := m.branding(ctx)
	if err != nil {
		return res, err
	}
	for _, r := range rows {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		serr := m.deliver(ctx, cfg, b, r)
		attrs := []any{"template", r.Template, "recipient_domain", Domain(r.ToAddress), "attempt", r.Attempts}
		var perm *PermanentError
		switch {
		case serr == nil:
			if err := q.MarkEmailSent(ctx, r.ID); err != nil {
				return res, err
			}
			res.Sent++
			m.log().Info("email sent", attrs...)
		case errors.As(serr, &perm) || int(r.Attempts) >= m.max():
			msg := errText(serr)
			if err := q.FailEmail(ctx, sqlc.FailEmailParams{ID: r.ID, LastError: pgText(msg)}); err != nil {
				return res, err
			}
			res.Failed++
			m.log().Warn("email failed permanently", append(attrs, "error", msg)...)
			m.raiseFailure(ctx, q, r)
		default:
			msg := errText(serr)
			bo := m.Backoff
			if bo == nil {
				bo = Backoff
			}
			next := time.Now().Add(bo(int(r.Attempts)))
			if err := q.RescheduleEmail(ctx, sqlc.RescheduleEmailParams{ID: r.ID, NextAttemptAt: tstz(next), LastError: pgText(msg)}); err != nil {
				return res, err
			}
			res.Retried++
			m.log().Warn("email attempt failed, will retry", append(attrs, "error", msg)...)
		}
	}
	return res, nil
}

func (m *Mailer) deliver(ctx context.Context, cfg Config, b Branding, r sqlc.ClaimEmailsRow) error {
	var data map[string]any
	if err := json.Unmarshal(r.Payload, &data); err != nil {
		return &PermanentError{errors.New("payload is not valid")}
	}
	out, err := Render(r.Template, b, data)
	if err != nil {
		return &PermanentError{fmt.Errorf("render: %w", err)}
	}
	return m.sender().Send(ctx, cfg, Outgoing{To: r.ToAddress, Subject: out.Subject, Text: out.Text, HTML: out.HTML})
}

func (m *Mailer) sender() *Sender {
	if m.Sender != nil {
		return m.Sender
	}
	return &Sender{}
}

// errText keeps the error short and free of message content (SMTP errors carry server text only).
func errText(err error) string {
	s := strings.Join(strings.Fields(err.Error()), " ")
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}

// raiseFailure puts an in-app notification in front of every active admin.
func (m *Mailer) raiseFailure(ctx context.Context, q *sqlc.Queries, r sqlc.ClaimEmailsRow) {
	admins, err := q.ListAdminRecipients(ctx)
	if err != nil {
		m.log().Error("email failure notification lookup failed", "err", err)
		return
	}
	payload, _ := json.Marshal(map[string]any{"outbox_id": ids.String(r.ID), "template": r.Template, "recipient_domain": Domain(r.ToAddress)})
	for _, a := range admins {
		if err := q.InsertNotification(ctx, sqlc.InsertNotificationParams{ID: ids.NewUUID(), UserID: a.ID, Type: "email_delivery_failed", Payload: payload}); err != nil {
			m.log().Error("email failure notification failed", "err", err)
		}
	}
}

// Purge deletes sent and failed messages older than the retention period.
func (m *Mailer) Purge(ctx context.Context) (int64, error) {
	return sqlc.New(m.DB).PurgeEmailOutbox(ctx, tstz(time.Now().AddDate(0, 0, -RetentionDays)))
}

// SendNow renders and sends one message without the outbox, for content that
// must never be stored (a link holding an encryption key). There is no retry:
// the caller learns whether the SMTP server took it.
func (m *Mailer) SendNow(ctx context.Context, to, template string, data map[string]any) error {
	cfg, err := m.Config(ctx)
	if err != nil {
		return err
	}
	if !cfg.Configured() {
		return ErrNotConfigured
	}
	b, err := m.branding(ctx)
	if err != nil {
		return err
	}
	out, err := Render(template, b, data)
	if err != nil {
		return err
	}
	return m.sender().Send(ctx, cfg, Outgoing{To: to, Subject: out.Subject, Text: out.Text, HTML: out.HTML})
}

// ErrNotConfigured is returned by Test when no sendable SMTP settings are saved. Its text is shown to administrators as is.
var ErrNotConfigured = errors.New("Email isn't set up yet. Fill in the server details and save them first.") //nolint:staticcheck

// Test sends a test email immediately (sendTestEmail), bypassing the outbox.
func (m *Mailer) Test(ctx context.Context, to string) error {
	cfg, err := m.Config(ctx)
	if err != nil {
		return err
	}
	if !cfg.Configured() {
		return ErrNotConfigured
	}
	b, err := m.branding(ctx)
	if err != nil {
		return err
	}
	out, err := Render(TplTest, b, nil)
	if err != nil {
		return err
	}
	return m.sender().Send(ctx, cfg, Outgoing{To: to, Subject: out.Subject, Text: out.Text, HTML: out.HTML})
}

// Status feeds the admin dashboard.
type Status struct {
	Configured    bool       `json:"configured"`
	Message       string     `json:"message"` // "Email not configured" when disabled
	Pending       int64      `json:"pending"`
	Failed        int64      `json:"failed"`
	OldestPending *time.Time `json:"oldest_pending,omitempty"`
}

// Status reports whether email is configured and the outbox backlog.
func (m *Mailer) Status(ctx context.Context) (Status, error) {
	cfg, err := m.Config(ctx)
	if err != nil {
		return Status{}, err
	}
	st := Status{Configured: cfg.Configured()}
	if !st.Configured {
		st.Message = "Email not configured"
	}
	s, err := sqlc.New(m.DB).EmailOutboxStats(ctx)
	if err != nil {
		return st, err
	}
	st.Pending, st.Failed = s.Pending, s.Failed
	if s.OldestPending.Valid {
		t := s.OldestPending.Time
		st.OldestPending = &t
	}
	return st, nil
}
