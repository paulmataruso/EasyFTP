-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
CREATE TABLE app.share_links (
  id                  uuid PRIMARY KEY,
  token_hash          bytea NOT NULL UNIQUE,        -- SHA-256 of a 256-bit token; the token is shown once
  kind                text NOT NULL CHECK (kind IN ('download','upload_request')),
  project_id          uuid NOT NULL, node_id uuid NOT NULL,   -- file or folder
  created_by          uuid NOT NULL,
  label               text,
  password_hash       text,                          -- argon2id, optional
  require_email_otp   boolean NOT NULL DEFAULT false,
  allowed_email_domains text[],
  expires_at          timestamptz,
  max_downloads       integer, download_count integer NOT NULL DEFAULT 0,
  max_upload_bytes    bigint,
  failed_password_attempts integer NOT NULL DEFAULT 0, locked_at timestamptz,
  created_at          timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(),
  last_accessed_at    timestamptz,
  revoked_at          timestamptz, revoked_by uuid, revoke_reason text
);
CREATE INDEX ON app.share_links (project_id) WHERE revoked_at IS NULL;

CREATE TABLE app.notifications (
  id uuid PRIMARY KEY, user_id uuid NOT NULL, type text NOT NULL, payload jsonb NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(), read_at timestamptz
);
CREATE TABLE app.email_outbox (                     -- transactional outbox; worker delivers
  id uuid PRIMARY KEY, to_address citext NOT NULL, template text NOT NULL, payload jsonb NOT NULL,
  status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','sent','failed','dead')),
  attempts integer NOT NULL DEFAULT 0, next_attempt_at timestamptz NOT NULL DEFAULT now(),
  sent_at timestamptz, last_error text, created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE app.settings (                         -- typed settings documents, one row per section
  section     text PRIMARY KEY,                     -- 'protocols','security','retention','upload','email','branding','sharing' (global on/off switch, on by default per D8),...
  value       jsonb NOT NULL,                       -- validated by Go structs; secrets never stored here
  version     integer NOT NULL,
  updated_at  timestamptz NOT NULL, updated_by uuid
);
CREATE TABLE app.branding_assets (
  id uuid PRIMARY KEY, kind text NOT NULL,          -- logo|logo_dark|favicon|...
  variant text NOT NULL,                            -- original|w480|h64|ico|apple-touch|...
  storage_key uuid NOT NULL, mime_type text NOT NULL, width int, height int,
  sha256 bytea NOT NULL, created_at timestamptz NOT NULL, created_by uuid,
  active boolean NOT NULL DEFAULT false
);

CREATE TABLE app.sftpgo_sync (                      -- what EasyFTP last pushed to SFTPGo, per user
  user_id uuid PRIMARY KEY, definition_hash bytea, synced_at timestamptz, last_error text
);
CREATE TABLE app.ingest_checkpoints (               -- SFTPGo log tailing position etc.
  source text PRIMARY KEY, position jsonb NOT NULL, updated_at timestamptz NOT NULL
);
CREATE TABLE app.ip_rules (
  id uuid PRIMARY KEY, cidr cidr NOT NULL, action text NOT NULL CHECK (action IN ('allow','deny')),
  scope text NOT NULL,                              -- web|protocols|all|admin_web
  note text, created_at timestamptz NOT NULL DEFAULT now(), created_by uuid
);

-- +goose Down
DROP TABLE IF EXISTS app.ip_rules;
DROP TABLE IF EXISTS app.ingest_checkpoints;
DROP TABLE IF EXISTS app.sftpgo_sync;
DROP TABLE IF EXISTS app.branding_assets;
DROP TABLE IF EXISTS app.settings;
DROP TABLE IF EXISTS app.email_outbox;
DROP TABLE IF EXISTS app.notifications;
DROP TABLE IF EXISTS app.share_links;
