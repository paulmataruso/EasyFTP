-- SPDX-License-Identifier: AGPL-3.0-only

-- name: InsertEncryptedShare :one
INSERT INTO app.encrypted_shares (id, project_id, node_id, source_version_no, source_sha256, created_by,
  recipient_email, message, code_hash, expires_at, max_opens, size_bytes, cipher_bytes, created_at)
VALUES (@id, @project_id, @node_id, @source_version_no, @source_sha256, @created_by,
  @recipient_email, @message, @code_hash, @expires_at, @max_opens, @size_bytes, @cipher_bytes, @created_at)
RETURNING *;

-- name: GetEncryptedShare :one
SELECT * FROM app.encrypted_shares WHERE id = @id;

-- name: EncryptedShareExists :one
SELECT EXISTS (SELECT 1 FROM app.encrypted_shares WHERE id = @id);

-- name: ListEncryptedSharesByNode :many
SELECT * FROM app.encrypted_shares WHERE node_id = @node_id AND project_id = @project_id
ORDER BY created_at DESC, id LIMIT 500;

-- name: CountActiveEncryptedShares :one
SELECT count(*) FROM app.encrypted_shares
WHERE created_by = @created_by AND status IN ('sent','opened') AND expires_at > @now::timestamptz AND open_count < max_opens;

-- Ciphertext the creator's live shares hold on disk.
-- name: SumLiveEncryptedShareBytes :one
SELECT COALESCE(sum(cipher_bytes), 0)::bigint FROM app.encrypted_shares
WHERE created_by = @created_by AND status IN ('sent','opened') AND expires_at > @now::timestamptz AND blob_deleted_at IS NULL;

-- Serialises one creator's inserts so the limits hold (released at commit).
-- name: LockEncryptedShareQuota :exec
SELECT pg_advisory_xact_lock(hashtextextended('encshare:' || @created_by::text, 0));

-- name: MarkEncryptedShareEmailed :exec
UPDATE app.encrypted_shares SET email_sent = true WHERE id = @id;

-- name: RevokeEncryptedShare :execrows
UPDATE app.encrypted_shares SET status = 'revoked', revoked_at = @now::timestamptz
WHERE id = @id AND status IN ('sent','opened') AND expires_at > @now::timestamptz;

-- Counts a code attempt before the code is checked, so parallel guesses cannot
-- get past the lockout. No row means the share is locked.
-- name: ReserveEncryptedShareAttempt :one
UPDATE app.encrypted_shares SET
  failed_attempts = CASE WHEN locked_until IS NULL THEN failed_attempts + 1 ELSE 1 END,
  locked_until = CASE WHEN (CASE WHEN locked_until IS NULL THEN failed_attempts + 1 ELSE 1 END) >= @max_attempts::integer
                      THEN @lock_until::timestamptz ELSE NULL END
WHERE id = @id AND (locked_until IS NULL OR locked_until <= @now::timestamptz)
RETURNING *;

-- Gives back an attempt whose code was never checked (the hasher was busy).
-- name: ReleaseEncryptedShareAttempt :exec
UPDATE app.encrypted_shares SET failed_attempts = GREATEST(failed_attempts - 1, 0), locked_until = NULL WHERE id = @id;

-- name: ConsumeEncryptedShareOpen :one
UPDATE app.encrypted_shares SET open_count = open_count + 1, status = 'opened',
  opened_at = COALESCE(opened_at, @now::timestamptz), failed_attempts = 0, locked_until = NULL
WHERE id = @id AND status IN ('sent','opened') AND expires_at > @now::timestamptz AND open_count < max_opens
RETURNING *;

-- name: ExpireEncryptedShares :exec
UPDATE app.encrypted_shares SET status = 'expired'
WHERE status IN ('sent','opened') AND expires_at <= @now::timestamptz;

-- name: ListDeadEncryptedShares :many
SELECT id FROM app.encrypted_shares
WHERE blob_deleted_at IS NULL AND (status IN ('revoked','expired') OR open_count >= max_opens OR expires_at <= @now::timestamptz)
ORDER BY expires_at;

-- name: MarkEncryptedBlobDeleted :exec
UPDATE app.encrypted_shares SET blob_deleted_at = now() WHERE id = @id;
