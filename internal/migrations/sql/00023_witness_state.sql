-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- Read position of the SFTPGo log witness. inode and byte_offset identify the
-- first unprocessed byte, so a restart or a log rotation resumes exactly.
CREATE TABLE app.witness_state (
  name              text PRIMARY KEY,         -- 'sftpgo_log'
  inode             bigint NOT NULL,
  byte_offset       bigint NOT NULL,
  head_fingerprint  text NOT NULL DEFAULT '', -- sha256 of the first bytes: detects a replaced file with a reused inode
  backfilled_pending bigint NOT NULL DEFAULT 0, -- backfilled events not yet reported in an alert
  updated_at        timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE IF EXISTS app.witness_state;
