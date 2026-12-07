// SPDX-License-Identifier: AGPL-3.0-only

// Package notify is the notification fan-out: given a domain event it decides who is told, honours
// each recipient's notification preferences and enqueues emails in the caller's transaction.
// Preferences new-IP login and audit-mismatch are locked on and cannot be opted out of.
package notify

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/mail"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// Now is the clock (tests replace it).
var Now = time.Now

func stamp(t time.Time) string { return t.UTC().Format("2006-01-02 15:04 UTC") }

func expiry(t *time.Time) string {
	if t == nil || t.IsZero() {
		return "never"
	}
	return "on " + stamp(*t)
}

// tokenKey derives a dedupe key from a token without storing the token in it.
func tokenKey(prefix, token string) string {
	h := sha256.Sum256([]byte(token))
	return prefix + ":" + hex.EncodeToString(h[:16])
}

func enqueue(ctx context.Context, tx sqlc.DBTX, to, tpl, key string, data map[string]any) error {
	_, err := mail.Enqueue(ctx, tx, mail.Message{To: to, Template: tpl, Data: data, DedupeKey: key})
	return err
}

// Invitation tells a new user how to accept. Client is the client organisation name for client users
// and empty for staff.
type Invitation struct {
	To, Name, Inviter, Client, Token string
	Expires                          time.Time
}

// InviteUser enqueues the invitation email (staff or client template). Idempotent per token.
func InviteUser(ctx context.Context, tx sqlc.DBTX, v Invitation) error {
	tpl := mail.TplInvitationStaff
	if v.Client != "" {
		tpl = mail.TplInvitationClient
	}
	return enqueue(ctx, tx, v.To, tpl, tokenKey("invite", v.Token), map[string]any{
		"name": v.Name, "inviter": v.Inviter, "client": v.Client, "token": v.Token, "expires": expiry(&v.Expires)})
}

// PasswordReset carries a reset token.
type PasswordReset struct {
	To, Name, Token string
	Expires         time.Time
}

// PasswordResetRequested enqueues the reset link. Idempotent per token.
func PasswordResetRequested(ctx context.Context, tx sqlc.DBTX, v PasswordReset) error {
	return enqueue(ctx, tx, v.To, mail.TplPasswordReset, tokenKey("reset", v.Token), map[string]any{
		"name": v.Name, "token": v.Token, "expires": expiry(&v.Expires)})
}

type recipient struct {
	ID    pgtype.UUID
	Email string
	Name  string
	Prefs prefs
}

type prefs struct{ ShareDownload, UploadRequest, Quota, Malware bool }

// user loads one recipient; ok is false when the user has no email address or does not exist.
func user(ctx context.Context, tx sqlc.DBTX, id pgtype.UUID) (recipient, bool, error) {
	r, err := sqlc.New(tx).GetMailRecipient(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return recipient{}, false, nil
	}
	if err != nil {
		return recipient{}, false, err
	}
	return recipient{ID: r.ID, Email: r.Email, Name: r.DisplayName, Prefs: prefs{
		r.EmailOnShareDownload, r.EmailOnUploadRequestReceived, r.EmailOnQuotaWarning, r.EmailOnMalwareDetected}}, true, nil
}

func admins(ctx context.Context, tx sqlc.DBTX) ([]recipient, error) {
	rows, err := sqlc.New(tx).ListAdminRecipients(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]recipient, 0, len(rows))
	for _, r := range rows {
		out = append(out, recipient{ID: r.ID, Email: r.Email, Name: r.DisplayName, Prefs: prefs{
			r.EmailOnShareDownload, r.EmailOnUploadRequestReceived, r.EmailOnQuotaWarning, r.EmailOnMalwareDetected}})
	}
	return out, nil
}

// PasswordChanged tells the user their password changed. Always sent (security notice).
func PasswordChanged(ctx context.Context, tx sqlc.DBTX, userID pgtype.UUID, ip string) error {
	r, ok, err := user(ctx, tx, userID)
	if err != nil || !ok {
		return err
	}
	return enqueue(ctx, tx, r.Email, mail.TplPasswordChanged, "", map[string]any{
		"name": r.Name, "when": stamp(Now()), "ip": ip})
}

// NewIPLogin warns of a sign-in from an address not seen before. The preference is locked on.
func NewIPLogin(ctx context.Context, tx sqlc.DBTX, userID pgtype.UUID, ip, userAgent string) error {
	r, ok, err := user(ctx, tx, userID)
	if err != nil || !ok {
		return err
	}
	if userAgent == "" {
		userAgent = "unknown"
	}
	return enqueue(ctx, tx, r.Email, mail.TplNewIPLogin, "", map[string]any{
		"name": r.Name, "ip": ip, "user_agent": userAgent, "when": stamp(Now())})
}

