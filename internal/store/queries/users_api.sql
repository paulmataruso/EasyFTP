-- Admin users API (h_users.go, h_staffroles.go).

-- name: ListUsersAPI :many
-- Keyset-paginated people listing, also used for a single row (only_id). kinds restricts the
-- caller's scope. Carries everything the UserSummary / UserDetail documents need.
SELECT u.*, r.name AS staff_role_name, r.capabilities AS staff_capabilities, c.name AS client_name,
  COALESCE(cb.username::text, '')::text AS created_by_username, cb.display_name AS created_by_display_name,
  inv.created_at AS invite_sent_at, inv.expires_at AS invite_expires_at,
  COALESCE(pa.n, 0)::bigint AS project_count, COALESCE(pa.first_name, '')::text AS project_name
FROM app.users u
LEFT JOIN app.staff_roles r ON r.id = u.staff_role_id
LEFT JOIN app.clients c ON c.id = u.client_id
LEFT JOIN app.users cb ON cb.id = u.created_by
LEFT JOIN LATERAL (
  SELECT t.created_at, t.expires_at FROM app.one_time_tokens t
  WHERE t.user_id = u.id AND t.purpose = 'invite' AND t.used_at IS NULL AND u.status = 'invited'
  ORDER BY t.id DESC LIMIT 1) inv ON true
LEFT JOIN LATERAL (
  SELECT count(*) AS n, COALESCE(min(p.name), '')::text AS first_name FROM app.projects p
  WHERE p.status <> 'deleted' AND (
    (u.kind <> 'client' AND EXISTS (SELECT 1 FROM app.project_grants g
       WHERE g.project_id = p.id AND g.revoked_at IS NULL AND (g.expires_at IS NULL OR g.expires_at > now())
         AND g.principal_type = 'user' AND g.principal_id = u.id))
    OR (u.kind = 'client' AND COALESCE(u.member_access_mode, 'all_client_projects') = 'all_client_projects'
       AND EXISTS (SELECT 1 FROM app.project_grants g
       WHERE g.project_id = p.id AND g.revoked_at IS NULL AND (g.expires_at IS NULL OR g.expires_at > now())
         AND g.principal_type = 'client' AND g.principal_id = u.client_id))
    OR (u.kind = 'client' AND u.member_access_mode = 'selected'
       AND EXISTS (SELECT 1 FROM app.client_member_access a
       WHERE a.project_id = p.id AND a.user_id = u.id AND a.revoked_at IS NULL)))) pa ON true
WHERE u.kind = ANY (@kinds::text[])
  AND (sqlc.narg('only_id')::uuid IS NULL OR u.id = sqlc.narg('only_id')::uuid)
  AND (sqlc.narg('after')::uuid IS NULL OR u.id > sqlc.narg('after')::uuid)
  AND (sqlc.narg('client_id')::uuid IS NULL OR u.client_id = sqlc.narg('client_id')::uuid)
  AND (sqlc.narg('status')::text IS NULL OR u.status = sqlc.narg('status')::text)
  AND (sqlc.narg('q')::text IS NULL
       OR u.display_name ILIKE '%' || sqlc.narg('q')::text || '%'
       OR u.username::text ILIKE '%' || sqlc.narg('q')::text || '%'
       OR u.email::text ILIKE '%' || sqlc.narg('q')::text || '%')
ORDER BY u.id
LIMIT sqlc.arg('lim');

-- name: GetUserForUpdate :one
SELECT * FROM app.users WHERE id = @id FOR UPDATE;

-- name: SetUserKindRole :one
-- Ownership transfer: change kind and staff role together (admin <-> staff) and rotate the stamp.
UPDATE app.users SET kind = @kind, staff_role_id = sqlc.narg('staff_role_id'), security_stamp = @security_stamp, updated_at = now()
WHERE id = @id RETURNING *;

-- name: ListStaffRoleHolderIDs :many
SELECT id FROM app.users WHERE staff_role_id = @role_id AND status <> 'deactivated' ORDER BY id;

-- name: ListUserProjectCandidates :many
-- Projects a user might reach: every project (access_all) or those with an active grant to the user
-- or to their client. Each is then evaluated by internal/authz.
SELECT p.id, p.code, p.name FROM app.projects p
WHERE p.status <> 'deleted' AND (
  @all_projects::boolean
  OR EXISTS (SELECT 1 FROM app.project_grants g
       WHERE g.project_id = p.id AND g.revoked_at IS NULL
         AND ((g.principal_type = 'user' AND g.principal_id = @user_id)
           OR (sqlc.narg('client_id')::uuid IS NOT NULL AND g.principal_type = 'client' AND g.principal_id = sqlc.narg('client_id')::uuid))))
ORDER BY p.code;
