// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// notifPrefs applies the role relevance of each preference: quota warnings go
// to administrators and staff with settings.manage, malware and audit-mismatch
// to administrators; irrelevant ones are omitted from the response.
func (s *Server) notifPrefsView(ctx context.Context, subj authz.Subject, p sqlc.AppNotificationPreference) gen.NotificationPreferences {
	out := gen.NotificationPreferences{
		EmailOnShareDownload:         ptr(p.EmailOnShareDownload),
		EmailOnUploadRequestReceived: ptr(p.EmailOnUploadRequestReceived),
		EmailOnNewIpLogin:            ptr(s.newIPLoginEmailsOn(ctx)), // set by the administrator (security settings), not per person
	}
	if subj.User.Kind == authz.KindAdmin || authz.Can(subj, authz.CapSettingsManage) {
		out.EmailOnQuotaWarning = ptr(p.EmailOnQuotaWarning)
	}
	if subj.User.Kind == authz.KindAdmin {
		out.EmailOnMalwareDetected = ptr(p.EmailOnMalwareDetected)
		out.EmailOnAuditMismatch = ptr(true) // locked on
	}
	return out
}

func (s *Server) notifPrefsRow(ctx context.Context, uid pgtype.UUID) (sqlc.AppNotificationPreference, error) {
	row, err := s.q.GetNotificationPreferences(ctx, uid)
	if errors.Is(err, store.ErrNotFound) {
		return sqlc.AppNotificationPreference{UserID: uid, EmailOnShareDownload: true, EmailOnUploadRequestReceived: true,
			EmailOnNewIpLogin: true, EmailOnQuotaWarning: true, EmailOnMalwareDetected: true, EmailOnAuditMismatch: true}, nil
	}
	return row, err
}

// GetNotificationPreferences implements GET /account/notification-preferences.
func (s *Server) GetNotificationPreferences(ctx context.Context, _ gen.GetNotificationPreferencesRequestObject) (gen.GetNotificationPreferencesResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	p, err := s.requireSession(ctx)
	if err != nil {
		return nil, err
	}
	subj, err := s.subject(ctx)
	if err != nil {
		return nil, mapErr(err)
	}
	uid, err := ids.Parse(p.User.ID)
	if err != nil {
		return nil, errNotFound()
	}
	row, err := s.notifPrefsRow(ctx, uid)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.GetNotificationPreferences200JSONResponse(s.notifPrefsView(ctx, subj, row)), nil
}

// UpdateNotificationPreferences implements PUT /account/notification-preferences.
// Locked-on items (new-IP login, audit mismatch) cannot be disabled; items that
// do not apply to the caller's role are ignored.
func (s *Server) UpdateNotificationPreferences(ctx context.Context, req gen.UpdateNotificationPreferencesRequestObject) (gen.UpdateNotificationPreferencesResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	p, err := s.requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "A body is required")
	}
	b := req.Body
	if b.EmailOnNewIpLogin != nil && !*b.EmailOnNewIpLogin {
		return nil, validation("email_on_new_ip_login", "locked", "Your administrator decides whether these are sent")
	}
	if b.EmailOnAuditMismatch != nil && !*b.EmailOnAuditMismatch {
		return nil, validation("email_on_audit_mismatch", "locked", "This notification cannot be turned off")
	}
	subj, err := s.subject(ctx)
	if err != nil {
		return nil, mapErr(err)
	}
	uid, err := ids.Parse(p.User.ID)
	if err != nil {
		return nil, errNotFound()
	}
	cur, err := s.notifPrefsRow(ctx, uid)
	if err != nil {
		return nil, mapErr(err)
	}
	set := func(dst *bool, v *bool) {
		if v != nil {
			*dst = *v
		}
	}
	set(&cur.EmailOnShareDownload, b.EmailOnShareDownload)
	set(&cur.EmailOnUploadRequestReceived, b.EmailOnUploadRequestReceived)
	if subj.User.Kind == authz.KindAdmin || authz.Can(subj, authz.CapSettingsManage) {
		set(&cur.EmailOnQuotaWarning, b.EmailOnQuotaWarning)
	}
	if subj.User.Kind == authz.KindAdmin {
		set(&cur.EmailOnMalwareDetected, b.EmailOnMalwareDetected)
	}
	row, err := s.q.UpsertNotificationPreferences(ctx, sqlc.UpsertNotificationPreferencesParams{
		UserID: uid, EmailOnShareDownload: cur.EmailOnShareDownload, EmailOnUploadRequestReceived: cur.EmailOnUploadRequestReceived,
		EmailOnQuotaWarning: cur.EmailOnQuotaWarning, EmailOnMalwareDetected: cur.EmailOnMalwareDetected})
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.UpdateNotificationPreferences200JSONResponse(s.notifPrefsView(ctx, subj, row)), nil
}

