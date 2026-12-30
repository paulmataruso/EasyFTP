-- SPDX-License-Identifier: AGPL-3.0-only

-- name: InsertSignatureRequest :one
INSERT INTO app.signature_requests (id, project_id, node_id, source_version_no, source_sha256, source_name,
  created_by, recipient_email, message, token_hash, field, expires_at, created_at)
VALUES (@id, @project_id, @node_id, @source_version_no, @source_sha256, @source_name,
  @created_by, @recipient_email, sqlc.narg('message'), @token_hash, @field, @expires_at, @created_at)
RETURNING *;

-- name: GetSignatureRequest :one
SELECT * FROM app.signature_requests WHERE id = $1;

-- name: GetSignatureRequestByToken :one
SELECT * FROM app.signature_requests WHERE token_hash = $1;

-- name: ListSignatureRequestsByNode :many
SELECT * FROM app.signature_requests WHERE node_id = @node_id AND project_id = @project_id ORDER BY created_at DESC LIMIT 200;

-- name: ListSignatureRequestsByProject :many
SELECT * FROM app.signature_requests WHERE project_id = $1 ORDER BY created_at DESC LIMIT 500;

-- name: CountOpenSignatureRequests :one
SELECT count(*) FROM app.signature_requests
WHERE created_by = @created_by AND status IN ('sent','viewed') AND expires_at > @now;

-- name: MarkSignatureViewed :execrows
UPDATE app.signature_requests SET status = 'viewed', viewed_at = @now
WHERE id = @id AND status = 'sent' AND expires_at > @now;

-- name: MarkSignatureSigned :execrows
-- The state guard makes signing happen at most once.
UPDATE app.signature_requests SET status = 'signed', signed_at = @now, viewed_at = COALESCE(viewed_at, @now),
  signer_name = @signer_name, signer_ip = @signer_ip, signer_user_agent = @signer_user_agent,
  signature_kind = @signature_kind, result_node_id = @result_node_id
WHERE id = @id AND status IN ('sent','viewed') AND expires_at > @now;

-- name: MarkSignatureDeclined :execrows
UPDATE app.signature_requests SET status = 'declined', decline_reason = sqlc.narg('reason'), signer_ip = @signer_ip,
  signer_user_agent = @signer_user_agent
WHERE id = @id AND status IN ('sent','viewed') AND expires_at > @now;

-- name: CancelSignatureRequest :execrows
UPDATE app.signature_requests SET status = 'canceled' WHERE id = @id AND status IN ('sent','viewed') AND expires_at > @now;
