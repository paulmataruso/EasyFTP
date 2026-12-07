-- SPDX-License-Identifier: AGPL-3.0-only

-- Phase 5: archival. The worker cannot write audit.archives directly; these
-- SECURITY DEFINER functions compute every fact from the partition itself and
-- refuse to drop anything that is not a verified, contiguous, oldest-first
-- chain segment.

-- +goose Up
ALTER TABLE audit.archives ADD COLUMN purged_at timestamptz;

-- +goose StatementBegin
-- Partition facts shared by the functions below. Raises unless p_partition is a
-- monthly partition of audit.events.
CREATE FUNCTION audit.partition_facts(p_partition text,
  OUT range_start timestamptz, OUT range_end timestamptz,
  OUT first_seq bigint, OUT last_seq bigint, OUT first_prev_hash bytea, OUT last_hash bytea,
  OUT event_count bigint, OUT unsealed bigint)
LANGUAGE plpgsql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog, audit
AS $$
DECLARE
  v_oid oid;
  v_bound text;
  v_m text[];
BEGIN
  IF p_partition !~ '^events_[0-9]{4}_[0-9]{2}$' THEN
    RAISE EXCEPTION 'not an audit partition name: %', p_partition USING ERRCODE = 'invalid_parameter_value';
  END IF;
  SELECT c.oid, pg_get_expr(c.relpartbound, c.oid) INTO v_oid, v_bound
    FROM pg_class c JOIN pg_inherits i ON i.inhrelid = c.oid
   WHERE i.inhparent = 'audit.events'::regclass AND c.relnamespace = 'audit'::regnamespace AND c.relname = p_partition;
  IF v_oid IS NULL THEN
    RAISE EXCEPTION 'audit.% is not a partition of audit.events', p_partition USING ERRCODE = 'undefined_table';
  END IF;
  v_m := regexp_match(v_bound, $re$FROM \('([^']+)'\) TO \('([^']+)'\)$re$);
  IF v_m IS NULL THEN
    RAISE EXCEPTION 'unsupported partition bound: %', v_bound;
  END IF;
  range_start := v_m[1]::timestamptz;
  range_end   := v_m[2]::timestamptz;
  EXECUTE format('SELECT count(*), count(*) FILTER (WHERE chain_seq IS NULL), min(chain_seq), max(chain_seq) FROM audit.%I', p_partition)
    INTO event_count, unsealed, first_seq, last_seq;
  IF first_seq IS NOT NULL THEN
    EXECUTE format('SELECT prev_hash FROM audit.%I WHERE chain_seq = $1', p_partition) INTO first_prev_hash USING first_seq;
    EXECUTE format('SELECT chain_hash FROM audit.%I WHERE chain_seq = $1', p_partition) INTO last_hash USING last_seq;
  END IF;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- Checks that the partition is a gap-free, oldest-first segment of the chain:
-- every event sealed, seqs contiguous, no other live event inside or before it
-- (everything older is already archived and dropped), and it starts where the
-- previous archive ended. Raises on any violation.
CREATE FUNCTION audit.assert_archivable(p_partition text) RETURNS void
LANGUAGE plpgsql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog, audit
AS $$
DECLARE
  f record;
  v_other bigint;
  v_prev_last bigint;
