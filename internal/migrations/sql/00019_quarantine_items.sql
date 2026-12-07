-- SPDX-License-Identifier: AGPL-3.0-only

-- Phase 6: infected files held for admin review (storage.md section 8).
-- +goose Up
CREATE TABLE app.quarantine_items (
  id             uuid PRIMARY KEY,
  project_id     uuid NOT NULL REFERENCES app.projects(id),
  node_id        uuid,
  original_path  text NOT NULL,
  size_bytes     bigint,
  sha256         bytea,
  mime_type      text,
  signature      text NOT NULL,
  storage_key    uuid NOT NULL UNIQUE,                         -- quarantine/<storage_key>
  uploaded_by    uuid,
  uploaded_via   text,
  quarantined_at timestamptz NOT NULL DEFAULT now(),
  purge_after    timestamptz NOT NULL,
  released_at    timestamptz,
  released_by    uuid,
  purged_at      timestamptz
);
CREATE INDEX quarantine_items_open ON app.quarantine_items (quarantined_at DESC) WHERE released_at IS NULL AND purged_at IS NULL;
GRANT SELECT, INSERT, UPDATE, DELETE ON app.quarantine_items TO easyftp_app, easyftp_worker;
GRANT SELECT ON app.quarantine_items TO easyftp_readonly;

-- +goose Down
DROP TABLE IF EXISTS app.quarantine_items;
