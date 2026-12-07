-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- Dedupe ledger for protocol operations (audit-system.md section 4.4, the log
-- witness). One row is one occurrence of an SFTPGo operation. The action hook
-- fills the hook side, the log witness the witness side; a row with both sides
-- set was audited once, by the hook. A row with only the witness side means the
-- witness backfilled the audit event. Rows are written in the same transaction
-- as the audit event they describe, under a per-key advisory lock.
CREATE TABLE app.protocol_ops (
  id               bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  base_key         text NOT NULL,            -- sha256 of kind|session|user|fs path|target; no time
  op_kind          text NOT NULL,            -- SFTPGo action name (pre-upload, upload, rename ...)
  op_ts            timestamptz NOT NULL,     -- SFTPGo's own time of the operation
  hook_ns          bigint,                   -- exact hook timestamp (ns): identifies a hook retry
  hook_at          timestamptz,
  hook_event_id    uuid,
  witness_at       timestamptz,
  witness_pos      text,                     -- log "inode:offset" of the matching line
  witness_event_id uuid,
  created_at       timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX protocol_ops_hook_uq ON app.protocol_ops (base_key, hook_ns) WHERE hook_ns IS NOT NULL;
CREATE UNIQUE INDEX protocol_ops_witness_uq ON app.protocol_ops (witness_pos) WHERE witness_pos IS NOT NULL;
CREATE INDEX protocol_ops_key_ts ON app.protocol_ops (base_key, op_ts);
CREATE INDEX protocol_ops_created ON app.protocol_ops (created_at);

-- +goose Down
DROP TABLE IF EXISTS app.protocol_ops;
