-- SPDX-License-Identifier: AGPL-3.0-only

-- Privileges per database.md section 2. The roles are created by the Postgres
-- init script before migrations run.

-- +goose Up
GRANT USAGE ON SCHEMA app, audit TO easyftp_app, easyftp_worker, easyftp_readonly;

-- app.*: DML for app and worker, SELECT for readonly.
GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA app TO easyftp_app, easyftp_worker;
GRANT SELECT ON ALL TABLES IN SCHEMA app TO easyftp_readonly;
ALTER DEFAULT PRIVILEGES IN SCHEMA app
  GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO easyftp_app, easyftp_worker;
ALTER DEFAULT PRIVILEGES IN SCHEMA app GRANT SELECT ON TABLES TO easyftp_readonly;

-- audit.*: no UPDATE, DELETE or TRUNCATE for any runtime role.
GRANT SELECT ON ALL TABLES IN SCHEMA audit TO easyftp_app, easyftp_worker, easyftp_readonly;
ALTER DEFAULT PRIVILEGES IN SCHEMA audit
  GRANT SELECT ON TABLES TO easyftp_app, easyftp_worker, easyftp_readonly;
-- Writers get INSERT on the content columns only; chain columns belong to seal_batch().
GRANT INSERT (id, recorded_at, occurred_at, writer_xid, content_hash,
              event_type, category, outcome, severity,
              actor_type, actor_user_id, actor_username, actor_kind, actor_role,
              client_id, project_id,
              object_type, object_id, object_name, object_path, target_path,
              previous_value, new_value,
              source, source_ip, user_agent,
              session_ref, request_id, correlation_id, transfer_id,
              failure_reason, metadata, schema_version)
  ON audit.events TO easyftp_app, easyftp_worker;
GRANT INSERT ON audit.attachments TO easyftp_app, easyftp_worker;

GRANT EXECUTE ON FUNCTION audit.seal_batch(integer) TO easyftp_worker;
GRANT EXECUTE ON FUNCTION audit.drop_archived_partition(text) TO easyftp_worker;

-- Lets /readyz compare the applied schema version with the binary's.
GRANT SELECT ON public.goose_db_version TO easyftp_app, easyftp_worker, easyftp_readonly;

-- +goose Down
REVOKE SELECT ON public.goose_db_version FROM easyftp_app, easyftp_worker, easyftp_readonly;
REVOKE EXECUTE ON FUNCTION audit.drop_archived_partition(text) FROM easyftp_worker;
REVOKE EXECUTE ON FUNCTION audit.seal_batch(integer) FROM easyftp_worker;
ALTER DEFAULT PRIVILEGES IN SCHEMA audit
  REVOKE SELECT ON TABLES FROM easyftp_app, easyftp_worker, easyftp_readonly;
ALTER DEFAULT PRIVILEGES IN SCHEMA app REVOKE SELECT ON TABLES FROM easyftp_readonly;
ALTER DEFAULT PRIVILEGES IN SCHEMA app
  REVOKE SELECT, INSERT, UPDATE, DELETE ON TABLES FROM easyftp_app, easyftp_worker;
REVOKE ALL ON ALL TABLES IN SCHEMA audit FROM easyftp_app, easyftp_worker, easyftp_readonly;
REVOKE ALL ON ALL TABLES IN SCHEMA app FROM easyftp_app, easyftp_worker, easyftp_readonly;
REVOKE USAGE ON SCHEMA app, audit FROM easyftp_app, easyftp_worker, easyftp_readonly;