BEGIN
  SELECT * INTO f FROM audit.partition_facts(p_partition);
  IF f.unsealed > 0 THEN
    RAISE EXCEPTION 'audit.% still holds % unsealed event(s)', p_partition, f.unsealed USING ERRCODE = 'object_not_in_prerequisite_state';
  END IF;
  IF f.event_count = 0 THEN
    RETURN;
  END IF;
  IF f.last_seq - f.first_seq + 1 <> f.event_count THEN
    RAISE EXCEPTION 'audit.% is not a contiguous chain segment (seq % .. % holds % events)', p_partition, f.first_seq, f.last_seq, f.event_count
      USING ERRCODE = 'object_not_in_prerequisite_state';
  END IF;
  SELECT count(*) INTO v_other FROM audit.events e
   WHERE (e.chain_seq BETWEEN f.first_seq AND f.last_seq AND e.tableoid <> format('audit.%I', p_partition)::regclass)
      OR e.chain_seq < f.first_seq;
  -- chain_seq < first_seq is allowed only for events of already dropped partitions, which no longer exist.
  IF v_other > 0 THEN
    RAISE EXCEPTION 'audit.% is not the oldest live segment of the chain (% foreign event(s) overlap or precede it)', p_partition, v_other
      USING ERRCODE = 'object_not_in_prerequisite_state';
  END IF;
  SELECT max(a.last_seq) INTO v_prev_last FROM audit.archives a WHERE a.partition_name <> p_partition AND a.event_count > 0;
  IF v_prev_last IS NOT NULL AND f.first_seq <> v_prev_last + 1 THEN
    RAISE EXCEPTION 'audit.% starts at seq %, the previous archive ended at %', p_partition, f.first_seq, v_prev_last
      USING ERRCODE = 'object_not_in_prerequisite_state';
  END IF;
  IF v_prev_last IS NULL AND f.first_seq <> 1 THEN
    RAISE EXCEPTION 'audit.% starts at seq % but no earlier archive exists', p_partition, f.first_seq
      USING ERRCODE = 'object_not_in_prerequisite_state';
  END IF;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- Records the export of a partition. Facts come from the partition itself.
CREATE FUNCTION audit.register_archive(p_partition text, p_file_path text, p_file_sha256 bytea) RETURNS audit.archives
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog, audit
AS $$
DECLARE
  f record;
  a audit.archives;
BEGIN
  IF pg_try_advisory_xact_lock(hashtextextended('easyftp.audit.archive', 0)) IS NOT TRUE THEN
    RAISE EXCEPTION 'another archive operation is running' USING ERRCODE = 'lock_not_available';
  END IF;
  PERFORM audit.assert_archivable(p_partition);
  SELECT * INTO f FROM audit.partition_facts(p_partition);
  IF f.event_count > 0 AND (p_file_path IS NULL OR p_file_sha256 IS NULL OR octet_length(p_file_sha256) <> 32) THEN
    RAISE EXCEPTION 'a non-empty partition needs an export file and its SHA-256';
  END IF;
  IF EXISTS (SELECT 1 FROM audit.archives WHERE partition_name = p_partition AND dropped_at IS NOT NULL) THEN
    RAISE EXCEPTION 'audit.% was already archived and dropped', p_partition;
  END IF;
  DELETE FROM audit.archives WHERE partition_name = p_partition;   -- re-export of a not yet dropped partition
  INSERT INTO audit.archives (partition_name, range_start, range_end, first_seq, last_seq, first_prev_hash, last_hash,
                              event_count, file_path, file_sha256, exported_at)
  VALUES (p_partition, f.range_start, f.range_end, f.first_seq, f.last_seq, f.first_prev_hash, f.last_hash,
          f.event_count, p_file_path, p_file_sha256, now())
  RETURNING * INTO a;
  RETURN a;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- The worker re-read the exported file and its hash matched.
CREATE FUNCTION audit.mark_archive_verified(p_partition text, p_file_sha256 bytea) RETURNS void
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog, audit
AS $$
BEGIN
  UPDATE audit.archives SET verified_at = now()
   WHERE partition_name = p_partition AND dropped_at IS NULL
     AND (file_sha256 IS NOT DISTINCT FROM p_file_sha256);
  IF NOT FOUND THEN
    RAISE EXCEPTION 'no pending archive of % with that file hash', p_partition;
  END IF;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- Drops a verified, archived partition. Refuses unless the archive row exists,
