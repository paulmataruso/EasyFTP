-- File index, trash, versions, quarantine, scan queue (Phase 6 storage core).

-- name: GetProjectStorage :one
SELECT id, storage_key, primary_client_id, status, quota_bytes FROM app.projects WHERE id = @id;

-- name: ListStorageProjects :many
SELECT id, storage_key, primary_client_id, status FROM app.projects WHERE status <> 'deleted' ORDER BY id;

-- name: LockProjectFiles :exec
-- Serialises mutating file operations of one project (released at commit).
SELECT pg_advisory_xact_lock(hashtextextended(@lock_key::text, 0));

-- name: TryLockJob :one
SELECT pg_try_advisory_xact_lock(hashtextextended(@lock_key::text, 1)) AS locked;

-- name: GetNode :one
SELECT * FROM app.file_nodes WHERE id = @id;

-- name: GetNodeByPath :one
SELECT * FROM app.file_nodes WHERE project_id = @project_id AND path = @path;

-- name: ListNodesByIDs :many
SELECT * FROM app.file_nodes WHERE id = ANY(@ids::uuid[]);

-- name: InsertNode :one
INSERT INTO app.file_nodes (id, project_id, parent_id, kind, name, name_fold, path, size_bytes, fs_mtime, fs_inode,
  sha256, mime_type, name_issue, scan_status, scan_next_at, version_no,
  created_at, created_by, created_via, modified_at, modified_by, modified_via)
VALUES (@id, @project_id, sqlc.narg('parent_id'), @kind, @name, @name_fold, @path, sqlc.narg('size_bytes'), sqlc.narg('fs_mtime'),
  sqlc.narg('fs_inode'), sqlc.narg('sha256'), sqlc.narg('mime_type'), sqlc.narg('name_issue'), @scan_status, sqlc.narg('scan_next_at'),
  @version_no, @created_at, sqlc.narg('created_by'), sqlc.narg('created_via'), @created_at, sqlc.narg('created_by'), sqlc.narg('created_via'))
RETURNING *;

-- name: UpdateNodeContent :one
-- New content at the same path: keeps the node id, resets scan state.
UPDATE app.file_nodes SET size_bytes = sqlc.narg('size_bytes'), fs_mtime = sqlc.narg('fs_mtime'), fs_inode = sqlc.narg('fs_inode'),
  sha256 = sqlc.narg('sha256'), mime_type = sqlc.narg('mime_type'), scan_status = @scan_status, scan_attempts = 0,
  scan_next_at = NULL, scan_signature = NULL, scanned_at = NULL, version_no = @version_no,
  modified_at = now(), modified_by = sqlc.narg('modified_by'), modified_via = sqlc.narg('modified_via'), indexed_at = now()
WHERE id = @id RETURNING *;

-- name: UpdateNodeDrift :one
UPDATE app.file_nodes SET size_bytes = sqlc.narg('size_bytes'), fs_mtime = sqlc.narg('fs_mtime'), fs_inode = sqlc.narg('fs_inode'),
  sha256 = sqlc.narg('sha256'), scan_status = @scan_status, scan_attempts = 0, scan_next_at = NULL, scan_signature = NULL, scanned_at = NULL,
  modified_at = now(), modified_by = NULL, modified_via = 'reconciler', indexed_at = now()
WHERE id = @id RETURNING *;

-- name: TouchNodeFS :exec
UPDATE app.file_nodes SET fs_mtime = sqlc.narg('fs_mtime'), fs_inode = sqlc.narg('fs_inode'), indexed_at = now() WHERE id = @id;

-- name: SetNodeNameIssue :exec
UPDATE app.file_nodes SET name_issue = sqlc.narg('name_issue') WHERE id = @id;

-- name: RelocateNode :one
-- Rename or move (also across projects). Descendants are rewritten by RewriteSubtree.
UPDATE app.file_nodes SET project_id = @project_id, parent_id = sqlc.narg('parent_id'), name = @name, name_fold = @name_fold,
  path = @path, name_issue = sqlc.narg('name_issue'), modified_at = now(), modified_by = sqlc.narg('modified_by'),
  modified_via = sqlc.narg('modified_via'), indexed_at = now()
WHERE id = @id RETURNING *;

-- name: RewriteSubtree :exec
-- Rewrites the path prefix (and project) of every descendant of a directory.
UPDATE app.file_nodes SET project_id = @new_project_id, path = @new_prefix::text || substr(path, length(@old_prefix::text) + 1), indexed_at = now()
WHERE project_id = @old_project_id AND path LIKE @old_like::text ESCAPE '\';

