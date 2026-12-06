-- Sessions, one-time tokens (invitations, password resets) and login throttling.

-- name: CreateSession :one
INSERT INTO app.sessions (id, user_id, token_hash, csrf_secret, security_stamp, idle_expires_at, absolute_expires_at, ip, user_agent)
VALUES (@id, @user_id, @token_hash, @csrf_secret, @security_stamp, @idle_expires_at, @absolute_expires_at,
        sqlc.narg('ip')::inet, sqlc.narg('user_agent'))
RETURNING *;

-- name: GetSessionByTokenHash :one
-- A session is valid iff not revoked, not expired, and its stamp equals the user's current stamp.
SELECT s.*, u.kind AS user_kind, u.status AS user_status, u.security_stamp AS user_security_stamp
FROM app.sessions s JOIN app.users u ON u.id = s.user_id
WHERE s.token_hash = @token_hash AND s.revoked_at IS NULL
  AND s.idle_expires_at > now() AND s.absolute_expires_at > now()
  AND s.security_stamp = u.security_stamp;

-- name: TouchSession :exec
UPDATE app.sessions SET last_seen_at = now(), idle_expires_at = @idle_expires_at
WHERE id = @id AND revoked_at IS NULL;

-- name: ListSessionsForUser :many
SELECT * FROM app.sessions
WHERE user_id = @user_id AND revoked_at IS NULL AND idle_expires_at > now() AND absolute_expires_at > now()
ORDER BY id DESC;

-- name: GetSessionForUser :one
SELECT * FROM app.sessions WHERE id = @id AND user_id = @user_id;

-- name: RevokeSession :execrows
UPDATE app.sessions SET revoked_at = now(), revoke_reason = @reason
WHERE id = @id AND user_id = @user_id AND revoked_at IS NULL;

-- name: RevokeSessionsForUser :execrows
-- keep_session_id (optional) spares the caller's own session ("sign out everywhere else").
UPDATE app.sessions SET revoked_at = now(), revoke_reason = @reason
WHERE user_id = @user_id AND revoked_at IS NULL
  AND (sqlc.narg('keep_session_id')::uuid IS NULL OR id <> sqlc.narg('keep_session_id')::uuid);

-- name: DeleteExpiredSessions :execrows
DELETE FROM app.sessions
WHERE (absolute_expires_at < now() - interval '30 days') OR (revoked_at IS NOT NULL AND revoked_at < now() - interval '30 days');

-- One-time tokens -----------------------------------------------------------

-- name: CreateOneTimeToken :one
INSERT INTO app.one_time_tokens (id, user_id, purpose, token_hash, expires_at)
VALUES (@id, sqlc.narg('user_id'), @purpose, @token_hash, @expires_at) RETURNING *;

-- name: GetOneTimeTokenByHash :one
-- Returns only a usable token (unused, unexpired) of the given purpose.
SELECT * FROM app.one_time_tokens
WHERE token_hash = @token_hash AND purpose = @purpose AND used_at IS NULL AND expires_at > now();

-- name: ConsumeOneTimeToken :one
-- Atomically marks a token used; no row means invalid, expired or already used.
UPDATE app.one_time_tokens SET used_at = now()
WHERE token_hash = @token_hash AND purpose = @purpose AND used_at IS NULL AND expires_at > now() RETURNING *;

-- name: InvalidateUserTokens :execrows
-- Replaces an earlier invitation / reset by expiring all still-open tokens of that purpose.
UPDATE app.one_time_tokens SET used_at = now()
WHERE user_id = @user_id AND purpose = @purpose AND used_at IS NULL;

-- name: GetPendingInvitationForUser :one
SELECT * FROM app.one_time_tokens
WHERE user_id = @user_id AND purpose = 'invite' AND used_at IS NULL AND expires_at > now()
ORDER BY id DESC LIMIT 1;

-- name: DeleteExpiredOneTimeTokens :execrows
DELETE FROM app.one_time_tokens WHERE expires_at < now() - interval '7 days';

-- Login throttle -------------------------------------------------------------

-- name: RecordThrottleFailure :one
-- Counts one failure in the fixed window starting at window_start.
INSERT INTO app.auth_throttle (scope, key, window_start, failures) VALUES (@scope, @key, @window_start, 1)
ON CONFLICT (scope, key, window_start) DO UPDATE SET failures = app.auth_throttle.failures + 1
RETURNING failures;

-- name: SumThrottleFailures :one
SELECT COALESCE(sum(failures), 0)::bigint FROM app.auth_throttle
WHERE scope = @scope AND key = @key AND window_start >= @since;

-- name: ClearThrottle :exec
DELETE FROM app.auth_throttle WHERE scope = @scope AND key = @key;

-- name: PurgeThrottle :execrows
DELETE FROM app.auth_throttle WHERE window_start < @before;