-- is verified, still describes the partition exactly, the partition is a
-- contiguous oldest-first segment, and it is older than min_age (never less
-- than 30 days).
DROP FUNCTION audit.drop_archived_partition(text);
CREATE FUNCTION audit.drop_archived_partition(partition_name text, min_age interval DEFAULT interval '1 month') RETURNS void
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog, audit
AS $$
DECLARE
  p_partition text := partition_name;
  a audit.archives;
  f record;
BEGIN
  IF pg_try_advisory_xact_lock(hashtextextended('easyftp.audit.archive', 0)) IS NOT TRUE THEN
    RAISE EXCEPTION 'another archive operation is running' USING ERRCODE = 'lock_not_available';
  END IF;
  SELECT * INTO a FROM audit.archives ar WHERE ar.partition_name = p_partition;
  IF NOT FOUND OR a.verified_at IS NULL OR a.dropped_at IS NOT NULL THEN
    RAISE EXCEPTION 'audit.% has no verified, undropped archive', p_partition USING ERRCODE = 'object_not_in_prerequisite_state';
  END IF;
  IF a.range_end > now() - greatest(min_age, interval '30 days') THEN
    RAISE EXCEPTION 'audit.% is too recent to drop', p_partition USING ERRCODE = 'object_not_in_prerequisite_state';
  END IF;
  PERFORM audit.assert_archivable(p_partition);
  SELECT * INTO f FROM audit.partition_facts(p_partition);
  IF f.event_count IS DISTINCT FROM a.event_count OR f.first_seq IS DISTINCT FROM a.first_seq
     OR f.last_seq IS DISTINCT FROM a.last_seq OR f.last_hash IS DISTINCT FROM a.last_hash
     OR f.first_prev_hash IS DISTINCT FROM a.first_prev_hash THEN
    RAISE EXCEPTION 'audit.% no longer matches its archive record', p_partition USING ERRCODE = 'data_corrupted';
  END IF;
  EXECUTE format('DROP TABLE audit.%I', p_partition);
  UPDATE audit.archives ar SET dropped_at = now() WHERE ar.partition_name = p_partition;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- Marks the archive file as purged after the retention period. The caller
-- deletes the file; the row stays as the record of the segment boundary.
CREATE FUNCTION audit.mark_archive_purged(p_partition text, p_min_age interval) RETURNS void
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog, audit
AS $$
BEGIN
  UPDATE audit.archives SET purged_at = now()
   WHERE partition_name = p_partition AND dropped_at IS NOT NULL AND purged_at IS NULL
     AND range_end < now() - greatest(p_min_age, interval '365 days');
  IF NOT FOUND THEN
    RAISE EXCEPTION 'audit.% is not past its retention period (or not a dropped archive)', p_partition
      USING ERRCODE = 'object_not_in_prerequisite_state';
  END IF;
END
$$;
-- +goose StatementEnd

REVOKE ALL ON FUNCTION audit.partition_facts(text), audit.assert_archivable(text),
  audit.register_archive(text, text, bytea), audit.mark_archive_verified(text, bytea),
  audit.drop_archived_partition(text, interval), audit.mark_archive_purged(text, interval) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION audit.register_archive(text, text, bytea), audit.mark_archive_verified(text, bytea),
  audit.drop_archived_partition(text, interval), audit.mark_archive_purged(text, interval) TO easyftp_worker;

-- +goose Down
DROP FUNCTION audit.mark_archive_purged(text, interval);
DROP FUNCTION audit.drop_archived_partition(text, interval);
DROP FUNCTION audit.mark_archive_verified(text, bytea);
DROP FUNCTION audit.register_archive(text, text, bytea);
DROP FUNCTION audit.assert_archivable(text);
DROP FUNCTION audit.partition_facts(text);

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
REVOKE ALL ON FUNCTION audit.drop_archived_partition(text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION audit.drop_archived_partition(text) TO easyftp_worker;
ALTER TABLE audit.archives DROP COLUMN purged_at;
