-- Member access mode and client_member_access, project grants and folder rules.

-- name: ListMemberAccessForUser :many
SELECT a.*, p.code AS project_code, p.name AS project_name
FROM app.client_member_access a JOIN app.projects p ON p.id = a.project_id
WHERE a.user_id = @user_id AND (@include_revoked::boolean OR a.revoked_at IS NULL)
ORDER BY p.code;

-- name: ListMemberAccessForProject :many
SELECT * FROM app.client_member_access WHERE project_id = @project_id AND revoked_at IS NULL;

-- name: UpsertMemberAccess :one
-- Grants (or re-activates / changes) one member's access to one project.
INSERT INTO app.client_member_access (user_id, project_id, profile, permissions, created_by)
VALUES (@user_id, @project_id, @profile, sqlc.narg('permissions')::text[], @created_by)
ON CONFLICT (user_id, project_id) DO UPDATE
  SET profile = EXCLUDED.profile, permissions = EXCLUDED.permissions, revoked_at = NULL,
      created_by = EXCLUDED.created_by
RETURNING *;

-- name: RevokeMemberAccess :execrows
UPDATE app.client_member_access SET revoked_at = now()
WHERE user_id = @user_id AND project_id = @project_id AND revoked_at IS NULL;

-- name: RevokeAllMemberAccess :execrows
UPDATE app.client_member_access SET revoked_at = now() WHERE user_id = @user_id AND revoked_at IS NULL;

-- Project grants -------------------------------------------------------------

-- name: CreateProjectGrant :one
INSERT INTO app.project_grants (id, project_id, principal_type, principal_id, profile, permissions, can_share, expires_at, created_by)
VALUES (@id, @project_id, @principal_type, @principal_id, @profile, sqlc.narg('permissions')::text[], @can_share,
        sqlc.narg('expires_at'), @created_by)
RETURNING *;

-- name: GetProjectGrant :one
SELECT * FROM app.project_grants WHERE id = @id AND project_id = @project_id;

-- name: ListProjectGrants :many
-- Active grants have revoked_at NULL; "active now" additionally needs expires_at in the future.
-- holder_name resolves the principal for display.
SELECT g.*,
  CASE g.principal_type WHEN 'client' THEN c.name ELSE u.display_name END AS holder_name,
  (g.revoked_at IS NULL AND (g.expires_at IS NULL OR g.expires_at > now()))::boolean AS is_active
FROM app.project_grants g
LEFT JOIN app.clients c ON g.principal_type = 'client' AND c.id = g.principal_id
LEFT JOIN app.users u ON g.principal_type = 'user' AND u.id = g.principal_id
WHERE g.project_id = @project_id AND (@include_revoked::boolean OR g.revoked_at IS NULL)
ORDER BY g.id;

-- name: ListGrantsForPrincipal :many
SELECT g.*, p.code AS project_code, p.name AS project_name, p.status AS project_status
FROM app.project_grants g JOIN app.projects p ON p.id = g.project_id
WHERE g.principal_type = @principal_type AND g.principal_id = @principal_id
  AND (@include_revoked::boolean OR g.revoked_at IS NULL)
ORDER BY g.id;

-- name: UpdateProjectGrant :one
UPDATE app.project_grants SET
  profile = COALESCE(sqlc.narg('profile'), profile),
  permissions = CASE WHEN @set_permissions::boolean THEN sqlc.narg('permissions')::text[] ELSE permissions END,
  can_share = COALESCE(sqlc.narg('can_share'), can_share),
  expires_at = CASE WHEN @set_expires_at::boolean THEN sqlc.narg('expires_at') ELSE expires_at END
WHERE id = @id AND project_id = @project_id AND revoked_at IS NULL RETURNING *;

-- name: RevokeProjectGrant :one
UPDATE app.project_grants SET revoked_at = now(), revoked_by = @revoked_by
WHERE id = @id AND project_id = @project_id AND revoked_at IS NULL RETURNING *;

-- name: CountGrantAffectedUsers :one
-- Users who gain access through one grant: the user itself, or every active user of
-- the client that the grant's mode reaches (master, all-projects members, selected members).
SELECT CASE g.principal_type
  WHEN 'user' THEN 1
  ELSE (SELECT count(*) FROM app.users u
        WHERE u.client_id = g.principal_id AND u.status IN ('invited','active')
          AND (u.client_role = 'master' OR u.member_access_mode = 'all_client_projects'
               OR EXISTS (SELECT 1 FROM app.client_member_access a
                          WHERE a.user_id = u.id AND a.project_id = g.project_id AND a.revoked_at IS NULL)))
  END::bigint AS affected
FROM app.project_grants g WHERE g.id = @id;

-- name: RevokeGrantsForPrincipal :execrows
UPDATE app.project_grants SET revoked_at = now(), revoked_by = @revoked_by
WHERE principal_type = @principal_type AND principal_id = @principal_id AND revoked_at IS NULL;

-- Folder rules ---------------------------------------------------------------

-- name: CreateFolderRule :one
INSERT INTO app.folder_rules (id, project_id, path, audience, principal_type, principal_id, allowed, created_by)
VALUES (@id, @project_id, @path, @audience, sqlc.narg('principal_type'), sqlc.narg('principal_id'), @allowed, @created_by)
RETURNING *;

-- name: GetFolderRule :one
SELECT * FROM app.folder_rules WHERE id = @id AND project_id = @project_id;

-- name: ListFolderRules :many
SELECT * FROM app.folder_rules WHERE project_id = @project_id ORDER BY path, id;

-- name: UpdateFolderRule :one
UPDATE app.folder_rules SET path = @path, audience = @audience,
  principal_type = sqlc.narg('principal_type'), principal_id = sqlc.narg('principal_id'), allowed = @allowed
WHERE id = @id AND project_id = @project_id RETURNING *;

-- name: DeleteFolderRule :execrows
DELETE FROM app.folder_rules WHERE id = @id AND project_id = @project_id;
