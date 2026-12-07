-- Uploads, trash, versions, quarantine and project purge handlers (Phase 6 API).

-- name: UploadsInsertTransfer :exec
INSERT INTO app.transfers (id, direction, source, user_id, project_id, node_id, path, state,
  bytes_expected, bytes_transferred, started_at, last_progress_at, external_ref, client_ip)
VALUES (@id, @direction, @source, sqlc.narg('user_id'), @project_id, sqlc.narg('node_id'), @path, 'started',
  sqlc.narg('bytes_expected'), 0, now(), now(), sqlc.narg('external_ref'), sqlc.narg('client_ip'));

-- name: UploadsGetTransfer :one
SELECT * FROM app.transfers WHERE id = @id;

-- name: UploadsTransferProgress :exec
UPDATE app.transfers SET state = 'in_progress', bytes_transferred = @bytes, last_progress_at = now()
WHERE id = @id AND state IN ('started', 'in_progress');

-- name: UploadsEndTransfer :exec
UPDATE app.transfers SET state = @state::text, ended_at = now(), error = sqlc.narg('error'),
  bytes_transferred = COALESCE(sqlc.narg('bytes')::bigint, bytes_transferred)
WHERE id = @id AND state IN ('started', 'in_progress', 'finalizing');

-- name: UploadsProjectQuota :one
-- Quota, bytes in use (live + trash + versions) and bytes reserved by open web uploads.
SELECT p.quota_bytes,
  COALESCE(u.live_bytes + u.trash_bytes + u.versions_bytes, 0)::bigint AS used_bytes,
  COALESCE((SELECT sum(t.bytes_expected) FROM app.transfers t
            WHERE t.project_id = p.id AND t.direction = 'upload' AND t.source = 'web'
              AND t.state IN ('started', 'in_progress', 'finalizing')), 0)::bigint AS reserved_bytes
FROM app.projects p LEFT JOIN app.project_usage u ON u.project_id = p.id
WHERE p.id = @id;

-- name: UploadsLockProject :exec
SELECT pg_advisory_xact_lock(hashtextextended('uploads:' || @project_id::text, 2));

-- name: UploadsUserRefs :many
SELECT id, username, display_name FROM app.users WHERE id = ANY(@ids::uuid[]);

-- name: UploadsProjectRefs :many
SELECT id, code, name FROM app.projects WHERE id = ANY(@ids::uuid[]);

-- name: UploadsListTrash :many
-- Keyset page (deleted_at DESC, id DESC) of live trash items. user_id restricts to projects the
-- user reaches by grants (coarse; the handler refines per item with authz). A protocol folder
-- delete is shown as one row (the topmost item of its correlation group) with child_count.
SELECT t.id, t.project_id, t.original_path, t.kind, t.size_bytes, t.deleted_at, t.deleted_by, t.deleted_via,
  t.purge_after, t.correlation_id,
  p.code AS project_code, p.name AS project_name,
  du.display_name AS deleted_by_name, du.username AS deleted_by_username,
  (CASE WHEN t.correlation_id IS NULL THEN 1 ELSE
     (SELECT count(*) FROM app.trash_items c
      WHERE c.correlation_id = t.correlation_id AND c.restored_at IS NULL AND c.purged_at IS NULL
        AND (c.id = t.id OR starts_with(c.original_path, t.original_path || '/'))) END)::int AS child_count
FROM app.trash_items t
JOIN app.projects p ON p.id = t.project_id
LEFT JOIN app.users du ON du.id = t.deleted_by
WHERE t.restored_at IS NULL AND t.purged_at IS NULL AND p.status <> 'deleted'
  AND (sqlc.narg('project_id')::uuid IS NULL OR t.project_id = sqlc.narg('project_id')::uuid)
  AND (t.correlation_id IS NULL OR NOT EXISTS (
        SELECT 1 FROM app.trash_items c
        WHERE c.correlation_id = t.correlation_id AND c.restored_at IS NULL AND c.purged_at IS NULL AND c.id <> t.id
          AND starts_with(t.original_path, c.original_path || '/')))
  AND (sqlc.narg('user_id')::uuid IS NULL OR EXISTS (
        SELECT 1 FROM app.users me
        WHERE me.id = sqlc.narg('user_id')::uuid
          AND NOT (p.status = 'archived' AND p.archived_mode = 'hidden')
          AND EXISTS (SELECT 1 FROM app.project_grants g
            WHERE g.project_id = p.id AND g.revoked_at IS NULL AND (g.expires_at IS NULL OR g.expires_at > now())
              AND ((g.principal_type = 'user' AND g.principal_id = me.id)
                OR (g.principal_type = 'client' AND g.principal_id = me.client_id
                    AND (me.client_role = 'master' OR me.member_access_mode = 'all_client_projects'
                         OR EXISTS (SELECT 1 FROM app.client_member_access a
                                    WHERE a.user_id = me.id AND a.project_id = p.id AND a.revoked_at IS NULL)))))))
  AND (sqlc.narg('after_at')::timestamptz IS NULL OR (t.deleted_at, t.id) < (sqlc.narg('after_at')::timestamptz, sqlc.narg('after_id')::uuid))
