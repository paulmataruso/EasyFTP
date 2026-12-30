-- SPDX-License-Identifier: AGPL-3.0-only

-- In-browser Office editing (OnlyOffice) and file conversion.
--
-- office_edit_sessions is the lightweight "being edited by" lock: at most one active session per
-- file, shared by every co-author (one Document Server doc_key). It never blocks other writers;
-- a save after an outside change keeps the outside content as a version.
-- node_id has no foreign key: rows of trashed or purged nodes are simply stale.
-- +goose Up
CREATE TABLE app.office_edit_sessions (
  id               uuid PRIMARY KEY,
  project_id       uuid NOT NULL REFERENCES app.projects(id) ON DELETE CASCADE,
  node_id          uuid NOT NULL,
  doc_key          text NOT NULL,
  version_no       integer NOT NULL,                  -- node version the session was opened on
  content_sha256   bytea,                             -- latest content the session knows of
  opened_by        uuid NOT NULL,
  participants     uuid[] NOT NULL,                   -- everyone who was given an edit config
  connected        uuid[] NOT NULL DEFAULT '{}',      -- as last reported by the Document Server
  output_node_id   uuid,                              -- set when saves go to a converted sibling (.doc to .docx)
  status           text NOT NULL DEFAULT 'active'
                     CHECK (status IN ('active','saved','closed','expired','superseded','error')),
  opened_at        timestamptz NOT NULL DEFAULT now(),
  last_callback_at timestamptz,
  checked_at       timestamptz,                       -- last liveness check by the worker
  closed_at        timestamptz
);
CREATE UNIQUE INDEX office_edit_sessions_active ON app.office_edit_sessions (node_id) WHERE status = 'active';
CREATE INDEX office_edit_sessions_project ON app.office_edit_sessions (project_id) WHERE status = 'active';

CREATE TABLE app.conversion_jobs (
  id              uuid PRIMARY KEY,
  project_id      uuid NOT NULL REFERENCES app.projects(id) ON DELETE CASCADE,
  source_node_id  uuid NOT NULL,
  source_name     text NOT NULL,
  target          text NOT NULL,
  status          text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued','running','succeeded','failed')),
  error_code      text,
  result_node_id  uuid,
  requested_by    uuid NOT NULL,
  attempts        integer NOT NULL DEFAULT 0,
  next_attempt_at timestamptz NOT NULL DEFAULT now(),
  lease_until     timestamptz,
  created_at      timestamptz NOT NULL DEFAULT now(),
  finished_at     timestamptz
);
CREATE INDEX conversion_jobs_pending ON app.conversion_jobs (created_at) WHERE status IN ('queued','running');
CREATE INDEX conversion_jobs_source ON app.conversion_jobs (source_node_id, created_at DESC);

GRANT SELECT, INSERT, UPDATE, DELETE ON app.office_edit_sessions, app.conversion_jobs TO easyftp_app, easyftp_worker;
GRANT SELECT ON app.office_edit_sessions, app.conversion_jobs TO easyftp_readonly;

-- +goose Down
DROP TABLE IF EXISTS app.conversion_jobs;
DROP TABLE IF EXISTS app.office_edit_sessions;
