-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- One row per upload/download, regardless of channel. Drives "active transfers",
-- "failed transfers" and the dangling-transfer reconciler.
CREATE TABLE app.transfers (
  id                 uuid PRIMARY KEY,
  direction          text NOT NULL CHECK (direction IN ('upload','download')),
  source             text NOT NULL,          -- web|share|sftp|ftp|ftps|webdav
  user_id            uuid, share_id uuid, project_id uuid, node_id uuid,
  path               text NOT NULL,
  state              text NOT NULL CHECK (state IN
                       ('started','in_progress','finalizing','completed','failed','cancelled','interrupted','unknown')),
  bytes_expected     bigint, bytes_transferred bigint,
  byte_range         int8range,              -- for ranged web downloads
  started_at         timestamptz NOT NULL, last_progress_at timestamptz, ended_at timestamptz,
  external_ref       text,                   -- tus upload id | sftpgo session id
  client_ip          inet,
  error              text
);
CREATE INDEX transfers_open ON app.transfers (state, started_at) WHERE state IN ('started','in_progress','finalizing');
CREATE INDEX transfers_external ON app.transfers (external_ref, path);

-- Write-ahead intent for non-transactional filesystem mutations made by EasyFTP itself
-- (web/API/worker). See audit-system §4.2.
CREATE TABLE app.fs_intents (
  id           uuid PRIMARY KEY,
  op           text NOT NULL,                -- move|rename|copy|delete|mkdir|restore|finalize_upload|purge
  project_id   uuid NOT NULL, actor_id uuid, source text NOT NULL,
  params       jsonb NOT NULL,               -- from/to paths, storage keys
  state        text NOT NULL CHECK (state IN ('pending','applied','failed','recovered')),
  created_at   timestamptz NOT NULL DEFAULT now(), resolved_at timestamptz
);
CREATE INDEX ON app.fs_intents (created_at) WHERE state = 'pending';

-- +goose Down
DROP TABLE IF EXISTS app.fs_intents;
DROP TABLE IF EXISTS app.transfers;
