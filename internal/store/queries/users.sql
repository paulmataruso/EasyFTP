-- Users, company staff roles and capabilities.

-- name: CreateUser :one
INSERT INTO app.users (
  id, kind, username, email, display_name, status, client_id, staff_role_id,
  password_hash, must_change_password, allowed_protocols, client_role,
  member_access_mode, security_stamp, created_by, is_demo
) VALUES (
  @id, @kind, @username, sqlc.narg('email'), @display_name, @status, sqlc.narg('client_id'), sqlc.narg('staff_role_id'),
  sqlc.narg('password_hash'), @must_change_password, @allowed_protocols, sqlc.narg('client_role'),
  sqlc.narg('member_access_mode'), @security_stamp, sqlc.narg('created_by'), @is_demo
) RETURNING *;

-- name: GetUser :one
SELECT * FROM app.users WHERE id = @id;

-- name: GetUserByUsername :one
SELECT * FROM app.users WHERE username = @username;

-- name: GetUserByEmail :one
SELECT * FROM app.users WHERE email = @email;

-- name: GetUserWithRole :one
-- A user plus the staff role name and capabilities and the client name.
SELECT u.*, r.name AS staff_role_name, r.capabilities AS staff_capabilities, c.name AS client_name
FROM app.users u
LEFT JOIN app.staff_roles r ON r.id = u.staff_role_id
LEFT JOIN app.clients c ON c.id = u.client_id
WHERE u.id = @id;

-- name: ListUsers :many
SELECT u.*, r.name AS staff_role_name, c.name AS client_name,
  (SELECT count(*) FROM app.project_grants g
    WHERE g.revoked_at IS NULL AND (g.expires_at IS NULL OR g.expires_at > now())
      AND ((g.principal_type = 'user' AND g.principal_id = u.id)
        OR (g.principal_type = 'client' AND g.principal_id = u.client_id)))::bigint AS grant_count
FROM app.users u
LEFT JOIN app.staff_roles r ON r.id = u.staff_role_id
LEFT JOIN app.clients c ON c.id = u.client_id
WHERE (sqlc.narg('after')::uuid IS NULL OR u.id > sqlc.narg('after')::uuid)
  AND (sqlc.narg('kind')::text IS NULL OR u.kind = sqlc.narg('kind')::text)
  AND (sqlc.narg('client_id')::uuid IS NULL OR u.client_id = sqlc.narg('client_id')::uuid)
  AND (sqlc.narg('status')::text IS NULL OR u.status = sqlc.narg('status')::text)
  AND (sqlc.narg('q')::text IS NULL
       OR u.display_name ILIKE '%' || sqlc.narg('q')::text || '%'
       OR u.username::text ILIKE '%' || sqlc.narg('q')::text || '%'
       OR u.email::text ILIKE '%' || sqlc.narg('q')::text || '%')
ORDER BY u.id
LIMIT sqlc.arg('lim');

-- name: CountUsers :one
SELECT count(*) FROM app.users
WHERE (sqlc.narg('kind')::text IS NULL OR kind = sqlc.narg('kind')::text)
  AND (sqlc.narg('client_id')::uuid IS NULL OR client_id = sqlc.narg('client_id')::uuid)
  AND (sqlc.narg('status')::text IS NULL OR status = sqlc.narg('status')::text);

-- name: ListClientTeamMembers :many
-- Team (client user) listing for team.* endpoints; always scoped to one client.
SELECT u.*, (SELECT count(*) FROM app.client_member_access a
             WHERE a.user_id = u.id AND a.revoked_at IS NULL)::bigint AS selected_project_count
FROM app.users u
WHERE u.client_id = @client_id AND u.status <> 'deactivated'
  AND (sqlc.narg('after')::uuid IS NULL OR u.id > sqlc.narg('after')::uuid)
  AND (sqlc.narg('q')::text IS NULL
       OR u.display_name ILIKE '%' || sqlc.narg('q')::text || '%'
       OR u.username::text ILIKE '%' || sqlc.narg('q')::text || '%'
       OR u.email::text ILIKE '%' || sqlc.narg('q')::text || '%')
ORDER BY u.id
LIMIT sqlc.arg('lim');

-- name: UpdateUser :one
UPDATE app.users SET
  display_name = COALESCE(sqlc.narg('display_name'), display_name),
  email = CASE WHEN @set_email::boolean THEN sqlc.narg('email') ELSE email END,
  username = COALESCE(sqlc.narg('username'), username),
  updated_at = now()
WHERE id = @id RETURNING *;