ORDER BY t.deleted_at DESC, t.id DESC
LIMIT @lim;

-- name: UploadsTrashDescendants :many
-- Live items of the same correlation group below a trashed folder.
SELECT c.id FROM app.trash_items c
WHERE c.correlation_id = @correlation_id AND c.project_id = @project_id AND c.restored_at IS NULL AND c.purged_at IS NULL
  AND starts_with(c.original_path, @prefix::text || '/');

-- name: UploadsNodeVersionRows :many
-- Earlier versions of a node, newest first, with the creator for display.
SELECT v.id, v.node_id, v.project_id, v.size_bytes, v.sha256, v.created_at, v.created_by, v.created_via,
  v.purge_after, v.version_number
FROM app.file_versions v
WHERE v.node_id = @node_id AND v.purged_at IS NULL
ORDER BY v.version_number DESC;

-- name: UploadsInsertFinishedJob :one
INSERT INTO app.jobs (id, kind, state, owner_id, project_id, items_done, items_total, bytes_done, bytes_total,
  correlation_id, created_at, started_at, finished_at, updated_at, error)
VALUES (@id, 'purge', @state::text, @owner_id, @project_id, @items_done, @items_total, @bytes_done, @bytes_total,
  sqlc.narg('correlation_id'), now(), now(), now(), now(), sqlc.narg('error'))
RETURNING *;

-- name: UploadsProjectPurgeQuarantineKeys :many
SELECT storage_key FROM app.quarantine_items WHERE project_id = @project_id AND purged_at IS NULL AND released_at IS NULL;

-- name: UploadsPurgeProjectStars :exec
DELETE FROM app.stars WHERE node_id IN (SELECT n.id FROM app.file_nodes n WHERE n.project_id = @project_id);

-- name: UploadsPurgeProjectRecents :exec
DELETE FROM app.recent_items WHERE node_id IN (SELECT n.id FROM app.file_nodes n WHERE n.project_id = @project_id);

-- name: UploadsPurgeProjectVersions :exec
DELETE FROM app.file_versions WHERE project_id = @project_id;

-- name: UploadsPurgeProjectTrash :exec
DELETE FROM app.trash_items WHERE project_id = @project_id;

-- name: UploadsPurgeProjectQuarantine :exec
DELETE FROM app.quarantine_items WHERE project_id = @project_id;

-- name: UploadsPurgeProjectUsage :exec
DELETE FROM app.project_usage WHERE project_id = @project_id;

-- name: UploadsPurgeProjectTransfers :exec
DELETE FROM app.transfers WHERE project_id = @project_id AND state NOT IN ('started', 'in_progress', 'finalizing');

-- name: UploadsDeleteProjectNodes :exec
-- Removes every file-index row of a project (the project row and the audit history stay).
DELETE FROM app.file_nodes WHERE project_id = @project_id;

-- name: UploadsProjectState :one
SELECT id, code, status, storage_key, primary_client_id FROM app.projects WHERE id = @id;

-- name: UploadsVersionOfNode :one
SELECT * FROM app.file_versions WHERE id = @id AND node_id = @node_id;

-- name: UploadsQuarantineByNode :one
-- The open quarantine item of a node (the API addresses tombstones by node id).
SELECT * FROM app.quarantine_items
WHERE node_id = @node_id AND released_at IS NULL AND purged_at IS NULL
ORDER BY quarantined_at DESC LIMIT 1;

-- name: CountProjectNodesForPurge :one
SELECT count(*) FROM app.file_nodes WHERE project_id = @project_id;
