-- Settings sections and branding.

-- name: GetSettingsSection :one
SELECT * FROM app.settings WHERE section = @section;

-- name: ListSettingsSections :many
SELECT * FROM app.settings ORDER BY section;

-- name: InsertSettingsSection :one
-- First write of a section (version 1). Fails with a unique violation if it already exists.
INSERT INTO app.settings (section, value, version, updated_at, updated_by)
VALUES (@section, @value, 1, now(), sqlc.narg('updated_by')) RETURNING *;

-- name: UpdateSettingsSection :one
-- Optimistic concurrency: no row when expected_version is stale (409 version_conflict).
UPDATE app.settings SET value = @value, version = version + 1, updated_at = now(), updated_by = sqlc.narg('updated_by')
WHERE section = @section AND version = @expected_version RETURNING *;

-- name: GlobalSharingEnabled :one
-- The global sharing switch: on unless the 'sharing' section says enabled=false (D8).
SELECT COALESCE((SELECT (value->>'enabled')::boolean FROM app.settings WHERE section = 'sharing'), true)::boolean AS enabled;

-- Branding -------------------------------------------------------------------

-- name: GetBrandingState :one
SELECT * FROM app.branding_state WHERE state = @state;

-- name: UpsertBrandingState :one
INSERT INTO app.branding_state (state, company_name, tagline, support_email, support_phone, email_footer,
  brand_color, logo_asset_id, logo_dark_asset_id, favicon_asset_id,
  wordmark_asset_id, wordmark_dark_asset_id, updated_by)
VALUES (@state, @company_name, sqlc.narg('tagline'), sqlc.narg('support_email'), sqlc.narg('support_phone'),
  sqlc.narg('email_footer'), @brand_color, sqlc.narg('logo_asset_id'), sqlc.narg('logo_dark_asset_id'),
  sqlc.narg('favicon_asset_id'), sqlc.narg('wordmark_asset_id'), sqlc.narg('wordmark_dark_asset_id'),
  sqlc.narg('updated_by'))
ON CONFLICT (state) DO UPDATE SET
  company_name = EXCLUDED.company_name, tagline = EXCLUDED.tagline, support_email = EXCLUDED.support_email,
  support_phone = EXCLUDED.support_phone, email_footer = EXCLUDED.email_footer, brand_color = EXCLUDED.brand_color,
  logo_asset_id = EXCLUDED.logo_asset_id, logo_dark_asset_id = EXCLUDED.logo_dark_asset_id,
  favicon_asset_id = EXCLUDED.favicon_asset_id,
  wordmark_asset_id = EXCLUDED.wordmark_asset_id, wordmark_dark_asset_id = EXCLUDED.wordmark_dark_asset_id,
  updated_by = EXCLUDED.updated_by, updated_at = now()
RETURNING *;

-- name: PublishBranding :one
-- Copies the draft over the published row and bumps the published version.
INSERT INTO app.branding_state (state, company_name, tagline, support_email, support_phone, email_footer,
  brand_color, logo_asset_id, logo_dark_asset_id, favicon_asset_id,
  wordmark_asset_id, wordmark_dark_asset_id, version, updated_by)
SELECT 'published', d.company_name, d.tagline, d.support_email, d.support_phone, d.email_footer,
  d.brand_color, d.logo_asset_id, d.logo_dark_asset_id, d.favicon_asset_id,
  d.wordmark_asset_id, d.wordmark_dark_asset_id,
  COALESCE((SELECT version FROM app.branding_state WHERE state = 'published'), 0) + 1, sqlc.narg('updated_by')
FROM app.branding_state d WHERE d.state = 'draft'
ON CONFLICT (state) DO UPDATE SET
  company_name = EXCLUDED.company_name, tagline = EXCLUDED.tagline, support_email = EXCLUDED.support_email,
  support_phone = EXCLUDED.support_phone, email_footer = EXCLUDED.email_footer, brand_color = EXCLUDED.brand_color,
  logo_asset_id = EXCLUDED.logo_asset_id, logo_dark_asset_id = EXCLUDED.logo_dark_asset_id,
  favicon_asset_id = EXCLUDED.favicon_asset_id,
  wordmark_asset_id = EXCLUDED.wordmark_asset_id, wordmark_dark_asset_id = EXCLUDED.wordmark_dark_asset_id,
  version = EXCLUDED.version,
  updated_by = EXCLUDED.updated_by, updated_at = now()
RETURNING *;

-- name: DeleteBrandingState :execrows
DELETE FROM app.branding_state WHERE state = @state;

-- name: GetActiveBrandingAsset :one
SELECT * FROM app.branding_assets WHERE kind = @kind AND variant = @variant AND active
ORDER BY created_at DESC LIMIT 1;

-- name: ListActiveBrandingAssets :many
SELECT * FROM app.branding_assets WHERE active ORDER BY kind, variant;

-- name: GetBrandingAsset :one
SELECT * FROM app.branding_assets WHERE id = @id;

-- name: InsertBrandingAsset :one
INSERT INTO app.branding_assets (id, kind, variant, storage_key, mime_type, width, height, sha256, created_at, created_by, active)
VALUES (@id, @kind, @variant, @storage_key, @mime_type, sqlc.narg('width'), sqlc.narg('height'), @sha256, now(),
        sqlc.narg('created_by'), false)
RETURNING *;

-- name: ActivateBrandingAssets :exec
-- Makes the given assets the active set for their (kind), deactivating older ones.
UPDATE app.branding_assets b SET active = (b.id = ANY(@ids::uuid[]))
WHERE b.kind = ANY(SELECT kind FROM app.branding_assets WHERE id = ANY(@ids::uuid[]));
