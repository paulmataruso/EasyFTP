-- Queries for the clients and projects API handlers (h_clients.go, h_projects.go).

-- name: ListClientsAPI :many
-- Client rows with the master (any status but deactivated), counts and storage. status 'invited'
-- means an active client whose master has not accepted yet. ids restricts to specific clients
-- (single get); keyset on id.
SELECT c.id, c.name, c.code, c.status, c.contact_name, c.contact_email, c.contact_phone, c.address, c.notes,
  c.allowed_protocols, c.sharing_enabled, c.upload_requests_enabled, c.created_at, c.updated_at,
  m.id AS master_id, m.username AS master_username, m.email AS master_email, m.display_name AS master_display_name,
  m.status AS master_status, m.allowed_protocols AS master_protocols, m.created_at AS master_created_at,
  m.last_login_at AS master_last_login_at,
  (SELECT count(*) FROM app.users u WHERE u.client_id = c.id AND u.status <> 'deactivated')::bigint AS people_count,
  (SELECT count(*) FROM app.projects p WHERE p.primary_client_id = c.id AND p.status <> 'deleted')::bigint AS project_count,
  COALESCE((SELECT sum(pu.live_bytes) FROM app.project_usage pu JOIN app.projects p ON p.id = pu.project_id
            WHERE p.primary_client_id = c.id AND p.status <> 'deleted'), 0)::bigint AS storage_bytes
FROM app.clients c
LEFT JOIN app.users m ON m.client_id = c.id AND m.client_role = 'master' AND m.status <> 'deactivated'
WHERE (sqlc.narg('after')::uuid IS NULL OR c.id > sqlc.narg('after')::uuid)
  AND (sqlc.narg('only_id')::uuid IS NULL OR c.id = sqlc.narg('only_id')::uuid)
  AND (sqlc.narg('status')::text IS NULL
       OR (sqlc.narg('status')::text = 'invited' AND c.status = 'active' AND m.status = 'invited')
       OR (sqlc.narg('status')::text <> 'invited' AND c.status = sqlc.narg('status')::text))
  AND (sqlc.narg('q')::text IS NULL
       OR c.name ILIKE '%' || sqlc.narg('q')::text || '%'
       OR c.code::text ILIKE '%' || sqlc.narg('q')::text || '%')
ORDER BY c.id
LIMIT sqlc.arg('lim');

-- name: SuspendClientUsersAPI :many
-- Client suspension or archival: active users become suspended (security stamp rotated).
UPDATE app.users SET status = 'suspended', security_stamp = gen_random_uuid(), updated_at = now()
WHERE client_id = @client_id AND status = 'active' RETURNING id;

-- name: ReactivateClientUsersAPI :many
UPDATE app.users SET status = 'active', security_stamp = gen_random_uuid(), updated_at = now()
WHERE client_id = @client_id AND status = 'suspended' RETURNING id;

-- name: ListClientUserIDsAPI :many
-- Every user of the client that can hold a session or protocol account.
SELECT id FROM app.users WHERE client_id = @client_id AND status IN ('invited','active','suspended');

-- name: CountLiveClientUsersAPI :one
SELECT count(*)::bigint FROM app.users WHERE client_id = @client_id AND status <> 'deactivated';

-- name: CountLiveClientProjectsAPI :one
SELECT count(*)::bigint FROM app.projects WHERE primary_client_id = @client_id AND status <> 'deleted';

-- name: ListClientGrantsAPI :many
-- Active grants held by the client itself, with the project name and code.
SELECT g.id, g.project_id, g.profile, g.permissions, g.can_share, g.expires_at, g.created_at, g.revoked_at,
  g.created_by, cb.display_name AS created_by_name, cb.username AS created_by_username,
  p.code AS project_code, p.name AS project_name, p.status AS project_status, c.name AS client_name,
  (SELECT count(*) FROM app.users u
    WHERE u.client_id = g.principal_id AND u.status IN ('invited','active')
      AND (u.client_role = 'master' OR u.member_access_mode = 'all_client_projects'
           OR EXISTS (SELECT 1 FROM app.client_member_access a
                      WHERE a.user_id = u.id AND a.project_id = g.project_id AND a.revoked_at IS NULL)))::bigint AS affected_users
