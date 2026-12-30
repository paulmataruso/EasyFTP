-- SPDX-License-Identifier: AGPL-3.0-only

-- DWG and DGN to DXF conversions for the in-browser drawing viewer.
--
-- A job is the cache key of one derived file, DATA_ROOT/previews/<node>/<content_key>.dxf:
-- one per node, content and converter version, so at most one conversion of the
-- same bytes is ever in flight. content_key is the content SHA-256 in hex, or a
-- size and mtime key while the hash is unknown. node_id has no foreign key: rows
-- of trashed or purged nodes are simply stale.
-- +goose Up
CREATE TABLE app.cad_jobs (
  id                uuid PRIMARY KEY,
  project_id        uuid NOT NULL REFERENCES app.projects(id) ON DELETE CASCADE,
  node_id           uuid NOT NULL,
  content_key       text NOT NULL,
  converter_version text NOT NULL,
  status            text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','running','ready','failed')),
  error_code        text,
  requested_by      uuid NOT NULL,
  attempts          integer NOT NULL DEFAULT 0,
  next_attempt_at   timestamptz NOT NULL DEFAULT now(),
  lease_until       timestamptz,
  created_at        timestamptz NOT NULL DEFAULT now(),
  finished_at       timestamptz
);
CREATE UNIQUE INDEX cad_jobs_key ON app.cad_jobs (node_id, content_key, converter_version);
CREATE INDEX cad_jobs_pending ON app.cad_jobs (created_at) WHERE status IN ('pending','running');

GRANT SELECT, INSERT, UPDATE, DELETE ON app.cad_jobs TO easyftp_app, easyftp_worker;
GRANT SELECT ON app.cad_jobs TO easyftp_readonly;

-- +goose Down
DROP TABLE IF EXISTS app.cad_jobs;