-- name: SetUserStatus :one
-- Status changes rotate the security stamp, which invalidates live sessions.
UPDATE app.users SET status = @status, security_stamp = @security_stamp, updated_at = now()
WHERE id = @id RETURNING *;

-- name: SetUserStaffRole :one
UPDATE app.users SET staff_role_id = @staff_role_id, updated_at = now()
WHERE id = @id AND kind = 'staff' RETURNING *;

-- name: SetUserProtocols :one
UPDATE app.users SET allowed_protocols = @allowed_protocols, updated_at = now()
WHERE id = @id RETURNING *;

-- name: SetUserMemberAccessMode :one
UPDATE app.users SET member_access_mode = @member_access_mode, updated_at = now()
WHERE id = @id AND client_role = 'member' RETURNING *;

-- name: SetUserClientRole :one
-- Master transfer: demote/promote. member_access_mode must be NULL for masters
-- (the table CHECK enforces it), so callers pass NULL when promoting.
UPDATE app.users SET client_role = @client_role, member_access_mode = sqlc.narg('member_access_mode'), updated_at = now()
WHERE id = @id AND kind = 'client' RETURNING *;

-- name: SetUserPassword :one
UPDATE app.users SET password_hash = @password_hash, password_changed_at = now(),
  must_change_password = @must_change_password, security_stamp = @security_stamp,
  failed_login_count = 0, locked_until = NULL,
  status = CASE WHEN status = 'invited' THEN 'active' ELSE status END,
  updated_at = now()
WHERE id = @id RETURNING *;

-- name: SetUserTheme :exec
UPDATE app.users SET theme_preference = @theme_preference, updated_at = now() WHERE id = @id;

-- name: RecordLoginSuccess :exec
UPDATE app.users SET failed_login_count = 0, locked_until = NULL, last_login_at = now() WHERE id = @id;

-- name: RecordLoginFailure :one
-- Increments the counter and locks the account once it reaches @threshold.
UPDATE app.users SET failed_login_count = failed_login_count + 1,
  locked_until = CASE WHEN failed_login_count + 1 >= @threshold::int THEN now() + @lock_for::interval ELSE locked_until END
WHERE id = @id RETURNING failed_login_count, locked_until;

-- name: UnlockUser :exec
UPDATE app.users SET failed_login_count = 0, locked_until = NULL, updated_at = now() WHERE id = @id;

-- name: DeleteUser :execrows
-- Hard delete; only valid for users that never did anything (FKs guard the rest).
DELETE FROM app.users WHERE id = @id;

-- name: GetClientMaster :one
SELECT * FROM app.users WHERE client_id = @client_id AND client_role = 'master' AND status <> 'deactivated';

-- name: CountClientMembers :one
SELECT count(*) FROM app.users WHERE client_id = @client_id AND client_role = 'member' AND status <> 'deactivated';

-- name: GetPortalAdmin :one
SELECT * FROM app.users WHERE kind = 'admin' AND status <> 'deactivated';

-- name: ListUserIDsOfClient :many
SELECT id FROM app.users WHERE client_id = @client_id AND status IN ('invited','active');

-- Staff roles ---------------------------------------------------------------

-- name: CreateStaffRole :one
INSERT INTO app.staff_roles (id, name, capabilities, built_in)
VALUES (@id, @name, @capabilities, @built_in) RETURNING *;

-- name: GetStaffRole :one
SELECT r.*, (SELECT count(*) FROM app.users u WHERE u.staff_role_id = r.id AND u.status <> 'deactivated')::bigint AS member_count
FROM app.staff_roles r WHERE r.id = @id;

-- name: GetStaffRoleByName :one
SELECT * FROM app.staff_roles WHERE name = @name;

-- name: ListStaffRoles :many
SELECT r.*, (SELECT count(*) FROM app.users u WHERE u.staff_role_id = r.id AND u.status <> 'deactivated')::bigint AS member_count
FROM app.staff_roles r ORDER BY r.built_in DESC, r.name;

-- name: UpdateStaffRole :one
UPDATE app.staff_roles SET name = COALESCE(sqlc.narg('name'), name),
  capabilities = COALESCE(sqlc.narg('capabilities')::text[], capabilities), updated_at = now()
WHERE id = @id RETURNING *;

-- name: DeleteStaffRole :execrows
DELETE FROM app.staff_roles WHERE id = @id AND NOT built_in;

-- name: CountStaffWithRole :one
SELECT count(*) FROM app.users WHERE staff_role_id = @staff_role_id;
