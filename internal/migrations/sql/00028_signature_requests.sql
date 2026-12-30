-- SPDX-License-Identifier: AGPL-3.0-only

-- PDF signature requests (single external signer, token-gated public link).
--
-- source_version_no and source_sha256 pin the exact content that was sent: the
-- signer sees and signs those bytes, even if the file changes afterwards.
-- node_id and result_node_id have no foreign key: rows of trashed or purged
-- nodes are simply stale. Only the SHA-256 of the link token is stored.
-- 'expired' is normally derived from expires_at rather than written.
-- +goose Up
CREATE TABLE app.signature_requests (
  id                uuid PRIMARY KEY,
  project_id        uuid NOT NULL REFERENCES app.projects(id) ON DELETE CASCADE,
  node_id           uuid NOT NULL,
  source_version_no integer NOT NULL,
  source_sha256     bytea NOT NULL,
  source_name       text NOT NULL,
  created_by        uuid NOT NULL,
  recipient_email   citext NOT NULL,
  message           text,
  status            text NOT NULL DEFAULT 'sent'
                      CHECK (status IN ('sent','viewed','signed','declined','expired','canceled')),
  token_hash        bytea NOT NULL,
  field             jsonb NOT NULL,   -- {page, x, y, w, h}: page 1-based, fractions of the displayed page, origin top-left
  expires_at        timestamptz NOT NULL,
  created_at        timestamptz NOT NULL DEFAULT now(),
  viewed_at         timestamptz,
  signed_at         timestamptz,
  signer_name       text,
  signer_ip         text,
  signer_user_agent text,
  signature_kind    text CHECK (signature_kind IN ('typed','drawn')),
  result_node_id    uuid,
  decline_reason    text
);
CREATE UNIQUE INDEX signature_requests_token ON app.signature_requests (token_hash);
CREATE INDEX signature_requests_node ON app.signature_requests (node_id, created_at DESC);
CREATE INDEX signature_requests_project ON app.signature_requests (project_id, created_at DESC);

GRANT SELECT, INSERT, UPDATE, DELETE ON app.signature_requests TO easyftp_app, easyftp_worker;
GRANT SELECT ON app.signature_requests TO easyftp_readonly;

-- +goose Down
DROP TABLE IF EXISTS app.signature_requests;
