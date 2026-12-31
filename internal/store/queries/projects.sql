-- Projects.

-- name: CreateProject :one
INSERT INTO app.projects (id, code, name, primary_client_id, description, site_address, quota_bytes,
  sharing_enabled, storage_key, created_by, is_demo)
VALUES (@id, @code, @name, sqlc.narg('primary_client_id'), sqlc.narg('description'), sqlc.narg('site_address'),
  sqlc.narg('quota_bytes'), @sharing_enabled, @storage_key, sqlc.narg('created_by'), @is_demo)
RETURNING *;

-- name: GetProject :one
SELECT * FROM app.projects WHERE id = @id;

-- name: GetProjectByCode :one
SELECT * FROM app.projects WHERE code = @code;

-- name: GetProjectSummary :one
SELECT p.*, c.name AS client_name, c.code AS client_code,
  COALESCE(pu.live_bytes, 0)::bigint AS live_bytes, COALESCE(pu.live_files, 0)::bigint AS live_files
FROM app.projects p
LEFT JOIN app.clients c ON c.id = p.primary_client_id
LEFT JOIN app.project_usage pu ON pu.project_id = p.id
WHERE p.id = @id;

-- name: ListProjects :many
-- Admin project list. Deleted projects are hidden unless status = 'deleted' is requested.
SELECT p.*, c.name AS client_name, c.code AS client_code,
  COALESCE(pu.live_bytes, 0)::bigint AS live_bytes, COALESCE(pu.live_files, 0)::bigint AS live_files
FROM app.projects p
LEFT JOIN app.clients c ON c.id = p.primary_client_id
LEFT JOIN app.project_usage pu ON pu.project_id = p.id
WHERE (sqlc.narg('after')::uuid IS NULL OR p.id > sqlc.narg('after')::uuid)
  AND (CASE WHEN sqlc.narg('status')::text IS NULL THEN p.status <> 'deleted' ELSE p.status = sqlc.narg('status')::text END)
  AND (sqlc.narg('client_id')::uuid IS NULL OR p.primary_client_id = sqlc.narg('client_id')::uuid)
  AND (sqlc.narg('q')::text IS NULL
       OR p.name ILIKE '%' || sqlc.narg('q')::text || '%'
       OR p.code::text ILIKE '%' || sqlc.narg('q')::text || '%')
ORDER BY p.id
LIMIT sqlc.arg('lim');

-- name: CountProjects :one
SELECT count(*) FROM app.projects
WHERE (CASE WHEN sqlc.narg('status')::text IS NULL THEN status <> 'deleted' ELSE status = sqlc.narg('status')::text END)
  AND (sqlc.narg('client_id')::uuid IS NULL OR primary_client_id = sqlc.narg('client_id')::uuid);

-- name: ListMyProjects :many
-- Projects a client or staff user reaches by grants / member access (scope=mine).
-- Visibility here is coarse (some active grant exists); authz.Evaluate is still the gate
-- for what the user may do. Archived-hidden projects and deleted projects are excluded.
SELECT p.*, c.name AS client_name, c.code AS client_code,
  COALESCE(pu.live_bytes, 0)::bigint AS live_bytes, COALESCE(pu.live_files, 0)::bigint AS live_files,
  (pp.user_id IS NOT NULL)::boolean AS pinned
FROM app.projects p
JOIN app.users me ON me.id = @user_id
LEFT JOIN app.clients c ON c.id = p.primary_client_id
LEFT JOIN app.project_usage pu ON pu.project_id = p.id
LEFT JOIN app.pinned_projects pp ON pp.user_id = me.id AND pp.project_id = p.id
WHERE p.status <> 'deleted' AND NOT (p.status = 'archived' AND p.archived_mode = 'hidden')
  AND (sqlc.narg('after')::uuid IS NULL OR p.id > sqlc.narg('after')::uuid)
  AND (sqlc.narg('q')::text IS NULL OR p.name ILIKE '%' || sqlc.narg('q')::text || '%'
       OR p.code::text ILIKE '%' || sqlc.narg('q')::text || '%')
  AND (
    EXISTS (SELECT 1 FROM app.project_grants g
            WHERE g.project_id = p.id AND g.revoked_at IS NULL AND (g.expires_at IS NULL OR g.expires_at > now())
              AND ((g.principal_type = 'user' AND g.principal_id = me.id)
                OR (g.principal_type = 'client' AND g.principal_id = me.client_id
                    AND (me.client_role = 'master' OR me.member_access_mode = 'all_client_projects'
                         OR EXISTS (SELECT 1 FROM app.client_member_access a
                                    WHERE a.user_id = me.id AND a.project_id = p.id AND a.revoked_at IS NULL)))))
  )