// notifTitles are the default titles of the known notification types.
var notifTitles = map[string]string{
	"share.downloaded":      "A shared file was downloaded",
	"upload.received":       "A file was uploaded to your upload request",
	"quota.warning":         "A project is nearing its storage quota",
	"malware.detected":      "Malware was detected in an uploaded file",
	"account.suspended":     "Your account was suspended",
	"email_delivery_failed": "An email could not be delivered",
}

// notifView renders a stored notification. The payload may carry its own
// title, body and link; otherwise they derive from the type.
func notifView(n sqlc.AppNotification) gen.Notification {
	payload := map[string]any{}
	if len(n.Payload) > 0 {
		_ = json.Unmarshal(n.Payload, &payload)
	}
	str := func(k string) *string {
		if v, ok := payload[k].(string); ok && v != "" {
			return &v
		}
		return nil
	}
	out := gen.Notification{Id: gen.Uuid(n.ID.Bytes), Type: n.Type, CreatedAt: n.CreatedAt.Time.UTC(), Payload: payload,
		Body: str("body"), Link: str("link")}
	if t := str("title"); t != nil {
		out.Title = *t
	} else if t, ok := notifTitles[n.Type]; ok {
		out.Title = t
	} else {
		out.Title = n.Type
	}
	if out.Body == nil && n.Type == "email_delivery_failed" {
		tpl, _ := payload["template"].(string)
		dom, _ := payload["recipient_domain"].(string)
		if tpl != "" {
			out.Body = ptr(fmt.Sprintf("A %q email to a %s address failed after several attempts.", tpl, dom))
		}
	}
	if n.ReadAt.Valid {
		t := n.ReadAt.Time.UTC()
		out.ReadAt = &t
	}
	return out
}

// ListNotifications implements GET /notifications. Notifications are
// per-user rows (app.notifications), so every role reads only its own.
func (s *Server) ListNotifications(ctx context.Context, req gen.ListNotificationsRequestObject) (gen.ListNotificationsResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	p, err := s.requireSession(ctx)
	if err != nil {
		return nil, err
	}
	uid, err := ids.Parse(p.User.ID)
	if err != nil {
		return nil, errNotFound()
	}
	pp := store.PageParams{}
	if req.Params.Cursor != nil {
		pp.Cursor = *req.Params.Cursor
	}
	if req.Params.Limit != nil {
		pp.Limit = *req.Params.Limit
	}
	after, err := pp.After()
	if err != nil {
		return nil, validation("cursor", "invalid", "The cursor is not valid")
	}
	unread := req.Params.UnreadOnly != nil && *req.Params.UnreadOnly
	rows, err := s.q.ListUserNotifications(ctx, sqlc.ListUserNotificationsParams{UserID: uid, After: after, UnreadOnly: unread, Lim: pp.Lim()})
	if err != nil {
		return nil, mapErr(err)
	}
	count, err := s.q.CountUnreadUserNotifications(ctx, uid)
	if err != nil {
		return nil, mapErr(err)
	}
	size := int(pp.Lim()) - 1
	page := gen.NotificationPage{Items: []gen.Notification{}, UnreadCount: int(count)}
	if len(rows) > size {
		rows = rows[:size]
		page.NextCursor = ptr(store.EncodeCursor(rows[size-1].ID))
	}
	for _, r := range rows {
		page.Items = append(page.Items, notifView(r))
	}
	return gen.ListNotifications200JSONResponse(page), nil
}

// MarkNotificationRead implements POST /notifications/{notification_id}/read.
func (s *Server) MarkNotificationRead(ctx context.Context, req gen.MarkNotificationReadRequestObject) (gen.MarkNotificationReadResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	p, err := s.requireSession(ctx)
	if err != nil {
		return nil, err
	}
	uid, err := ids.Parse(p.User.ID)
	if err != nil {
		return nil, errNotFound()
	}
	n, err := s.q.MarkUserNotificationRead(ctx, sqlc.MarkUserNotificationReadParams{ID: acctPG(req.NotificationId), UserID: uid})
	if err != nil {
		return nil, mapErr(err)
	}
	if n == 0 {
		return nil, errNotFound()
	}
	return gen.MarkNotificationRead204Response{}, nil
}

// MarkAllNotificationsRead implements POST /notifications/read-all.
func (s *Server) MarkAllNotificationsRead(ctx context.Context, req gen.MarkAllNotificationsReadRequestObject) (gen.MarkAllNotificationsReadResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	p, err := s.requireSession(ctx)
	if err != nil {
		return nil, err
	}
	uid, err := ids.Parse(p.User.ID)
	if err != nil {
		return nil, errNotFound()
	}
	arg := sqlc.MarkAllUserNotificationsReadParams{UserID: uid}
	if req.Body != nil && req.Body.Before != nil {
		arg.Before = pgtype.Timestamptz{Time: *req.Body.Before, Valid: true}
	}
	if _, err := s.q.MarkAllUserNotificationsRead(ctx, arg); err != nil {
		return nil, mapErr(err)
	}
	return gen.MarkAllNotificationsRead204Response{}, nil
}
