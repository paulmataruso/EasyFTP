-- SPDX-License-Identifier: AGPL-3.0-only

-- Phase 5: the real audit.seal_batch(), partition maintenance, checkpoint
-- anchor receipts and the privileges the audit worker needs.
--
-- Chain construction (must match internal/audit.ComputeEntryHash exactly):
--   chain_hash_i = SHA-256( chain_hash_{i-1} || content_hash_i || int64be(seq_i)
--                           || int64be(recorded_at_i in microseconds) || uuid_bytes(id_i) )
--   genesis      = SHA-256( 'easyftp-audit-genesis-v1' || installation_id )   (UTF-8 text)

-- +goose Up

-- The installation id and the genesis hash live in the single chain_head row.
ALTER TABLE audit.chain_head ADD COLUMN installation_id text;

-- +goose StatementBegin
DO $$
DECLARE
  v_id text := gen_random_uuid()::text;
  v_genesis bytea := sha256(convert_to('easyftp-audit-genesis-v1' || v_id, 'UTF8'));
BEGIN
  PERFORM set_config('audit.sealing', 'on', true);
  IF EXISTS (SELECT 1 FROM audit.chain_head) THEN
    UPDATE audit.chain_head SET installation_id = v_id, last_seq = 0, last_hash = v_genesis
      WHERE installation_id IS NULL AND last_seq = 0;
  ELSE
    INSERT INTO audit.chain_head (id, last_seq, last_hash, installation_id) VALUES (true, 0, v_genesis, v_id);
  END IF;
  PERFORM set_config('audit.sealing', 'off', true);
END
$$;
-- +goose StatementEnd

ALTER TABLE audit.chain_head ALTER COLUMN installation_id SET NOT NULL;
ALTER TABLE audit.events ADD CONSTRAINT events_content_hash_len CHECK (octet_length(content_hash) = 32);

-- +goose StatementBegin
-- Faster equivalent of 00008's guard: the to_jsonb(NEW) - ... comparison costs
-- about 0.5 ms per row, which dominated sealing. Same rule, explicit columns.
-- A test asserts that every non-chain column of audit.events is listed here.
CREATE OR REPLACE FUNCTION audit.guard_events_update() RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, audit
AS $$
BEGIN
  IF current_setting('audit.sealing', true) IS DISTINCT FROM 'on' THEN
    RAISE EXCEPTION 'audit.events is append-only (UPDATE rejected)'
      USING ERRCODE = 'restrict_violation';
  END IF;
  IF OLD.chain_seq IS NOT NULL THEN
    RAISE EXCEPTION 'audit.events chain columns are write-once'
      USING ERRCODE = 'restrict_violation';
  END IF;
  IF ROW(NEW.id, NEW.recorded_at, NEW.occurred_at, NEW.writer_xid, NEW.content_hash,
         NEW.event_type, NEW.category, NEW.outcome, NEW.severity,
         NEW.actor_type, NEW.actor_user_id, NEW.actor_username, NEW.actor_kind, NEW.actor_role,
         NEW.client_id, NEW.project_id,
         NEW.object_type, NEW.object_id, NEW.object_name, NEW.object_path, NEW.target_path,
         NEW.previous_value, NEW.new_value,
         NEW.source, NEW.source_ip, NEW.user_agent,
         NEW.session_ref, NEW.request_id, NEW.correlation_id, NEW.transfer_id,
         NEW.failure_reason, NEW.metadata, NEW.schema_version)
     IS DISTINCT FROM
     ROW(OLD.id, OLD.recorded_at, OLD.occurred_at, OLD.writer_xid, OLD.content_hash,
         OLD.event_type, OLD.category, OLD.outcome, OLD.severity,
         OLD.actor_type, OLD.actor_user_id, OLD.actor_username, OLD.actor_kind, OLD.actor_role,
         OLD.client_id, OLD.project_id,
         OLD.object_type, OLD.object_id, OLD.object_name, OLD.object_path, OLD.target_path,
         OLD.previous_value, OLD.new_value,
         OLD.source, OLD.source_ip, OLD.user_agent,
         OLD.session_ref, OLD.request_id, OLD.correlation_id, OLD.transfer_id,
         OLD.failure_reason, OLD.metadata, OLD.schema_version) THEN
    RAISE EXCEPTION 'audit.events content columns are immutable'
      USING ERRCODE = 'restrict_violation';
  END IF;
  RETURN NEW;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- seal_batch(max_rows): extends the hash chain by up to max_rows committed,