// AccountSuspended tells a user their account was suspended (works for suspended users).
func AccountSuspended(ctx context.Context, tx sqlc.DBTX, userID pgtype.UUID) error {
	r, ok, err := user(ctx, tx, userID)
	if err != nil || !ok {
		return err
	}
	return enqueue(ctx, tx, r.Email, mail.TplAccountSuspended, "", map[string]any{"name": r.Name, "when": stamp(Now())})
}

// ShareLink is a created link emailed to a recipient.
type ShareLink struct {
	To, Sender, Label, Token string
	Expires                  *time.Time
}

// ShareLinkCreated emails the link to the recipient the creator named. Idempotent per token and recipient.
func ShareLinkCreated(ctx context.Context, tx sqlc.DBTX, v ShareLink) error {
	return enqueue(ctx, tx, v.To, mail.TplShareLinkCreated, tokenKey("sharelink", v.Token+"\x00"+v.To), map[string]any{
		"sender": v.Sender, "label": v.Label, "token": v.Token, "expires": expiry(v.Expires)})
}

// ShareEmailOTP emails a one-time code to a share visitor. Not preference-controlled.
func ShareEmailOTP(ctx context.Context, tx sqlc.DBTX, to, label, code string, minutes int) error {
	return enqueue(ctx, tx, to, mail.TplShareEmailOTP, "", map[string]any{
		"label": label, "code": code, "minutes": minutes})
}

// Share is the part of a share link the fan-out needs.
type Share struct {
	ID               pgtype.UUID
	CreatorID        pgtype.UUID
	Label            string // falls back to "Shared link"
	NotifyOnDownload bool   // share_links.notify_on_download
	File             string // file name involved in the event
	Count            int    // files received (upload requests)
	EventID          string // optional; makes retries of the same event idempotent
}

func (s Share) label() string {
	if s.Label == "" {
		return "Shared link"
	}
	return s.Label
}

// ShareDownloaded tells the link's creator about a download when the link has notify_on_download set
// and the creator's email_on_share_download preference is on.
func ShareDownloaded(ctx context.Context, tx sqlc.DBTX, s Share, downloaderIP string) error {
	if !s.NotifyOnDownload {
		return nil
	}
	r, ok, err := user(ctx, tx, s.CreatorID)
	if err != nil || !ok || !r.Prefs.ShareDownload {
		return err
	}
	return enqueue(ctx, tx, r.Email, mail.TplShareDownloaded, eventKey("sharedl", s, r), map[string]any{
		"label": s.label(), "file": s.File, "ip": downloaderIP, "when": stamp(Now())})
}

// UploadRequestReceived tells the creator of an upload-request link that files arrived, when their
// email_on_upload_request_received preference is on.
func UploadRequestReceived(ctx context.Context, tx sqlc.DBTX, s Share, uploaderIP string) error {
	r, ok, err := user(ctx, tx, s.CreatorID)
	if err != nil || !ok || !r.Prefs.UploadRequest {
		return err
	}
	n := s.Count
	if n < 1 {
		n = 1
	}
	return enqueue(ctx, tx, r.Email, mail.TplUploadRequestRecvd, eventKey("uploadreq", s, r), map[string]any{
		"label": s.label(), "file": s.File, "count": n, "ip": uploaderIP, "when": stamp(Now())})
}

func eventKey(prefix string, s Share, r recipient) string {
	if s.EventID == "" {
		return ""
	}
	return prefix + ":" + ids.String(s.ID) + ":" + s.EventID + ":" + ids.String(r.ID)
}

// AuditMismatch alerts every active admin to a failed audit integrity check. Locked on: no
// preference can suppress it. key (e.g. the checkpoint sequence) keeps repeats of one finding to one email.
func AuditMismatch(ctx context.Context, tx sqlc.DBTX, detail, key string) error {
	return toAdmins(ctx, tx, mail.TplAuditMismatch, "auditmismatch", key, map[string]any{"detail": detail, "when": stamp(Now())})
}

// KillSwitchActivated alerts every active admin that the kill switch was activated.
func KillSwitchActivated(ctx context.Context, tx sqlc.DBTX, reason, actor, key string) error {
	return toAdmins(ctx, tx, mail.TplKillSwitch, "killswitch", key, map[string]any{"reason": reason, "actor": actor, "when": stamp(Now())})
}

func toAdmins(ctx context.Context, tx sqlc.DBTX, tpl, prefix, key string, data map[string]any) error {
	as, err := admins(ctx, tx)
	if err != nil {
		return err
	}
	for _, a := range as {
		k := ""
		if key != "" {
			k = prefix + ":" + key + ":" + ids.String(a.ID)
		}
		if err := enqueue(ctx, tx, a.Email, tpl, k, data); err != nil {
			return err
		}
	}
	return nil
}