-- name: ListSubtree :many
-- Strict descendants of a directory, shallowest first.
SELECT * FROM app.file_nodes WHERE project_id = @project_id AND path LIKE @pattern::text ESCAPE '\' ORDER BY length(path), path;

-- name: DeleteNodeRow :exec
DELETE FROM app.file_nodes WHERE id = @id;

-- name: DeleteSubtreeRows :exec
DELETE FROM app.file_nodes WHERE project_id = @project_id AND path LIKE @pattern::text ESCAPE '\';

-- name: ListAllNodesForProject :many
SELECT * FROM app.file_nodes WHERE project_id = @project_id ORDER BY path;

-- name: ListChildren :many
SELECT * FROM app.file_nodes
WHERE project_id = @project_id AND parent_id IS NOT DISTINCT FROM sqlc.narg('parent_id')::uuid
ORDER BY (kind = 'dir') DESC,
  CASE WHEN @sort_by::text = 'name' AND NOT @descending::boolean THEN name_fold END ASC NULLS LAST,
  CASE WHEN @sort_by::text = 'name' AND @descending::boolean THEN name_fold END DESC NULLS LAST,
  CASE WHEN @sort_by::text = 'size' AND NOT @descending::boolean THEN size_bytes END ASC NULLS LAST,
  CASE WHEN @sort_by::text = 'size' AND @descending::boolean THEN size_bytes END DESC NULLS LAST,
  CASE WHEN @sort_by::text = 'modified' AND NOT @descending::boolean THEN modified_at END ASC NULLS LAST,
  CASE WHEN @sort_by::text = 'modified' AND @descending::boolean THEN modified_at END DESC NULLS LAST,
  name_fold, id
LIMIT @lim OFFSET @off;

-- name: ChildTotals :one
SELECT count(*) FILTER (WHERE kind = 'dir')::bigint AS folders, count(*) FILTER (WHERE kind = 'file')::bigint AS files,
  COALESCE(sum(size_bytes) FILTER (WHERE kind = 'file'), 0)::bigint AS bytes
FROM app.file_nodes WHERE project_id = @project_id AND parent_id IS NOT DISTINCT FROM sqlc.narg('parent_id')::uuid;

-- name: CountChildren :one
SELECT count(*)::bigint FROM app.file_nodes WHERE parent_id = @id;

-- name: FindSiblingsByFold :many
-- Case-collision lookup inside one folder.
SELECT * FROM app.file_nodes
WHERE project_id = @project_id AND parent_id IS NOT DISTINCT FROM sqlc.narg('parent_id')::uuid AND name_fold = @name_fold;

-- name: SearchNodes :many
SELECT * FROM app.file_nodes WHERE project_id = @project_id AND name ILIKE '%' || @q::text || '%' ORDER BY name_fold, id LIMIT @lim OFFSET @off;

-- Stars and recents ----------------------------------------------------------

-- name: StarNode :exec
INSERT INTO app.stars (user_id, node_id) VALUES (@user_id, @node_id) ON CONFLICT DO NOTHING;

-- name: UnstarNode :exec
DELETE FROM app.stars WHERE user_id = @user_id AND node_id = @node_id;

-- name: StarredAmong :many
SELECT node_id FROM app.stars WHERE user_id = @user_id AND node_id = ANY(@ids::uuid[]);

-- name: ListStarredNodes :many
SELECT n.* FROM app.stars s JOIN app.file_nodes n ON n.id = s.node_id
WHERE s.user_id = @user_id AND (sqlc.narg('project_id')::uuid IS NULL OR n.project_id = sqlc.narg('project_id')::uuid)
ORDER BY s.created_at DESC, n.id LIMIT @lim OFFSET @off;

-- name: UpsertRecent :exec
INSERT INTO app.recent_items (user_id, node_id, action, at) VALUES (@user_id, @node_id, @action, now())
ON CONFLICT (user_id, node_id) DO UPDATE SET action = EXCLUDED.action, at = EXCLUDED.at;

-- name: ListRecentNodes :many
SELECT n.* FROM app.recent_items r JOIN app.file_nodes n ON n.id = r.node_id
WHERE r.user_id = @user_id AND (sqlc.narg('project_id')::uuid IS NULL OR n.project_id = sqlc.narg('project_id')::uuid)
ORDER BY r.at DESC, n.id LIMIT @lim OFFSET @off;

-- Usage ------------------------------------------------------------------------

