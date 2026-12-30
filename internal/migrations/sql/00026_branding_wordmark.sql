-- SPDX-License-Identifier: AGPL-3.0-only

-- Header wordmark (app shell, top left), separate from the sign-in logo. Refs app.branding_assets
-- (kind wordmark|wordmark_dark). Null falls back to the logo, then to the built-in EasyFTP wordmark.
-- +goose Up
ALTER TABLE app.branding_state
  ADD COLUMN wordmark_asset_id      uuid REFERENCES app.branding_assets(id),
  ADD COLUMN wordmark_dark_asset_id uuid REFERENCES app.branding_assets(id);

-- +goose Down
ALTER TABLE app.branding_state DROP COLUMN wordmark_asset_id, DROP COLUMN wordmark_dark_asset_id;