-- unsealed events and returns how many it sealed.
--   * a transaction-level advisory lock makes concurrent callers harmless (the
--     loser returns 0) and chain_head is also locked FOR UPDATE;
--   * only events whose writer transaction is certainly finished are sealed
--     (writer_xid < xmin of the current snapshot), so an event that commits
--     late can never be skipped and sequence numbers stay gap-free;
--   * events are ordered by (UTC month, writer_xid, recorded_at, id): the month
--     comes first so chain order follows partition order, which lets a whole
--     partition be archived as one contiguous chain segment. During the first
--     15 s of a month, events of the new month are held back so a transaction
--     straddling the boundary cannot be sealed out of month order.
CREATE OR REPLACE FUNCTION audit.seal_batch(max_rows integer DEFAULT 1000) RETURNS bigint
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog, audit
AS $$
DECLARE
  v_head   audit.chain_head%ROWTYPE;
  v_xmin   xid8;
  v_hold   timestamptz;
  v_month  timestamptz;
  v_now    timestamptz;
  v_seq    bigint;
  v_prev   bytea;
  v_hash   bytea;
  v_n      bigint := 0;
  v_upd    bigint;
  r        record;
  a_id     uuid[] := '{}';
  a_rec    timestamptz[] := '{}';
  a_seq    bigint[] := '{}';
  a_prev   bytea[] := '{}';
  a_hash   bytea[] := '{}';
BEGIN
  IF max_rows IS NULL OR max_rows < 1 OR max_rows > 100000 THEN
    RAISE EXCEPTION 'seal_batch: max_rows must be between 1 and 100000' USING ERRCODE = 'invalid_parameter_value';
  END IF;
  IF NOT pg_try_advisory_xact_lock(hashtextextended('easyftp.audit.seal', 0)) THEN
    RETURN 0;
  END IF;
  PERFORM set_config('audit.sealing', 'on', true);

  SELECT * INTO v_head FROM audit.chain_head WHERE id FOR UPDATE;
  IF NOT FOUND THEN
    RAISE EXCEPTION 'seal_batch: audit.chain_head is missing' USING ERRCODE = 'data_corrupted';
  END IF;

  v_xmin  := pg_snapshot_xmin(pg_current_snapshot());
  v_now   := clock_timestamp();
  v_month := date_trunc('month', v_now, 'UTC');
  v_hold  := CASE WHEN v_now < v_month + interval '15 seconds' THEN v_month ELSE 'infinity'::timestamptz END;
  v_seq   := v_head.last_seq;
  v_prev  := v_head.last_hash;

  -- Pass 1: lock the rows and compute the chain (sequential by nature).
  FOR r IN
    SELECT e.id, e.recorded_at, e.content_hash
      FROM audit.events e
     WHERE e.chain_seq IS NULL AND e.writer_xid < v_xmin AND e.recorded_at < v_hold
     ORDER BY date_trunc('month', e.recorded_at, 'UTC'), e.writer_xid, e.recorded_at, e.id
     LIMIT max_rows
       FOR UPDATE
  LOOP
    v_seq  := v_seq + 1;
    v_hash := sha256(v_prev || r.content_hash || int8send(v_seq)
                     || int8send(round(extract(epoch FROM r.recorded_at) * 1000000)::bigint)
                     || uuid_send(r.id));
    a_id := a_id || r.id; a_rec := a_rec || r.recorded_at; a_seq := a_seq || v_seq;
    a_prev := a_prev || v_prev; a_hash := a_hash || v_hash;
    v_prev := v_hash;
    v_n := v_n + 1;
  END LOOP;

  -- Pass 2: one set-based UPDATE (a row-by-row UPDATE is ~20x slower).
  IF v_n > 0 THEN
    UPDATE audit.events e
       SET chain_seq = u.s, prev_hash = u.p, chain_hash = u.h, sealed_at = v_now
      FROM unnest(a_id, a_rec, a_seq, a_prev, a_hash) AS u(id, rec, s, p, h)
     WHERE e.id = u.id AND e.recorded_at = u.rec AND e.chain_seq IS NULL;
    GET DIAGNOSTICS v_upd = ROW_COUNT;
    IF v_upd <> v_n THEN
      RAISE EXCEPTION 'seal_batch: sealed % of % locked events', v_upd, v_n USING ERRCODE = 'data_corrupted';
    END IF;
    UPDATE audit.chain_head SET last_seq = v_seq, last_hash = v_prev WHERE id;
  END IF;
  PERFORM set_config('audit.sealing', 'off', true);
  RETURN v_n;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- Creates the monthly partitions of audit.events from the current month up to
-- months_ahead months in the future. Returns how many were created.
CREATE FUNCTION audit.ensure_partitions(months_ahead integer DEFAULT 12) RETURNS integer
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog, audit
AS $$
DECLARE
  m date;
  n integer := 0;
  nm text;
