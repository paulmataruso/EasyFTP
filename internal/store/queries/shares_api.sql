-- Share links API (phase 7). Tokens are stored only as SHA-256 hashes.

-- name: InsertShareLink :exec
INSERT INTO app.share_links (id, token_hash, kind, project_id, node_id, created_by, label, password_hash,
  require_email_otp, allowed_email_domains, expires_at, max_downloads, max_upload_bytes, notify_on_download)
VALUES (@id, @token_hash, @kind, @project_id, @node_id, @created_by, sqlc.narg('label'), sqlc.narg('password_hash'),
  @require_email_otp, sqlc.narg('allowed_email_domains'), sqlc.narg('expires_at'), sqlc.narg('max_downloads'),
  sqlc.narg('max_upload_bytes'), @notify_on_download);

-- name: ListShareViews :many
-- One shape for create/get/list/admin list/public resolution. Every filter is optional.
-- db_status: revoked | expired | locked | live (none of those; policy "disabled" is decided in Go).
SELECT sl.id, sl.kind, sl.project_id, sl.node_id, sl.created_by, sl.label, sl.password_hash,
  sl.require_email_otp, sl.allowed_email_domains, sl.expires_at, sl.max_downloads, sl.download_count,
  sl.max_upload_bytes, sl.failed_password_attempts, sl.locked_at, sl.created_at, sl.updated_at,
  sl.last_accessed_at, sl.revoked_at, sl.revoked_by, sl.revoke_reason, sl.notify_on_download,
  p.name AS project_name, p.code AS project_code, p.status AS project_status, p.primary_client_id,
  n.kind AS node_kind, n.name AS node_name, n.path AS node_path,
  u.username AS creator_username, u.display_name AS creator_name, u.status AS creator_status,
  u.client_id AS creator_client_id, u.kind AS creator_kind,
  c.status AS client_status, c.sharing_enabled AS client_sharing_enabled,
  c.upload_requests_enabled AS client_upload_requests_enabled,
  (now() > COALESCE(sl.expires_at, 'infinity'::timestamptz))::boolean AS is_expired,
  (sl.locked_at IS NOT NULL AND sl.locked_at > now() - make_interval(secs => @lock_seconds::int))::boolean AS is_locked
FROM app.share_links sl
JOIN app.projects p ON p.id = sl.project_id
JOIN app.users u ON u.id = sl.created_by
LEFT JOIN app.file_nodes n ON n.id = sl.node_id
LEFT JOIN app.clients c ON c.id = u.client_id
WHERE (sqlc.narg('id')::uuid IS NULL OR sl.id = sqlc.narg('id')::uuid)
  AND (sqlc.narg('token_hash')::bytea IS NULL OR sl.token_hash = sqlc.narg('token_hash')::bytea)
  AND (sqlc.narg('created_by')::uuid IS NULL OR sl.created_by = sqlc.narg('created_by')::uuid)
  AND (sqlc.narg('creator_client_id')::uuid IS NULL OR u.client_id = sqlc.narg('creator_client_id')::uuid)
  AND (sqlc.narg('project_id')::uuid IS NULL OR sl.project_id = sqlc.narg('project_id')::uuid)
  AND (sqlc.narg('client_id')::uuid IS NULL OR p.primary_client_id = sqlc.narg('client_id')::uuid
       OR u.client_id = sqlc.narg('client_id')::uuid)
  AND (sqlc.narg('q')::text IS NULL OR sl.label ILIKE '%' || sqlc.narg('q')::text || '%'
       OR n.name ILIKE '%' || sqlc.narg('q')::text || '%' OR p.name ILIKE '%' || sqlc.narg('q')::text || '%')
  AND (sqlc.narg('db_status')::text IS NULL OR CASE sqlc.narg('db_status')::text
        WHEN 'revoked' THEN sl.revoked_at IS NOT NULL
        WHEN 'expired' THEN sl.revoked_at IS NULL AND sl.expires_at IS NOT NULL AND sl.expires_at <= now()
        WHEN 'locked' THEN sl.revoked_at IS NULL AND (sl.expires_at IS NULL OR sl.expires_at > now())
             AND sl.locked_at IS NOT NULL AND sl.locked_at > now() - make_interval(secs => @lock_seconds::int)
        ELSE sl.revoked_at IS NULL AND (sl.expires_at IS NULL OR sl.expires_at > now())
             AND NOT (sl.locked_at IS NOT NULL AND sl.locked_at > now() - make_interval(secs => @lock_seconds::int))
      END)
  AND (sqlc.narg('after')::uuid IS NULL OR sl.id < sqlc.narg('after')::uuid)
