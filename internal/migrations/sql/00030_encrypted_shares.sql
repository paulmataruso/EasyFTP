-- SPDX-License-Identifier: AGPL-3.0-only

-- "Email Encrypted" sends (internal/encshare). The ciphertext is the file
-- DATA_ROOT/encrypted/<id>. Neither the AES key nor the one-time code is stored:
-- the key exists only in the link sent to the recipient, and code_hash is an
-- argon2id PHC string (salt and parameters included). The file name and type are
-- encrypted inside the blob. node_id has no foreign key: rows of trashed or
-- purged nodes are simply stale. 'expired' is derived from expires_at until the
-- sweep writes it.
-- +goose Up
CREATE TABLE app.encrypted_shares (
  id                uuid PRIMARY KEY,
  project_id        uuid NOT NULL REFERENCES app.projects(id) ON DELETE CASCADE,
  node_id           uuid NOT NULL,
  source_version_no integer NOT NULL,
  source_sha256     bytea NOT NULL,
  created_by        uuid NOT NULL,
  recipient_email   citext NOT NULL,
  message           text,
  code_hash         text NOT NULL,
  status            text NOT NULL DEFAULT 'sent' CHECK (status IN ('sent','opened','expired','revoked')),
  email_sent        boolean NOT NULL DEFAULT false,
  expires_at        timestamptz NOT NULL,
  max_opens         integer NOT NULL CHECK (max_opens BETWEEN 1 AND 100),
  open_count        integer NOT NULL DEFAULT 0 CHECK (open_count <= max_opens),
  failed_attempts   integer NOT NULL DEFAULT 0,
  locked_until      timestamptz,
  size_bytes        bigint NOT NULL,
  cipher_bytes      bigint NOT NULL,
  blob_deleted_at   timestamptz,
  created_at        timestamptz NOT NULL DEFAULT now(),
  opened_at         timestamptz,
  revoked_at        timestamptz
);
CREATE INDEX encrypted_shares_node ON app.encrypted_shares (node_id, created_at DESC);
CREATE INDEX encrypted_shares_creator ON app.encrypted_shares (created_by, expires_at);
CREATE INDEX encrypted_shares_blobs ON app.encrypted_shares (expires_at) WHERE blob_deleted_at IS NULL;

GRANT SELECT, INSERT, UPDATE, DELETE ON app.encrypted_shares TO easyftp_app, easyftp_worker;
GRANT SELECT ON app.encrypted_shares TO easyftp_readonly;

-- +goose Down
DROP TABLE IF EXISTS app.encrypted_shares;