BEGIN
  IF months_ahead IS NULL OR months_ahead < 0 OR months_ahead > 60 THEN
    RAISE EXCEPTION 'ensure_partitions: months_ahead must be between 0 and 60' USING ERRCODE = 'invalid_parameter_value';
  END IF;
  FOR i IN 0..months_ahead LOOP
    m := (date_trunc('month', now() AT TIME ZONE 'UTC') + make_interval(months => i))::date;
    nm := 'events_' || to_char(m, 'YYYY_MM');
    IF to_regclass(format('audit.%I', nm)) IS NULL THEN
      EXECUTE format('CREATE TABLE audit.%I PARTITION OF audit.events FOR VALUES FROM (%L) TO (%L)',
        nm, m::timestamp AT TIME ZONE 'UTC', (m + interval '1 month')::timestamp AT TIME ZONE 'UTC');
      n := n + 1;
    END IF;
  END LOOP;
  RETURN n;
END
$$;
-- +goose StatementEnd

-- Anchor receipts: audit.checkpoints is append-only, so receipts live apart.
CREATE TABLE audit.checkpoint_anchors (
  chain_seq   bigint      NOT NULL REFERENCES audit.checkpoints (chain_seq),
  sink        text        NOT NULL,
  ref         text        NOT NULL,
  anchored_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (chain_seq, sink)
);
CREATE TRIGGER checkpoint_anchors_append_only BEFORE UPDATE OR DELETE ON audit.checkpoint_anchors
  FOR EACH ROW EXECUTE FUNCTION audit.reject_mutation();
CREATE TRIGGER checkpoint_anchors_no_truncate BEFORE TRUNCATE ON audit.checkpoint_anchors
  FOR EACH STATEMENT EXECUTE FUNCTION audit.reject_mutation();

REVOKE ALL ON FUNCTION audit.ensure_partitions(integer) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION audit.ensure_partitions(integer) TO easyftp_worker;
GRANT SELECT ON audit.checkpoint_anchors TO easyftp_app, easyftp_worker, easyftp_readonly;
GRANT INSERT ON audit.checkpoint_anchors TO easyftp_worker;
GRANT INSERT ON audit.checkpoints TO easyftp_worker;
GRANT INSERT, UPDATE ON audit.verification_runs TO easyftp_worker;

-- Writers must not choose when an event is recorded or which transaction
-- ordering it takes in the chain: both come from column defaults (clock_timestamp(),
-- pg_current_xact_id()), which need no INSERT privilege.
REVOKE INSERT (recorded_at, writer_xid) ON audit.events FROM easyftp_app, easyftp_worker;

-- +goose Down
GRANT INSERT (recorded_at, writer_xid) ON audit.events TO easyftp_app, easyftp_worker;
REVOKE INSERT, UPDATE ON audit.verification_runs FROM easyftp_worker;
REVOKE INSERT ON audit.checkpoints FROM easyftp_worker;
REVOKE ALL ON audit.checkpoint_anchors FROM easyftp_app, easyftp_worker, easyftp_readonly;
DROP TABLE audit.checkpoint_anchors;
DROP FUNCTION audit.ensure_partitions(integer);

-- +goose StatementBegin
-- Restore the Phase 3 stub (00008's Down expects the function to exist).
CREATE OR REPLACE FUNCTION audit.seal_batch(max_rows integer DEFAULT 1000) RETURNS bigint
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog, audit
AS $$
BEGIN
  PERFORM set_config('audit.sealing', 'on', true);
  -- Phase 3 stub: nothing is sealed yet.
  PERFORM set_config('audit.sealing', 'off', true);
  RETURN 0;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION audit.guard_events_update() RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, audit
AS $$
BEGIN
  IF current_setting('audit.sealing', true) IS DISTINCT FROM 'on' THEN
    RAISE EXCEPTION 'audit.events is append-only (UPDATE rejected)'
      USING ERRCODE = 'restrict_violation';
  END IF;
  IF OLD.chain_seq IS NOT NULL THEN
    RAISE EXCEPTION 'audit.events chain columns are write-once'
      USING ERRCODE = 'restrict_violation';
  END IF;
  IF (to_jsonb(NEW) - ARRAY['chain_seq','prev_hash','chain_hash','sealed_at'])
     IS DISTINCT FROM
     (to_jsonb(OLD) - ARRAY['chain_seq','prev_hash','chain_hash','sealed_at']) THEN
    RAISE EXCEPTION 'audit.events content columns are immutable'
      USING ERRCODE = 'restrict_violation';
  END IF;
  RETURN NEW;
END
$$;
-- +goose StatementEnd

ALTER TABLE audit.events DROP CONSTRAINT events_content_hash_len;

-- +goose StatementBegin
-- The installation id (and so the genesis hash) cannot be recreated once events
-- are sealed: refuse rather than silently destroy the ability to verify.
DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM audit.chain_head WHERE last_seq > 0) THEN
    RAISE EXCEPTION 'refusing to roll back 00016: the audit chain is not empty (installation id would be lost)';
  END IF;
END
$$;
-- +goose StatementEnd
ALTER TABLE audit.chain_head DROP COLUMN installation_id;
