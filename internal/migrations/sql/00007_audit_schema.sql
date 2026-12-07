-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
CREATE TABLE audit.events (
  id              uuid        NOT NULL,                     -- UUIDv7
  recorded_at     timestamptz NOT NULL DEFAULT clock_timestamp(),
  occurred_at     timestamptz NOT NULL,                     -- source clock (e.g. SFTPGo ns timestamp, truncated)
  writer_xid      xid8        NOT NULL DEFAULT pg_current_xact_id(),
  content_hash    bytea       NOT NULL,                     -- SHA-256(JCS(event content)), computed by writer
  -- chain fields: written once by audit.seal_batch(); NULL until sealed
  chain_seq       bigint,
  prev_hash       bytea,
  chain_hash      bytea,
  sealed_at       timestamptz,
  -- content
  event_type      text NOT NULL,                            -- e.g. 'file.upload.completed'
  category        text NOT NULL,                            -- auth|file|folder|account|project|share|admin|security|system|audit
  outcome         text NOT NULL CHECK (outcome IN ('success','failure','denied','partial','unknown')),
  severity        text NOT NULL DEFAULT 'info' CHECK (severity IN ('debug','info','notice','warning','critical')),
  actor_type      text NOT NULL CHECK (actor_type IN ('user','share_link','anonymous','system')),
  actor_user_id   uuid, actor_username text, actor_kind text, actor_role text,
  client_id       uuid, project_id uuid,
  object_type     text, object_id uuid, object_name text, object_path text, target_path text,
  previous_value  jsonb, new_value jsonb,
  source          text NOT NULL,     -- web|api|share|sftp|scp|ftp|ftps|webdav|worker|system|cli|reconciler
  source_ip       inet, user_agent text,
  session_ref     text,              -- web session id (never the token) | sftpgo session id
  request_id      text, correlation_id uuid, transfer_id uuid,
  failure_reason  text,
  metadata        jsonb NOT NULL DEFAULT '{}'::jsonb,
  schema_version  smallint NOT NULL DEFAULT 1,
  PRIMARY KEY (id, recorded_at)
) PARTITION BY RANGE (recorded_at);                         -- monthly partitions, created ahead by the worker

CREATE UNIQUE INDEX events_chain_seq ON audit.events (chain_seq, recorded_at);
CREATE INDEX events_unsealed     ON audit.events (writer_xid) WHERE chain_seq IS NULL;
CREATE INDEX events_time         ON audit.events (recorded_at DESC);
CREATE INDEX events_actor        ON audit.events (actor_user_id, recorded_at DESC);
CREATE INDEX events_project      ON audit.events (project_id, recorded_at DESC);
CREATE INDEX events_client       ON audit.events (client_id, recorded_at DESC);
CREATE INDEX events_type         ON audit.events (event_type, recorded_at DESC);
CREATE INDEX events_ip           ON audit.events (source_ip, recorded_at DESC) WHERE source_ip IS NOT NULL;
CREATE INDEX events_object       ON audit.events (object_id, recorded_at DESC) WHERE object_id IS NOT NULL;
CREATE INDEX events_name_trgm    ON audit.events USING gin (object_name gin_trgm_ops);
CREATE INDEX events_failures     ON audit.events (recorded_at DESC) WHERE outcome <> 'success';

CREATE TABLE audit.attachments (     -- large payloads (bulk-download manifests); hashed into the parent event
  id uuid PRIMARY KEY, event_id uuid NOT NULL, content jsonb NOT NULL, content_hash bytea NOT NULL,
  recorded_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE TABLE audit.chain_head (      -- single row; updated only by seal_batch()
  id boolean PRIMARY KEY DEFAULT true CHECK (id), last_seq bigint NOT NULL, last_hash bytea NOT NULL
);
CREATE TABLE audit.checkpoints (
  chain_seq bigint PRIMARY KEY, chain_hash bytea NOT NULL, created_at timestamptz NOT NULL,
  key_id text NOT NULL, signature bytea NOT NULL,             -- Ed25519 over (seq || hash || created_at)
  anchor_kind text, anchor_ref text, anchored_at timestamptz   -- external anchoring receipt
);
CREATE TABLE audit.verification_runs (
  id uuid PRIMARY KEY, started_at timestamptz NOT NULL, finished_at timestamptz,
  from_seq bigint, to_seq bigint, result text NOT NULL CHECK (result IN ('running','ok','mismatch','error')),
  first_bad_seq bigint, detail jsonb
);
CREATE TABLE audit.archives (
  partition_name text PRIMARY KEY, range_start timestamptz, range_end timestamptz,
  first_seq bigint, last_seq bigint, first_prev_hash bytea, last_hash bytea, event_count bigint,
  file_path text, file_sha256 bytea, exported_at timestamptz, verified_at timestamptz, dropped_at timestamptz
);

-- Monthly partitions: the current month and the next three. The worker creates
-- further partitions ahead of time in a later phase; until then an insert
-- outside this window fails loudly rather than landing in a catch-all.
-- +goose StatementBegin
DO $$
DECLARE
  m date;
BEGIN
  FOR i IN 0..3 LOOP
    m := (date_trunc('month', now() AT TIME ZONE 'UTC') + make_interval(months => i))::date;
    EXECUTE format(
      'CREATE TABLE audit.%I PARTITION OF audit.events FOR VALUES FROM (%L) TO (%L)',
      'events_' || to_char(m, 'YYYY_MM'),
      m::timestamp AT TIME ZONE 'UTC',
      (m + interval '1 month')::timestamp AT TIME ZONE 'UTC');
  END LOOP;
END
$$;
-- +goose StatementEnd

-- +goose Down
DROP TABLE IF EXISTS audit.archives;
DROP TABLE IF EXISTS audit.verification_runs;
DROP TABLE IF EXISTS audit.checkpoints;
DROP TABLE IF EXISTS audit.chain_head;
DROP TABLE IF EXISTS audit.attachments;
DROP TABLE IF EXISTS audit.events;