-- name: AdjustUsage :exec
INSERT INTO app.project_usage (project_id, live_bytes, live_files, trash_bytes, versions_bytes, quarantine_bytes, updated_at)
VALUES (@project_id, GREATEST(@live_bytes::bigint, 0), GREATEST(@live_files::bigint, 0), GREATEST(@trash_bytes::bigint, 0),
  GREATEST(@versions_bytes::bigint, 0), GREATEST(@quarantine_bytes::bigint, 0), now())
ON CONFLICT (project_id) DO UPDATE SET
  live_bytes = GREATEST(app.project_usage.live_bytes + @live_bytes::bigint, 0),
  live_files = GREATEST(app.project_usage.live_files + @live_files::bigint, 0),
  trash_bytes = GREATEST(app.project_usage.trash_bytes + @trash_bytes::bigint, 0),
  versions_bytes = GREATEST(app.project_usage.versions_bytes + @versions_bytes::bigint, 0),
  quarantine_bytes = GREATEST(app.project_usage.quarantine_bytes + @quarantine_bytes::bigint, 0),
  updated_at = now();

-- name: RecomputeUsage :exec
INSERT INTO app.project_usage (project_id, live_bytes, live_files, trash_bytes, versions_bytes, quarantine_bytes, updated_at)
SELECT @project_id::uuid,
  COALESCE((SELECT sum(size_bytes) FROM app.file_nodes WHERE project_id = @project_id AND kind = 'file'), 0),
  (SELECT count(*) FROM app.file_nodes WHERE project_id = @project_id AND kind = 'file'),
  COALESCE((SELECT sum(size_bytes) FROM app.trash_items WHERE project_id = @project_id AND restored_at IS NULL AND purged_at IS NULL), 0),
  COALESCE((SELECT sum(size_bytes) FROM app.file_versions WHERE project_id = @project_id AND purged_at IS NULL), 0),
  COALESCE((SELECT sum(size_bytes) FROM app.quarantine_items WHERE project_id = @project_id AND released_at IS NULL AND purged_at IS NULL), 0),
  now()
ON CONFLICT (project_id) DO UPDATE SET live_bytes = EXCLUDED.live_bytes, live_files = EXCLUDED.live_files,
  trash_bytes = EXCLUDED.trash_bytes, versions_bytes = EXCLUDED.versions_bytes, quarantine_bytes = EXCLUDED.quarantine_bytes, updated_at = now();

-- name: GetUsage :one
SELECT * FROM app.project_usage WHERE project_id = @project_id;

-- Trash ----------------------------------------------------------------------------

-- name: InsertTrashItem :one
INSERT INTO app.trash_items (id, project_id, original_path, kind, size_bytes, storage_key, deleted_at, deleted_by, deleted_via,
  purge_after, correlation_id, node_id, params)
VALUES (@id, @project_id, @original_path, @kind, sqlc.narg('size_bytes'), @storage_key, now(), sqlc.narg('deleted_by'), sqlc.narg('deleted_via'),
  @purge_after, sqlc.narg('correlation_id'), sqlc.narg('node_id'), sqlc.narg('params'))
RETURNING *;

-- name: GetTrashItem :one
SELECT * FROM app.trash_items WHERE id = @id;

-- name: ListTrashItems :many
SELECT * FROM app.trash_items
WHERE restored_at IS NULL AND purged_at IS NULL AND (sqlc.narg('project_id')::uuid IS NULL OR project_id = sqlc.narg('project_id')::uuid)
ORDER BY deleted_at DESC, id LIMIT @lim OFFSET @off;

-- name: ListTrashByCorrelation :many
SELECT * FROM app.trash_items WHERE correlation_id = @correlation_id AND restored_at IS NULL AND purged_at IS NULL ORDER BY original_path;

-- name: MarkTrashRestored :exec
UPDATE app.trash_items SET restored_at = now() WHERE id = @id AND restored_at IS NULL AND purged_at IS NULL;

-- name: MarkTrashPurged :exec
UPDATE app.trash_items SET purged_at = now() WHERE id = @id AND purged_at IS NULL;

-- name: ListExpiredTrash :many
SELECT * FROM app.trash_items WHERE restored_at IS NULL AND purged_at IS NULL AND purge_after <= now() ORDER BY purge_after LIMIT @lim;

-- Versions ---------------------------------------------------------------------------

-- name: InsertVersion :one
INSERT INTO app.file_versions (id, node_id, project_id, storage_key, size_bytes, sha256, mime_type, created_at, created_by, created_via,
  purge_after, version_number)
VALUES (@id, @node_id, @project_id, @storage_key, @size_bytes, sqlc.narg('sha256'), sqlc.narg('mime_type'), now(), sqlc.narg('created_by'),
  sqlc.narg('created_via'), @purge_after, @version_number)