ORDER BY sl.id DESC
LIMIT @lim;

-- name: UpdateShareLink :exec
UPDATE app.share_links SET
  label = CASE WHEN @set_label::boolean THEN sqlc.narg('label') ELSE label END,
  expires_at = CASE WHEN @set_expires::boolean THEN sqlc.narg('expires_at') ELSE expires_at END,
  password_hash = CASE WHEN @set_password::boolean THEN sqlc.narg('password_hash') ELSE password_hash END,
  failed_password_attempts = CASE WHEN @set_password::boolean THEN 0 ELSE failed_password_attempts END,
  locked_at = CASE WHEN @set_password::boolean THEN NULL ELSE locked_at END,
  require_email_otp = COALESCE(sqlc.narg('require_email_otp')::boolean, require_email_otp),
  allowed_email_domains = CASE WHEN @set_domains::boolean THEN sqlc.narg('allowed_email_domains') ELSE allowed_email_domains END,
  max_downloads = CASE WHEN @set_max_downloads::boolean THEN sqlc.narg('max_downloads') ELSE max_downloads END,
  max_upload_bytes = CASE WHEN @set_max_upload::boolean THEN sqlc.narg('max_upload_bytes') ELSE max_upload_bytes END,
  notify_on_download = COALESCE(sqlc.narg('notify_on_download')::boolean, notify_on_download),
  updated_at = now()
WHERE id = @id;

-- name: RevokeShareLink :execrows
UPDATE app.share_links SET revoked_at = now(), revoked_by = @revoked_by, revoke_reason = sqlc.narg('reason'), updated_at = now()
WHERE id = @id AND revoked_at IS NULL;

-- name: RegisterSharePasswordFailure :one
-- Counts a wrong password; the link locks for the lock window once max_attempts is reached.
-- A failure after an expired lock starts a new count.
UPDATE app.share_links s SET failed_password_attempts = x.n,
  locked_at = CASE WHEN x.n >= @max_attempts::int THEN now() ELSE NULL END
FROM (SELECT sx.id, CASE WHEN sx.locked_at IS NOT NULL AND sx.locked_at <= now() - make_interval(secs => @lock_seconds::int)
                      THEN 1 ELSE sx.failed_password_attempts + 1 END AS n
      FROM app.share_links sx WHERE sx.id = @id FOR UPDATE) x
WHERE s.id = x.id
RETURNING s.failed_password_attempts, s.locked_at;

-- name: ResetSharePasswordFailures :exec
UPDATE app.share_links SET failed_password_attempts = 0, locked_at = NULL, last_accessed_at = now() WHERE id = @id;

-- name: TouchShareAccess :exec
UPDATE app.share_links SET last_accessed_at = now() WHERE id = @id;

-- name: ClaimShareDownload :one
-- Atomic counter: fails (no row) when the link was revoked or the cap is reached.
UPDATE app.share_links SET download_count = download_count + 1, last_accessed_at = now()
WHERE id = @id AND revoked_at IS NULL AND (max_downloads IS NULL OR download_count < max_downloads)
RETURNING download_count;

-- name: ShareSubtreeTotals :one
SELECT count(*)::bigint AS file_count, COALESCE(sum(size_bytes), 0)::bigint AS total_bytes
FROM app.file_nodes
WHERE project_id = @project_id AND kind = 'file' AND starts_with(path, @prefix::text);

-- name: ListShareSubtreeFiles :many
-- Files strictly below a folder, in path order (zip downloads), keyset on path.
SELECT * FROM app.file_nodes
WHERE project_id = @project_id AND kind = 'file' AND starts_with(path, @prefix::text) AND path > @after_path::text
ORDER BY path
LIMIT @lim;

-- name: InsertShareOtp :exec
-- The code hash binds link, email and code; user_id stays NULL.
INSERT INTO app.one_time_tokens (id, user_id, purpose, token_hash, expires_at)
VALUES (@id, NULL, 'share_email_otp', @token_hash, @expires_at);

-- name: ConsumeShareOtp :execrows
UPDATE app.one_time_tokens SET used_at = now()
WHERE purpose = 'share_email_otp' AND token_hash = @token_hash AND used_at IS NULL AND expires_at > now();
