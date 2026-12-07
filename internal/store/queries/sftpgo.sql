-- SFTPGo integration (Phase 4): protocol-view inputs and propagation targets.

-- name: ListSFTPGoCandidateProjects :many
-- Projects a user could possibly see over protocols: every live project for company
-- users, otherwise projects with a non-revoked grant to the user or the user's client.
-- This is only a superset; internal/authz decides the effective permissions.
SELECT p.id, p.code, p.name, p.status, p.storage_key, p.quota_bytes, c.name AS client_name
FROM app.projects p
LEFT JOIN app.clients c ON c.id = p.primary_client_id
WHERE p.status IN ('active', 'archived')
  AND (
    EXISTS (SELECT 1 FROM app.users u WHERE u.id = @user_id AND u.kind IN ('admin', 'staff'))
    OR EXISTS (
      SELECT 1 FROM app.project_grants g
      WHERE g.project_id = p.id AND g.revoked_at IS NULL
        AND ((g.principal_type = 'user' AND g.principal_id = @user_id)
          OR (g.principal_type = 'client'
              AND g.principal_id = (SELECT u2.client_id FROM app.users u2 WHERE u2.id = @user_id)))
    )
  )
ORDER BY p.created_at, p.id;

-- name: ListUserIDsForProjectAccess :many
-- Every user who could currently hold the project in a protocol view (propagation target).
SELECT u.id FROM app.users u WHERE u.kind IN ('admin', 'staff')
UNION
SELECT g.principal_id FROM app.project_grants g
WHERE g.project_id = @project_id AND g.revoked_at IS NULL AND g.principal_type = 'user'
UNION
SELECT u.id FROM app.users u
JOIN app.project_grants g ON g.principal_type = 'client' AND g.principal_id = u.client_id
WHERE g.project_id = @project_id AND g.revoked_at IS NULL;

-- name: ListAllUserIDsOfClient :many
SELECT id FROM app.users WHERE client_id = @client_id;

-- name: ListProtocolIPRules :many
-- IP rules that apply to protocol logins (scope protocols or all).
SELECT cidr::text AS cidr, action FROM app.ip_rules WHERE scope IN ('protocols', 'all') ORDER BY cidr::text;

-- name: ListLiveProjectStorageKeys :many
-- Storage keys of every project that needs an SFTPGo folder object.
SELECT storage_key FROM app.projects WHERE status IN ('active', 'archived') ORDER BY created_at, id;