FROM app.project_grants g
JOIN app.projects p ON p.id = g.project_id
JOIN app.clients c ON c.id = g.principal_id
LEFT JOIN app.users cb ON cb.id = g.created_by
WHERE g.principal_type = 'client' AND g.principal_id = @client_id AND g.revoked_at IS NULL
  AND p.status <> 'deleted'
ORDER BY g.id;

-- name: ListProjectsAPI :many
-- Admin project rows with the full usage record. Deleted projects are hidden unless status =
-- 'deleted' is asked for. only_id restricts to one project; keyset on id.
SELECT p.id, p.code, p.name, p.primary_client_id, p.status, p.archived_mode, p.description, p.site_address,
  p.quota_bytes, p.sharing_enabled, p.storage_key, p.created_at, p.created_by, p.updated_at, p.archived_at, p.deleted_at,
  c.name AS client_name,
  cb.display_name AS created_by_name, cb.username AS created_by_username,
  cb.client_id AS created_by_client_id, cbc.name AS created_by_client_name,
  COALESCE(pu.live_bytes, 0)::bigint AS live_bytes, COALESCE(pu.live_files, 0)::bigint AS live_files,
  COALESCE(pu.trash_bytes, 0)::bigint AS trash_bytes, COALESCE(pu.versions_bytes, 0)::bigint AS versions_bytes,
  COALESCE(pu.quarantine_bytes, 0)::bigint AS quarantine_bytes, pu.updated_at AS usage_updated_at
FROM app.projects p
LEFT JOIN app.clients c ON c.id = p.primary_client_id
LEFT JOIN app.users cb ON cb.id = p.created_by
LEFT JOIN app.clients cbc ON cbc.id = cb.client_id
LEFT JOIN app.project_usage pu ON pu.project_id = p.id
WHERE (sqlc.narg('after')::uuid IS NULL OR p.id > sqlc.narg('after')::uuid)
  AND (sqlc.narg('only_id')::uuid IS NULL OR p.id = sqlc.narg('only_id')::uuid)
  AND (CASE WHEN sqlc.narg('status')::text IS NULL THEN p.status <> 'deleted' ELSE p.status = sqlc.narg('status')::text END)
  AND (sqlc.narg('client_id')::uuid IS NULL OR p.primary_client_id = sqlc.narg('client_id')::uuid)
  AND (sqlc.narg('q')::text IS NULL
       OR p.name ILIKE '%' || sqlc.narg('q')::text || '%'
       OR p.code::text ILIKE '%' || sqlc.narg('q')::text || '%')
ORDER BY p.id
LIMIT sqlc.arg('lim');

-- name: ListProjectAccessHoldersAPI :many
-- Active grant holders of a set of projects (the Access column).
SELECT g.project_id, g.principal_type, g.principal_id,
  (CASE g.principal_type WHEN 'client' THEN c.name ELSE u.display_name END)::text AS holder_name,
  uc.name AS holder_client_name
FROM app.project_grants g
LEFT JOIN app.clients c ON g.principal_type = 'client' AND c.id = g.principal_id
LEFT JOIN app.users u ON g.principal_type = 'user' AND u.id = g.principal_id
LEFT JOIN app.clients uc ON uc.id = u.client_id
WHERE g.project_id = ANY(@project_ids::uuid[]) AND g.revoked_at IS NULL
  AND (g.expires_at IS NULL OR g.expires_at > now())
ORDER BY g.project_id, g.id;

