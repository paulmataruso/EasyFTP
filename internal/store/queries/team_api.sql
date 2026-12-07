-- Account, team, activity and notification handlers (internal/httpapi h_account, h_team, h_notifications).

-- name: GetLatestInviteToken :one
-- The newest invitation token of a user, expired or not (team member invitation state).
SELECT * FROM app.one_time_tokens WHERE user_id = @user_id AND purpose = 'invite' ORDER BY id DESC LIMIT 1;

-- name: ListInviteTokensForUsers :many
-- Newest invitation token per user, for a page of team members.
SELECT DISTINCT ON (user_id) user_id, created_at, expires_at, used_at
FROM app.one_time_tokens
WHERE purpose = 'invite' AND user_id = ANY(@user_ids::uuid[])
ORDER BY user_id, id DESC;

-- name: ListMemberAccessForUsers :many
-- Live per-project access rows of several members, with the project.
SELECT a.user_id, a.project_id, a.profile, a.permissions, p.code AS project_code, p.name AS project_name
FROM app.client_member_access a JOIN app.projects p ON p.id = a.project_id
WHERE a.user_id = ANY(@user_ids::uuid[]) AND a.revoked_at IS NULL AND p.status <> 'deleted'
ORDER BY a.user_id, p.code;

-- name: LockClientForTeam :one
-- Serialises team mutations that must keep the one-master invariant.
SELECT id FROM app.clients WHERE id = @id FOR UPDATE;

-- name: ListUserNotifications :many
SELECT * FROM app.notifications
WHERE user_id = @user_id
  AND (sqlc.narg('after')::uuid IS NULL OR id < sqlc.narg('after')::uuid)
  AND (NOT @unread_only::boolean OR read_at IS NULL)
ORDER BY id DESC
LIMIT sqlc.arg('lim');

-- name: CountUnreadUserNotifications :one
SELECT count(*)::bigint FROM app.notifications WHERE user_id = @user_id AND read_at IS NULL;

-- name: MarkUserNotificationRead :execrows
-- Already-read rows still count as found (idempotent); only another user's id yields zero rows.
UPDATE app.notifications SET read_at = COALESCE(read_at, now()) WHERE id = @id AND user_id = @user_id;

-- name: MarkAllUserNotificationsRead :execrows
UPDATE app.notifications SET read_at = now()
WHERE user_id = @user_id AND read_at IS NULL
  AND (sqlc.narg('before')::timestamptz IS NULL OR created_at <= sqlc.narg('before')::timestamptz);
