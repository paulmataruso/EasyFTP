-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
CREATE TABLE app.clients (
  id              uuid PRIMARY KEY,
  name            text NOT NULL,
  code            citext NOT NULL UNIQUE,            -- short handle, e.g. "harbor-health"
  status          text NOT NULL DEFAULT 'active' CHECK (status IN ('active','suspended','archived')),
  contact_name    text, contact_email citext, contact_phone text,
  address         text, notes text,
  created_at      timestamptz NOT NULL DEFAULT now(),
  created_by      uuid,
  updated_at      timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE app.staff_roles (
  id              uuid PRIMARY KEY,
  name            text NOT NULL UNIQUE,
  capabilities    text[] NOT NULL,                   -- validated against the capability registry in Go
  built_in        boolean NOT NULL DEFAULT false,
  created_at      timestamptz NOT NULL DEFAULT now(),
  updated_at      timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE app.users (
  id                    uuid PRIMARY KEY,
  kind                  text NOT NULL CHECK (kind IN ('admin','staff','client')),
  username              citext NOT NULL UNIQUE CHECK (username ~ '^[a-z0-9][a-z0-9._-]{2,63}$'),
  email                 citext UNIQUE,
  display_name          text NOT NULL,
  status                text NOT NULL DEFAULT 'invited'
                          CHECK (status IN ('invited','active','suspended','deactivated')),
  client_id             uuid REFERENCES app.clients(id),
  staff_role_id         uuid REFERENCES app.staff_roles(id),
  password_hash         text,                        -- argon2id PHC string; NULL until invitation accepted
  password_changed_at   timestamptz,
  must_change_password  boolean NOT NULL DEFAULT false,
  allowed_protocols     text[] NOT NULL DEFAULT '{}' -- subset of {sftp,ftps,ftp,webdav}; web is always allowed
                          CHECK (allowed_protocols <@ ARRAY['sftp','ftps','ftp','webdav']),
  client_role           text CHECK (client_role IN ('master','member')),  -- required iff kind='client'
  member_access_mode    text CHECK (member_access_mode IN ('all_client_projects','selected')),  -- members only
  failed_login_count    integer NOT NULL DEFAULT 0,
  locked_until          timestamptz,
  last_login_at         timestamptz,
  security_stamp        uuid NOT NULL,               -- rotated on password/suspension change; invalidates caches
  created_at            timestamptz NOT NULL DEFAULT now(),
  created_by            uuid,
  updated_at            timestamptz NOT NULL DEFAULT now(),
  CHECK ((kind = 'client') = (client_id IS NOT NULL)),
  CHECK (kind <> 'staff' OR staff_role_id IS NOT NULL),
  CHECK ((kind = 'client') = (client_role IS NOT NULL)),
  CHECK (member_access_mode IS NULL OR client_role = 'member')
);
CREATE INDEX ON app.users (client_id) WHERE client_id IS NOT NULL;
-- exactly one portal admin; exactly one master per client (deactivated users do not count)
CREATE UNIQUE INDEX one_portal_admin ON app.users ((true)) WHERE kind = 'admin' AND status <> 'deactivated';
CREATE UNIQUE INDEX one_master_per_client ON app.users (client_id)
  WHERE client_role = 'master' AND status <> 'deactivated';

-- per-member project access chosen by the client master (member_access_mode='selected');
-- always bounded by the client's own grant (ceiling), enforced in internal/authz

-- deferred: MFA + app passwords (owner decision D3) — added by a later migration
-- reserved for later phases: app.webauthn_credentials, app.ssh_public_keys

CREATE TABLE app.sessions (
  id                   uuid PRIMARY KEY,
  user_id              uuid NOT NULL REFERENCES app.users(id) ON DELETE CASCADE,
  token_hash           bytea NOT NULL UNIQUE,        -- SHA-256 of a 256-bit random cookie value
  csrf_secret          bytea NOT NULL,
  security_stamp       uuid NOT NULL,                -- must equal users.security_stamp to be valid
  created_at           timestamptz NOT NULL DEFAULT now(),
  last_seen_at         timestamptz NOT NULL DEFAULT now(),
  idle_expires_at      timestamptz NOT NULL,
  absolute_expires_at  timestamptz NOT NULL,
  ip                   inet, user_agent text,
  revoked_at           timestamptz, revoke_reason text
);
CREATE INDEX ON app.sessions (user_id) WHERE revoked_at IS NULL;

CREATE TABLE app.one_time_tokens (                   -- invitations, password resets, email verification
  id uuid PRIMARY KEY, user_id uuid REFERENCES app.users(id) ON DELETE CASCADE,
  purpose text NOT NULL CHECK (purpose IN ('invite','password_reset','email_verify','share_email_otp')),
  token_hash bytea NOT NULL UNIQUE, expires_at timestamptz NOT NULL, used_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE app.auth_throttle (                     -- shared brute-force counters for web + all protocols
  scope text NOT NULL,                               -- 'ip' | 'user' | 'ip_user'
  key   text NOT NULL,
  window_start timestamptz NOT NULL, failures integer NOT NULL,
  PRIMARY KEY (scope, key, window_start)
);

-- +goose Down
DROP TABLE IF EXISTS app.auth_throttle;
DROP TABLE IF EXISTS app.one_time_tokens;
DROP TABLE IF EXISTS app.sessions;
DROP TABLE IF EXISTS app.users;
DROP TABLE IF EXISTS app.staff_roles;
DROP TABLE IF EXISTS app.clients;
