-- Queries of the files API handlers (internal/httpapi/h_files*.go).

-- name: FilesCandidateProjects :many
-- Projects a user might see: every live project when @every (files.access_all), else the
-- projects with an active grant to the user or to the user's client. The caller still
-- evaluates the authz Decision per project; this only narrows the candidates.
SELECT p.id FROM app.projects p
WHERE p.status <> 'deleted'
  AND (@every::boolean OR EXISTS (
    SELECT 1 FROM app.project_grants g
    WHERE g.project_id = p.id AND g.revoked_at IS NULL
      AND ((g.principal_type = 'user' AND g.principal_id = @user_id)
        OR (g.principal_type = 'client' AND g.principal_id = (SELECT u.client_id FROM app.users u WHERE u.id = @user_id)))))
ORDER BY p.id;

-- name: FilesSearchNodes :many
-- Name search scoped to the given projects, keyset-paginated on (name_fold, id).
SELECT * FROM app.file_nodes
WHERE project_id = ANY(@project_ids::uuid[])
  AND name ILIKE '%' || @q::text || '%' ESCAPE '\'
  AND (sqlc.narg('kind')::text IS NULL OR kind = sqlc.narg('kind')::text)
  AND (sqlc.narg('after_fold')::text IS NULL OR (name_fold, id) > (sqlc.narg('after_fold')::text, sqlc.narg('after_id')::uuid))
ORDER BY name_fold, id
LIMIT @lim;

-- name: FilesUserRefs :many
SELECT id, username, display_name FROM app.users WHERE id = ANY(@ids::uuid[]);

-- name: FilesGetJob :one
SELECT * FROM app.jobs WHERE id = @id AND owner_id = @owner_id;

-- name: FilesCancelJob :one
-- A queued job is cancelled at once; a running one is flagged for its worker.
UPDATE app.jobs SET
  state = CASE WHEN state = 'queued' THEN 'cancelled' ELSE state END,
  finished_at = CASE WHEN state = 'queued' THEN now() ELSE finished_at END,
  cancel_requested_at = COALESCE(cancel_requested_at, now()),
  updated_at = now()
WHERE id = @id AND owner_id = @owner_id AND state IN ('queued','running')
RETURNING *;

-- name: FilesListStarred :many
-- A user's stars within the given (authorised) projects, newest first, keyset-paginated.
SELECT sqlc.embed(n), s.created_at AS starred_at
FROM app.stars s JOIN app.file_nodes n ON n.id = s.node_id
WHERE s.user_id = @user_id AND n.project_id = ANY(@project_ids::uuid[])
  AND (sqlc.narg('after_ts')::timestamptz IS NULL OR (s.created_at, n.id) < (sqlc.narg('after_ts')::timestamptz, sqlc.narg('after_id')::uuid))
ORDER BY s.created_at DESC, n.id DESC
LIMIT @lim;

-- name: FilesListRecent :many
-- A user's recent items within the given (authorised) projects, newest first, keyset-paginated.
SELECT sqlc.embed(n), r.at AS recent_at, r.action AS recent_action
FROM app.recent_items r JOIN app.file_nodes n ON n.id = r.node_id
WHERE r.user_id = @user_id AND n.project_id = ANY(@project_ids::uuid[])
  AND (sqlc.narg('after_ts')::timestamptz IS NULL OR (r.at, n.id) < (sqlc.narg('after_ts')::timestamptz, sqlc.narg('after_id')::uuid))
ORDER BY r.at DESC, n.id DESC
LIMIT @lim;
