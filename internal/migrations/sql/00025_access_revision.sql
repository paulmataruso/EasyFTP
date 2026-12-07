-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- Access revision: one counter that moves whenever anything the protocol view or an authz snapshot
-- is computed from changes (users, clients, staff roles, projects, grants, member access, folder
-- rules, ip rules, settings). The SFTPGo hooks cache compiled views and snapshots keyed by it
-- (docs/architecture/file-transfer.md, Latency budget).
--
-- The bump is a DEFERRED constraint trigger: it runs at COMMIT, so the counter and the change become
-- visible atomically, and the single counter row is only locked at the very end of a transaction
-- (no lock-order deadlocks between writers). A reader reads the revision BEFORE loading data, so a
-- cache entry can only ever be older than the data it holds, never newer.
CREATE TABLE app.access_state (
  id  smallint PRIMARY KEY CHECK (id = 1),
  rev bigint NOT NULL DEFAULT 1
);
INSERT INTO app.access_state (id, rev) VALUES (1, 1);

-- +goose StatementBegin
CREATE FUNCTION app.bump_access_rev() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  UPDATE app.access_state SET rev = rev + 1 WHERE id = 1;
  RETURN NULL;
END
$$;
-- +goose StatementEnd

CREATE CONSTRAINT TRIGGER access_rev_clients AFTER INSERT OR UPDATE OR DELETE ON app.clients
  DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION app.bump_access_rev();
CREATE CONSTRAINT TRIGGER access_rev_staff_roles AFTER INSERT OR UPDATE OR DELETE ON app.staff_roles
  DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION app.bump_access_rev();
CREATE CONSTRAINT TRIGGER access_rev_projects AFTER INSERT OR UPDATE OR DELETE ON app.projects
  DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION app.bump_access_rev();
CREATE CONSTRAINT TRIGGER access_rev_grants AFTER INSERT OR UPDATE OR DELETE ON app.project_grants
  DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION app.bump_access_rev();
CREATE CONSTRAINT TRIGGER access_rev_member_access AFTER INSERT OR UPDATE OR DELETE ON app.client_member_access
  DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION app.bump_access_rev();
CREATE CONSTRAINT TRIGGER access_rev_folder_rules AFTER INSERT OR UPDATE OR DELETE ON app.folder_rules
  DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION app.bump_access_rev();
CREATE CONSTRAINT TRIGGER access_rev_ip_rules AFTER INSERT OR UPDATE OR DELETE ON app.ip_rules
  DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION app.bump_access_rev();
CREATE CONSTRAINT TRIGGER access_rev_settings AFTER INSERT OR UPDATE OR DELETE ON app.settings
  DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION app.bump_access_rev();

-- users: every login updates failed_login_count/locked_until/last_login_at, which must NOT move
-- the revision (the hook re-reads the user row on every call anyway); only authz-relevant columns do.
CREATE CONSTRAINT TRIGGER access_rev_users_ins_del AFTER INSERT OR DELETE ON app.users
  DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION app.bump_access_rev();
CREATE CONSTRAINT TRIGGER access_rev_users_upd AFTER UPDATE ON app.users
  DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
  WHEN ((OLD.kind, OLD.username, OLD.display_name, OLD.status, OLD.client_id, OLD.staff_role_id,
         OLD.allowed_protocols, OLD.client_role, OLD.member_access_mode, OLD.security_stamp)
        IS DISTINCT FROM
        (NEW.kind, NEW.username, NEW.display_name, NEW.status, NEW.client_id, NEW.staff_role_id,
         NEW.allowed_protocols, NEW.client_role, NEW.member_access_mode, NEW.security_stamp))
  EXECUTE FUNCTION app.bump_access_rev();

-- +goose Down
DROP TRIGGER IF EXISTS access_rev_users_upd ON app.users;
DROP TRIGGER IF EXISTS access_rev_users_ins_del ON app.users;
DROP TRIGGER IF EXISTS access_rev_settings ON app.settings;
DROP TRIGGER IF EXISTS access_rev_ip_rules ON app.ip_rules;
DROP TRIGGER IF EXISTS access_rev_folder_rules ON app.folder_rules;
DROP TRIGGER IF EXISTS access_rev_member_access ON app.client_member_access;
DROP TRIGGER IF EXISTS access_rev_grants ON app.project_grants;
DROP TRIGGER IF EXISTS access_rev_projects ON app.projects;
DROP TRIGGER IF EXISTS access_rev_staff_roles ON app.staff_roles;
DROP TRIGGER IF EXISTS access_rev_clients ON app.clients;
DROP FUNCTION IF EXISTS app.bump_access_rev();
DROP TABLE IF EXISTS app.access_state;
