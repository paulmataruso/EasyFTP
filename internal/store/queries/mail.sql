-- Email outbox and notification recipients.

-- name: EnqueueEmail :execrows
-- Idempotent on dedupe_key: a repeated key inserts nothing (0 rows).
INSERT INTO app.email_outbox (id, to_address, template, payload, dedupe_key)
VALUES (@id, @to_address, @template, @payload, sqlc.narg('dedupe_key'))
ON CONFLICT (dedupe_key) WHERE dedupe_key IS NOT NULL DO NOTHING;

-- name: ClaimEmails :many
-- Takes a lease on due rows; concurrent workers skip rows locked by each other and rows under lease.
UPDATE app.email_outbox o SET locked_until = now() + make_interval(secs => @lease_seconds::int), attempts = o.attempts + 1
WHERE o.id IN (
  SELECT c.id FROM app.email_outbox c
  WHERE c.status = 'pending' AND c.next_attempt_at <= now() AND (c.locked_until IS NULL OR c.locked_until < now())
  ORDER BY c.next_attempt_at, c.created_at
  LIMIT @batch FOR UPDATE SKIP LOCKED)
RETURNING o.id, o.to_address, o.template, o.payload, o.attempts;

-- name: MarkEmailSent :exec
-- The payload (which may hold tokens) is dropped once delivered.
UPDATE app.email_outbox SET status = 'sent', sent_at = now(), payload = '{}'::jsonb, locked_until = NULL, last_error = NULL
WHERE id = @id;

-- name: RescheduleEmail :exec
UPDATE app.email_outbox SET next_attempt_at = @next_attempt_at, last_error = @last_error, locked_until = NULL
WHERE id = @id AND status = 'pending';

-- name: FailEmail :exec
UPDATE app.email_outbox SET status = 'failed', last_error = @last_error, locked_until = NULL
WHERE id = @id;

-- name: RetryEmail :execrows
-- Admin retry (retryEmail): a failed or backing-off message is queued again with a fresh attempt budget.
UPDATE app.email_outbox SET status = 'pending', attempts = 0, next_attempt_at = now(), locked_until = NULL
WHERE id = @id AND status IN ('pending','failed');

-- name: PurgeEmailOutbox :execrows
DELETE FROM app.email_outbox WHERE created_at < @older_than AND status IN ('sent','failed');

-- name: EmailOutboxStats :one
SELECT
  count(*) FILTER (WHERE status = 'pending')::bigint AS pending,
  count(*) FILTER (WHERE status = 'failed')::bigint AS failed,
  (min(created_at) FILTER (WHERE status = 'pending'))::timestamptz AS oldest_pending
FROM app.email_outbox;

-- name: ListAdminRecipients :many
-- Active portal admins with an email address and their preferences (defaults apply when no row exists).
SELECT u.id, u.email::text AS email, u.display_name,
  COALESCE(p.email_on_share_download, true) AS email_on_share_download,
  COALESCE(p.email_on_upload_request_received, true) AS email_on_upload_request_received,
  COALESCE(p.email_on_quota_warning, true) AS email_on_quota_warning,
  COALESCE(p.email_on_malware_detected, true) AS email_on_malware_detected
FROM app.users u LEFT JOIN app.notification_preferences p ON p.user_id = u.id
WHERE u.kind = 'admin' AND u.status = 'active' AND u.email IS NOT NULL
ORDER BY u.created_at;

-- name: GetMailRecipient :one
-- One user with preferences, regardless of status (callers decide, e.g. suspension notices go to suspended users).
SELECT u.id, u.email::text AS email, u.display_name, u.status,
  COALESCE(p.email_on_share_download, true) AS email_on_share_download,
  COALESCE(p.email_on_upload_request_received, true) AS email_on_upload_request_received,
  COALESCE(p.email_on_quota_warning, true) AS email_on_quota_warning,
  COALESCE(p.email_on_malware_detected, true) AS email_on_malware_detected
FROM app.users u LEFT JOIN app.notification_preferences p ON p.user_id = u.id
WHERE u.id = @id AND u.email IS NOT NULL;

-- name: InsertNotification :exec
INSERT INTO app.notifications (id, user_id, type, payload) VALUES (@id, @user_id, @type, @payload);

-- name: GetEmailSettings :one
SELECT value FROM app.settings WHERE section = 'email';
