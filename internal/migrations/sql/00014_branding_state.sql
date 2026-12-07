-- SPDX-License-Identifier: AGPL-3.0-only

-- API gap 7: branding draft and published state. One row per state; publish copies draft to published.
-- Logo refs point at app.branding_assets (kind logo|logo_dark|favicon; variants are derived rows).
-- +goose Up
CREATE TABLE app.branding_state (
  state                 text PRIMARY KEY CHECK (state IN ('draft','published')),
  company_name          text NOT NULL,
  tagline               text,
  support_email         citext,
  support_phone         text,
  email_footer          text,
  brand_color           text NOT NULL CHECK (brand_color ~ '^#[0-9A-Fa-f]{6}$'),
  logo_asset_id         uuid REFERENCES app.branding_assets(id),
  logo_dark_asset_id    uuid REFERENCES app.branding_assets(id),
  favicon_asset_id      uuid REFERENCES app.branding_assets(id),
  version               integer NOT NULL DEFAULT 1,              -- bumped on publish; exposed opaquely
  created_at            timestamptz NOT NULL DEFAULT now(),
  updated_at            timestamptz NOT NULL DEFAULT now(),
  updated_by            uuid
);

GRANT SELECT, INSERT, UPDATE, DELETE ON app.branding_state TO easyftp_app, easyftp_worker;
GRANT SELECT ON app.branding_state TO easyftp_readonly;

-- +goose Down
DROP TABLE app.branding_state;
