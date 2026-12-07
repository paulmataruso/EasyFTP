-- Queries for the grants, audit-read and dashboard API handlers (h_grants.go,
-- h_auditapi.go, h_dashboard.go). Prefix GrantsAPI.

-- name: GrantsAPIListGrants :many
-- Grants of a project that are not revoked (expired ones included so they can be extended),
-- with holder display data. Oldest first.
SELECT g.*,
  COALESCE(CASE g.principal_type WHEN 'client' THEN c.name ELSE u.display_name END, '')::text AS holder_name,
  COALESCE(uc.name, '')::text AS holder_client_name,
  COALESCE(cb.display_name, '')::text AS created_by_name, COALESCE(cb.username, '')::text AS created_by_username
FROM app.project_grants g
LEFT JOIN app.clients c ON g.principal_type = 'client' AND c.id = g.principal_id
LEFT JOIN app.users u ON g.principal_type = 'user' AND u.id = g.principal_id
LEFT JOIN app.clients uc ON uc.id = u.client_id
LEFT JOIN app.users cb ON cb.id = g.created_by
WHERE g.project_id = @project_id AND g.revoked_at IS NULL
ORDER BY g.id;

-- name: GrantsAPIGetGrant :one
SELECT g.*,
  COALESCE(CASE g.principal_type WHEN 'client' THEN c.name ELSE u.display_name END, '')::text AS holder_name,
  COALESCE(uc.name, '')::text AS holder_client_name,
  COALESCE(cb.display_name, '')::text AS created_by_name, COALESCE(cb.username, '')::text AS created_by_username
FROM app.project_grants g
LEFT JOIN app.clients c ON g.principal_type = 'client' AND c.id = g.principal_id
LEFT JOIN app.users u ON g.principal_type = 'user' AND u.id = g.principal_id
LEFT JOIN app.clients uc ON uc.id = u.client_id
LEFT JOIN app.users cb ON cb.id = g.created_by
WHERE g.id = @id AND g.project_id = @project_id;

-- name: GrantsAPIListFolderRules :many
SELECT r.*, 
  COALESCE(CASE r.principal_type WHEN 'client' THEN c.name WHEN 'user' THEN u.display_name END, '')::text AS principal_name,
  COALESCE(uc.name, '')::text AS principal_client_name,
  COALESCE(cb.display_name, '')::text AS created_by_name, COALESCE(cb.username, '')::text AS created_by_username
FROM app.folder_rules r
LEFT JOIN app.clients c ON r.principal_type = 'client' AND c.id = r.principal_id
LEFT JOIN app.users u ON r.principal_type = 'user' AND u.id = r.principal_id
LEFT JOIN app.clients uc ON uc.id = u.client_id
LEFT JOIN app.users cb ON cb.id = r.created_by
WHERE r.project_id = @project_id
ORDER BY r.path, r.id;

-- name: GrantsAPIGetFolderRule :one
SELECT r.*, 
  COALESCE(CASE r.principal_type WHEN 'client' THEN c.name WHEN 'user' THEN u.display_name END, '')::text AS principal_name,
  COALESCE(uc.name, '')::text AS principal_client_name,
  COALESCE(cb.display_name, '')::text AS created_by_name, COALESCE(cb.username, '')::text AS created_by_username
FROM app.folder_rules r
LEFT JOIN app.clients c ON r.principal_type = 'client' AND c.id = r.principal_id
LEFT JOIN app.users u ON r.principal_type = 'user' AND u.id = r.principal_id
LEFT JOIN app.clients uc ON uc.id = u.client_id
LEFT JOIN app.users cb ON cb.id = r.created_by
WHERE r.id = @id AND r.project_id = @project_id;

-- name: GrantsAPIDashboardCounts :one
SELECT
  (SELECT count(*) FROM app.users WHERE status <> 'deactivated')::bigint AS users_total,
  (SELECT count(*) FROM app.users WHERE status = 'active')::bigint AS users_active,
  (SELECT count(*) FROM app.users WHERE status = 'invited')::bigint AS users_invited,
  (SELECT count(*) FROM app.clients WHERE status <> 'archived')::bigint AS clients_total,
  (SELECT count(*) FROM app.projects WHERE status = 'active')::bigint AS projects_active,
  (SELECT count(*) FROM app.projects WHERE status = 'archived')::bigint AS projects_archived,
  (SELECT count(*) FROM app.email_outbox WHERE status = 'pending')::bigint AS outbox_pending,
  (SELECT count(*) FROM app.email_outbox WHERE status IN ('failed','dead'))::bigint AS outbox_failed;

-- name: GrantsAPIProjectUsage :many
-- Per-project sizes from the usage rollup (never a file scan). Deleted projects are left out.
SELECT p.id, p.code, p.name, p.quota_bytes,
  COALESCE(u.live_bytes, 0)::bigint AS live_bytes, COALESCE(u.trash_bytes, 0)::bigint AS trash_bytes,
  COALESCE(u.versions_bytes, 0)::bigint AS versions_bytes, COALESCE(u.quarantine_bytes, 0)::bigint AS quarantine_bytes
FROM app.projects p LEFT JOIN app.project_usage u ON u.project_id = p.id
WHERE p.status <> 'deleted'
ORDER BY (COALESCE(u.live_bytes, 0) + COALESCE(u.trash_bytes, 0) + COALESCE(u.versions_bytes, 0) + COALESCE(u.quarantine_bytes, 0)) DESC, p.id;

-- name: GrantsAPIListWebSessions :many
-- Live web sessions (not revoked, neither idle nor absolute expiry passed), newest first.
SELECT s.id, s.user_id, s.created_at, s.last_seen_at, s.ip, u.username, u.display_name, u.kind,
  c.name AS client_name
FROM app.sessions s JOIN app.users u ON u.id = s.user_id
LEFT JOIN app.clients c ON c.id = u.client_id
WHERE s.revoked_at IS NULL AND s.idle_expires_at > now() AND s.absolute_expires_at > now()
  AND (sqlc.narg('user_id')::uuid IS NULL OR s.user_id = sqlc.narg('user_id')::uuid)
ORDER BY s.created_at DESC, s.id DESC
LIMIT 5000;

-- name: GrantsAPIRevokeWebSession :one
UPDATE app.sessions SET revoked_at = now(), revoke_reason = 'admin_ended'
WHERE id = @id AND revoked_at IS NULL AND idle_expires_at > now() AND absolute_expires_at > now()
RETURNING user_id;

-- name: GrantsAPIUserByUsername :one
SELECT u.id, u.username, u.display_name, u.kind, u.client_id, c.name AS client_name
FROM app.users u LEFT JOIN app.clients c ON c.id = u.client_id
WHERE u.username = @username;
