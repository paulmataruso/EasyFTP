-- Demo data status and teardown (internal/httpapi h_demo). The is_demo flag is
-- set at creation by CreateClient/CreateProject/CreateUser. The teardown deletes
-- per-project dependents that do NOT cascade, then the project row (its cascading
-- dependents go with it), then the demo users, then the demo clients.

-- name: CountDemoClients :one
SELECT count(*) FROM app.clients WHERE is_demo;

-- name: CountDemoProjects :one
SELECT count(*) FROM app.projects WHERE is_demo;

-- name: CountDemoFiles :one
SELECT count(*) FROM app.file_nodes n
  JOIN app.projects p ON p.id = n.project_id
  WHERE p.is_demo AND n.kind = 'file';

-- name: ListDemoProjects :many
SELECT id, storage_key, name, primary_client_id FROM app.projects WHERE is_demo ORDER BY created_at;

-- name: ListDemoClients :many
SELECT id, name FROM app.clients WHERE is_demo ORDER BY created_at;

-- name: ListDemoUsers :many
SELECT id, username FROM app.users WHERE is_demo ORDER BY created_at;

-- Per-project teardown of dependents without ON DELETE CASCADE.
-- name: DeleteProjectFileVersions :exec
DELETE FROM app.file_versions WHERE project_id = @project_id;

-- name: DeleteProjectFileNodes :exec
DELETE FROM app.file_nodes WHERE project_id = @project_id;

-- name: DeleteProjectUsage :exec
DELETE FROM app.project_usage WHERE project_id = @project_id;

-- name: DeleteProjectGrants :exec
DELETE FROM app.project_grants WHERE project_id = @project_id;

-- name: DeleteProjectMemberAccess :exec
DELETE FROM app.client_member_access WHERE project_id = @project_id;

-- name: DeleteProjectFolderRules :exec
DELETE FROM app.folder_rules WHERE project_id = @project_id;

-- name: DeleteProjectQuarantine :exec
DELETE FROM app.quarantine_items WHERE project_id = @project_id;

-- name: DeleteProjectTrash :exec
DELETE FROM app.trash_items WHERE project_id = @project_id;

-- name: DeleteDemoProjectRow :execrows
DELETE FROM app.projects WHERE id = @project_id AND is_demo;

-- name: DeleteDemoUsers :execrows
DELETE FROM app.users WHERE is_demo;

-- name: DeleteDemoClients :execrows
DELETE FROM app.clients WHERE is_demo;
