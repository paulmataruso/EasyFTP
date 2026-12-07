-- SPDX-License-Identifier: AGPL-3.0-only

-- API gap 7: jobs table (the API's Job, polled via GET /jobs/{id}) and trash_items.correlation_id.
-- River holds the execution queue; this row is the user-visible progress and result record.
-- +goose Up
CREATE TABLE app.jobs (
  id               uuid PRIMARY KEY,
  kind             text NOT NULL CHECK (kind IN ('copy','move','delete','restore','zip_prepare','purge')),
  state            text NOT NULL DEFAULT 'queued'
                     CHECK (state IN ('queued','running','succeeded','failed','cancelled')),
  owner_id         uuid NOT NULL,                      -- job owner (user)
  project_id       uuid,
  items_done       integer NOT NULL DEFAULT 0,
  items_total      integer NOT NULL DEFAULT 0,
  bytes_done       bigint,
  bytes_total      bigint,
  error            text,
  result           jsonb,                              -- BulkResult
  correlation_id   uuid,
  river_job_id     bigint,
  cancel_requested_at timestamptz,
  created_at       timestamptz NOT NULL DEFAULT now(),
  started_at       timestamptz,
  finished_at      timestamptz,
  updated_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON app.jobs (owner_id, created_at DESC);
CREATE INDEX ON app.jobs (state) WHERE state IN ('queued','running');

ALTER TABLE app.trash_items ADD COLUMN correlation_id uuid;   -- groups items deleted together
CREATE INDEX ON app.trash_items (correlation_id) WHERE correlation_id IS NOT NULL;

GRANT SELECT, INSERT, UPDATE, DELETE ON app.jobs TO easyftp_app, easyftp_worker;
GRANT SELECT ON app.jobs TO easyftp_readonly;

-- +goose Down
DROP INDEX app.trash_items_correlation_id_idx;
ALTER TABLE app.trash_items DROP COLUMN correlation_id;
DROP TABLE app.jobs;