RETURNING *;

-- name: GetVersion :one
SELECT * FROM app.file_versions WHERE id = @id;

-- name: ListNodeVersions :many
SELECT * FROM app.file_versions WHERE node_id = @node_id AND purged_at IS NULL ORDER BY version_number DESC;

-- name: CountNodeVersions :one
SELECT count(*)::bigint FROM app.file_versions WHERE node_id = @node_id AND purged_at IS NULL;

-- name: MarkVersionPurged :exec
UPDATE app.file_versions SET purged_at = now() WHERE id = @id AND purged_at IS NULL;

-- name: ListVersionsOverRetention :many
-- keep_more: purge when beyond the count AND older than the cutoff; keep_less: either.
SELECT id, node_id, project_id, storage_key, size_bytes, created_at, version_number FROM (
  SELECT v.*, row_number() OVER (PARTITION BY node_id ORDER BY version_number DESC) AS rnk
  FROM app.file_versions v WHERE purged_at IS NULL
) x
WHERE CASE WHEN @mode::text = 'keep_less' THEN (rnk > @keep_count::int OR created_at < @cutoff::timestamptz)
           ELSE (rnk > @keep_count::int AND created_at < @cutoff::timestamptz) END
ORDER BY created_at LIMIT @lim;

-- Quarantine -----------------------------------------------------------------------------

-- name: InsertQuarantine :one
INSERT INTO app.quarantine_items (id, project_id, node_id, original_path, size_bytes, sha256, mime_type, signature, storage_key,
  uploaded_by, uploaded_via, purge_after)
VALUES (@id, @project_id, sqlc.narg('node_id'), @original_path, sqlc.narg('size_bytes'), sqlc.narg('sha256'), sqlc.narg('mime_type'),
  @signature, @storage_key, sqlc.narg('uploaded_by'), sqlc.narg('uploaded_via'), @purge_after)
RETURNING *;

-- name: GetQuarantine :one
SELECT * FROM app.quarantine_items WHERE id = @id;

-- name: ListQuarantineItems :many
SELECT * FROM app.quarantine_items
WHERE released_at IS NULL AND purged_at IS NULL AND (sqlc.narg('project_id')::uuid IS NULL OR project_id = sqlc.narg('project_id')::uuid)
ORDER BY quarantined_at DESC, id LIMIT @lim OFFSET @off;

-- name: MarkQuarantineReleased :exec
UPDATE app.quarantine_items SET released_at = now(), released_by = sqlc.narg('released_by') WHERE id = @id AND released_at IS NULL AND purged_at IS NULL;

-- name: MarkQuarantinePurged :exec
UPDATE app.quarantine_items SET purged_at = now() WHERE id = @id AND purged_at IS NULL;

-- name: ListExpiredQuarantine :many
SELECT * FROM app.quarantine_items WHERE released_at IS NULL AND purged_at IS NULL AND purge_after <= now() ORDER BY purge_after LIMIT @lim;

-- Scan queue -------------------------------------------------------------------------------

-- name: SetScanResult :one
-- Applies a scan outcome only while the node still holds the content that was scanned.
UPDATE app.file_nodes SET scan_status = @scan_status, scan_signature = sqlc.narg('scan_signature'), scanned_at = now(),
  scan_next_at = NULL, scan_attempts = 0
WHERE id = @id AND scan_status = 'pending' AND sha256 IS NOT DISTINCT FROM sqlc.narg('expect_sha256')::bytea
RETURNING *;

-- name: BumpScanAttempt :one
UPDATE app.file_nodes SET scan_attempts = @attempts::int, scan_status = @new_status::text,
  scan_next_at = now() + make_interval(secs => @backoff_secs::int)
WHERE id = @id AND scan_status = 'pending' RETURNING *;

-- name: RequeueScan :exec
UPDATE app.file_nodes SET scan_status = 'pending', scan_attempts = 0, scan_next_at = NULL, scan_signature = NULL
WHERE id = @id AND kind = 'file';

-- name: SetNodeSHA256 :exec
UPDATE app.file_nodes SET sha256 = @sha256 WHERE id = @id;

-- name: GetSettingsValue :one
SELECT value FROM app.settings WHERE section = @section;

-- name: ListNodesByPaths :many
SELECT * FROM app.file_nodes WHERE project_id = @project_id AND path = ANY(@paths::text[]);

-- name: ListQuarantineByNode :many
SELECT * FROM app.quarantine_items WHERE project_id = @project_id AND original_path = @original_path AND released_at IS NULL AND purged_at IS NULL;