ORDER BY p.id
LIMIT sqlc.arg('lim');

-- name: UpdateProject :one
UPDATE app.projects SET
  name = COALESCE(sqlc.narg('name'), name),
  code = COALESCE(sqlc.narg('code'), code),
  primary_client_id = CASE WHEN @set_primary_client::boolean THEN sqlc.narg('primary_client_id') ELSE primary_client_id END,
  description = CASE WHEN @set_description::boolean THEN sqlc.narg('description') ELSE description END,
  site_address = CASE WHEN @set_site_address::boolean THEN sqlc.narg('site_address') ELSE site_address END,
  sharing_enabled = COALESCE(sqlc.narg('sharing_enabled'), sharing_enabled),
  archived_mode = COALESCE(sqlc.narg('archived_mode'), archived_mode),
  updated_at = now()
WHERE id = @id AND status <> 'deleted' RETURNING *;

-- name: ArchiveProject :one
UPDATE app.projects SET status = 'archived', archived_at = now(),
  archived_mode = COALESCE(sqlc.narg('archived_mode'), archived_mode), updated_at = now()
WHERE id = @id AND status = 'active' RETURNING *;

-- name: UnarchiveProject :one
UPDATE app.projects SET status = 'active', archived_at = NULL, updated_at = now()
WHERE id = @id AND status = 'archived' RETURNING *;

-- name: MarkProjectDeleted :one
UPDATE app.projects SET status = 'deleted', deleted_at = now(), updated_at = now()
WHERE id = @id AND status <> 'deleted' RETURNING *;

-- name: SetProjectQuota :one
UPDATE app.projects SET quota_bytes = sqlc.narg('quota_bytes'), updated_at = now()
WHERE id = @id AND status <> 'deleted' RETURNING *;

-- name: ProjectCountsForClient :one
SELECT count(*) FILTER (WHERE status = 'active')::bigint AS active_projects,
       count(*) FILTER (WHERE status = 'archived')::bigint AS archived_projects
FROM app.projects WHERE primary_client_id = @client_id;

-- Pinned projects ------------------------------------------------------------

-- name: ListPinnedProjects :many
SELECT * FROM app.pinned_projects WHERE user_id = @user_id ORDER BY position;

-- name: CountPinnedProjects :one
SELECT count(*) FROM app.pinned_projects WHERE user_id = @user_id;

-- name: GetPinnedProject :one
SELECT * FROM app.pinned_projects WHERE user_id = @user_id AND project_id = @project_id;

-- name: NextPinPosition :one
-- Lowest free position 0..7, or -1 when all 8 are used (pin_limit).
SELECT COALESCE((SELECT g::smallint FROM generate_series(0, 7) g
        WHERE NOT EXISTS (SELECT 1 FROM app.pinned_projects x WHERE x.user_id = @user_id AND x.position = g)
        ORDER BY g LIMIT 1), -1)::smallint AS position;

-- name: PinProject :one
INSERT INTO app.pinned_projects (user_id, project_id, position) VALUES (@user_id, @project_id, @position)
RETURNING *;

-- name: UnpinProject :execrows
DELETE FROM app.pinned_projects WHERE user_id = @user_id AND project_id = @project_id;

-- Notification preferences ---------------------------------------------------

-- name: GetNotificationPreferences :one
SELECT * FROM app.notification_preferences WHERE user_id = @user_id;

-- name: UpsertNotificationPreferences :one
INSERT INTO app.notification_preferences (user_id, email_on_share_download, email_on_upload_request_received,
  email_on_quota_warning, email_on_malware_detected)
VALUES (@user_id, @email_on_share_download, @email_on_upload_request_received,
  @email_on_quota_warning, @email_on_malware_detected)
ON CONFLICT (user_id) DO UPDATE SET
  email_on_share_download = EXCLUDED.email_on_share_download,
  email_on_upload_request_received = EXCLUDED.email_on_upload_request_received,
  email_on_quota_warning = EXCLUDED.email_on_quota_warning,
  email_on_malware_detected = EXCLUDED.email_on_malware_detected,
  updated_at = now()
RETURNING *;