-- name: ListMyProjectsAPI :many
-- Projects the user may reach, pinned first then by id (keyset on (pin_rank, id)). all_projects
-- skips the grant test (scope=all for files.access_all holders); the handler still evaluates
-- every row with authz, so this query is only a coarse pre-filter.
SELECT p.id, p.code, p.name, p.primary_client_id, p.status, p.archived_mode, p.description, p.site_address,
  p.quota_bytes, p.sharing_enabled, c.name AS client_name,
  COALESCE(pu.live_bytes, 0)::bigint AS live_bytes, COALESCE(pu.live_files, 0)::bigint AS live_files,
  COALESCE(pu.trash_bytes, 0)::bigint AS trash_bytes, COALESCE(pu.versions_bytes, 0)::bigint AS versions_bytes,
  pu.updated_at AS usage_updated_at,
  (pp.user_id IS NOT NULL)::boolean AS pinned,
  (CASE WHEN pp.user_id IS NOT NULL THEN 0 ELSE 1 END)::int AS pin_rank
FROM app.projects p
JOIN app.users me ON me.id = @user_id
LEFT JOIN app.clients c ON c.id = p.primary_client_id
LEFT JOIN app.project_usage pu ON pu.project_id = p.id
LEFT JOIN app.pinned_projects pp ON pp.user_id = me.id AND pp.project_id = p.id
WHERE p.status <> 'deleted'
  AND (sqlc.narg('after_id')::uuid IS NULL
       OR ((CASE WHEN pp.user_id IS NOT NULL THEN 0 ELSE 1 END), p.id) > (sqlc.narg('after_rank')::int, sqlc.narg('after_id')::uuid))
  AND (sqlc.narg('q')::text IS NULL OR p.name ILIKE '%' || sqlc.narg('q')::text || '%'
       OR p.code::text ILIKE '%' || sqlc.narg('q')::text || '%')
  AND (
    @all_projects::boolean
    OR EXISTS (SELECT 1 FROM app.project_grants g
            WHERE g.project_id = p.id AND g.revoked_at IS NULL AND (g.expires_at IS NULL OR g.expires_at > now())
              AND ((g.principal_type = 'user' AND g.principal_id = me.id)
                OR (g.principal_type = 'client' AND g.principal_id = me.client_id
                    AND (me.client_role = 'master' OR me.member_access_mode = 'all_client_projects'
                         OR EXISTS (SELECT 1 FROM app.client_member_access a
                                    WHERE a.user_id = me.id AND a.project_id = p.id AND a.revoked_at IS NULL)))))
  )
ORDER BY (CASE WHEN pp.user_id IS NOT NULL THEN 0 ELSE 1 END), p.id
LIMIT sqlc.arg('lim');

-- name: GetMyProjectRowAPI :one
SELECT p.id, p.code, p.name, p.primary_client_id, p.status, p.archived_mode, p.description, p.site_address,
  p.quota_bytes, p.sharing_enabled, c.name AS client_name,
  COALESCE(pu.live_bytes, 0)::bigint AS live_bytes, COALESCE(pu.live_files, 0)::bigint AS live_files,
  COALESCE(pu.trash_bytes, 0)::bigint AS trash_bytes, COALESCE(pu.versions_bytes, 0)::bigint AS versions_bytes,
  pu.updated_at AS usage_updated_at,
  EXISTS (SELECT 1 FROM app.pinned_projects pp WHERE pp.user_id = @user_id AND pp.project_id = p.id) AS pinned
FROM app.projects p
LEFT JOIN app.clients c ON c.id = p.primary_client_id
LEFT JOIN app.project_usage pu ON pu.project_id = p.id
WHERE p.id = @id AND p.status <> 'deleted';

-- name: LockProjectForUpdateAPI :one
SELECT * FROM app.projects WHERE id = @id FOR UPDATE;

-- name: LockClientForUpdateAPI :one
SELECT * FROM app.clients WHERE id = @id FOR UPDATE;

-- name: SetProjectSharingAPI :one
UPDATE app.projects SET sharing_enabled = @enabled, updated_at = now()
WHERE id = @id AND status <> 'deleted' RETURNING *;
