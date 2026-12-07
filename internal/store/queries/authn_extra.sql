-- Additional queries for the authn SQL stores, the auth handlers and admin bootstrap.

-- name: RevokeSessionByID :execrows
UPDATE app.sessions SET revoked_at = now(), revoke_reason = @reason
WHERE id = @id AND revoked_at IS NULL;

-- name: GetSessionByID :one
SELECT * FROM app.sessions WHERE id = @id;

-- name: SetSessionStamp :exec
-- Keeps the current session valid across a security_stamp rotation (password change).
UPDATE app.sessions SET security_stamp = @security_stamp WHERE id = @id AND revoked_at IS NULL;

-- name: ThrottleFailuresSince :one
SELECT COALESCE(sum(failures), 0)::bigint AS failures, max(window_start)::timestamptz AS last_failure
FROM app.auth_throttle
WHERE scope = @scope AND key = @key AND window_start >= @since;

-- name: ClearThrottleForUserKey :exec
-- Clears the per-user counter and every ip|user pair counter of one username hash.
DELETE FROM app.auth_throttle
WHERE (scope = 'user' AND key = @user_key) OR (scope = 'ip_user' AND key LIKE '%|' || @user_key::text);

-- name: UpdateUserPasswordHash :exec
-- Rehash after login: no stamp or password_changed_at change.
UPDATE app.users SET password_hash = @password_hash WHERE id = @id;

-- name: SetUserMustChangePassword :exec
UPDATE app.users SET must_change_password = @must_change_password, updated_at = now() WHERE id = @id;

-- name: InsertEmailOutbox :exec
INSERT INTO app.email_outbox (id, to_address, template, payload) VALUES (@id, @to_address, @template, @payload);

-- name: GetInvitationUserView :one
-- The invited user plus the client name and the inviter's display name.
SELECT u.*, c.name AS client_name, inv.display_name AS inviter_name, inv.username AS inviter_username
FROM app.users u
LEFT JOIN app.clients c ON c.id = u.client_id
LEFT JOIN app.users inv ON inv.id = u.created_by
WHERE u.id = @id;
