-- Settings API: IP rules, email outbox listing, branding asset variants.

-- name: ListIpRulesAdmin :many
SELECT r.id, r.cidr, r.action, r.scope, r.note, r.created_at, r.created_by,
  u.display_name AS creator_name, u.username AS creator_username
FROM app.ip_rules r LEFT JOIN app.users u ON u.id = r.created_by
ORDER BY r.created_at, r.id;

-- name: GetIpRuleAdmin :one
SELECT r.id, r.cidr, r.action, r.scope, r.note, r.created_at, r.created_by,
  u.display_name AS creator_name, u.username AS creator_username
FROM app.ip_rules r LEFT JOIN app.users u ON u.id = r.created_by
WHERE r.id = @id;

-- name: InsertIpRule :one
INSERT INTO app.ip_rules (id, cidr, action, scope, note, created_by)
VALUES (@id, @cidr, @action, @scope, sqlc.narg('note'), sqlc.narg('created_by')) RETURNING *;

-- name: UpdateIpRule :one
UPDATE app.ip_rules SET cidr = @cidr, action = @action, scope = @scope, note = sqlc.narg('note')
WHERE id = @id RETURNING *;

-- name: DeleteIpRule :one
DELETE FROM app.ip_rules WHERE id = @id RETURNING *;

-- name: ListEmailOutboxPage :many
-- Delivery status only: the payload is never selected.
SELECT id, to_address, template, status, attempts, next_attempt_at, sent_at, last_error, created_at
FROM app.email_outbox
WHERE (sqlc.narg('after')::uuid IS NULL OR id < sqlc.narg('after')::uuid)
  AND (sqlc.narg('q')::text IS NULL OR to_address ILIKE '%' || sqlc.narg('q')::text || '%' ESCAPE '\'
       OR template ILIKE '%' || sqlc.narg('q')::text || '%' ESCAPE '\')
ORDER BY id DESC
LIMIT @lim;

-- name: GetEmailOutboxStatus :one
SELECT status FROM app.email_outbox WHERE id = @id;

-- name: GetBrandingAssetVariant :one
-- A variant of an upload shares kind and sha256 (of the sanitised original) with its original row.
SELECT * FROM app.branding_assets WHERE kind = @kind AND variant = @variant AND sha256 = @sha256
ORDER BY created_at DESC LIMIT 1;
