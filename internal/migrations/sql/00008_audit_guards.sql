-- SPDX-License-Identifier: AGPL-3.0-only

-- Append-only enforcement for audit.*. Rows may only change inside the
-- SECURITY DEFINER functions below, which raise a transaction-local flag.
-- The triggers fire for every role, the owner included.

-- +goose Up
-- +goose StatementBegin
CREATE FUNCTION audit.reject_mutation() RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, audit
AS $$
BEGIN
  RAISE EXCEPTION 'audit.% is append-only (% rejected)', TG_TABLE_NAME, TG_OP
    USING ERRCODE = 'restrict_violation';
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- UPDATE on events is allowed only inside seal_batch(), only once per row
-- (chain_seq still NULL) and only for the four chain columns.
CREATE FUNCTION audit.guard_events_update() RETURNS trigger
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

-- +goose StatementBegin
-- chain_head is a single row advanced only by seal_batch().
CREATE FUNCTION audit.guard_chain_head() RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, audit
AS $$
BEGIN
  IF TG_OP = 'UPDATE' AND current_setting('audit.sealing', true) = 'on' THEN
    RETURN NEW;
  END IF;
  IF TG_OP = 'INSERT' AND current_setting('audit.sealing', true) = 'on' THEN
    RETURN NEW;
  END IF;
  RAISE EXCEPTION 'audit.chain_head may only change inside audit.seal_batch() (% rejected)', TG_OP
    USING ERRCODE = 'restrict_violation';
END
$$;
-- +goose StatementEnd

CREATE TRIGGER events_no_update BEFORE UPDATE ON audit.events
  FOR EACH ROW EXECUTE FUNCTION audit.guard_events_update();
CREATE TRIGGER events_no_delete BEFORE DELETE ON audit.events
  FOR EACH ROW EXECUTE FUNCTION audit.reject_mutation();
CREATE TRIGGER events_no_truncate BEFORE TRUNCATE ON audit.events
  FOR EACH STATEMENT EXECUTE FUNCTION audit.reject_mutation();

CREATE TRIGGER attachments_append_only BEFORE UPDATE OR DELETE ON audit.attachments
  FOR EACH ROW EXECUTE FUNCTION audit.reject_mutation();
CREATE TRIGGER attachments_no_truncate BEFORE TRUNCATE ON audit.attachments
  FOR EACH STATEMENT EXECUTE FUNCTION audit.reject_mutation();

CREATE TRIGGER checkpoints_append_only BEFORE UPDATE OR DELETE ON audit.checkpoints
  FOR EACH ROW EXECUTE FUNCTION audit.reject_mutation();
CREATE TRIGGER checkpoints_no_truncate BEFORE TRUNCATE ON audit.checkpoints
  FOR EACH STATEMENT EXECUTE FUNCTION audit.reject_mutation();

CREATE TRIGGER chain_head_guard BEFORE INSERT OR UPDATE OR DELETE ON audit.chain_head
  FOR EACH ROW EXECUTE FUNCTION audit.guard_chain_head();
CREATE TRIGGER chain_head_no_truncate BEFORE TRUNCATE ON audit.chain_head
  FOR EACH STATEMENT EXECUTE FUNCTION audit.reject_mutation();

-- Phase 3 stubs. The signatures and privilege model are fixed here; the
-- bodies arrive with the sealer (audit-system.md section 5).
-- +goose StatementBegin
CREATE FUNCTION audit.seal_batch(max_rows integer DEFAULT 1000) RETURNS bigint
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
CREATE FUNCTION audit.drop_archived_partition(partition_name text) RETURNS void
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog, audit
AS $$
BEGIN
  RAISE EXCEPTION 'audit.drop_archived_partition is not implemented in this release'
    USING ERRCODE = 'feature_not_supported';
END
$$;
-- +goose StatementEnd

REVOKE ALL ON FUNCTION audit.seal_batch(integer) FROM PUBLIC;
REVOKE ALL ON FUNCTION audit.drop_archived_partition(text) FROM PUBLIC;

-- +goose Down
DROP FUNCTION audit.drop_archived_partition(text);
DROP FUNCTION audit.seal_batch(integer);
DROP TRIGGER chain_head_no_truncate ON audit.chain_head;
DROP TRIGGER chain_head_guard ON audit.chain_head;
DROP TRIGGER checkpoints_no_truncate ON audit.checkpoints;
DROP TRIGGER checkpoints_append_only ON audit.checkpoints;
DROP TRIGGER attachments_no_truncate ON audit.attachments;
DROP TRIGGER attachments_append_only ON audit.attachments;
DROP TRIGGER events_no_truncate ON audit.events;
DROP TRIGGER events_no_delete ON audit.events;
DROP TRIGGER events_no_update ON audit.events;
DROP FUNCTION audit.guard_chain_head();
DROP FUNCTION audit.guard_events_update();
DROP FUNCTION audit.reject_mutation();
