-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
CREATE TABLE app.projects (
  id                 uuid PRIMARY KEY,
  code               citext NOT NULL UNIQUE,          -- human reference, e.g. "2026-014"
  name               text NOT NULL,
  primary_client_id  uuid REFERENCES app.clients(id),
  status             text NOT NULL DEFAULT 'active' CHECK (status IN ('active','archived','deleted')),
  archived_mode      text NOT NULL DEFAULT 'read_only' CHECK (archived_mode IN ('read_only','hidden')),
  description        text, site_address text,
  quota_bytes        bigint CHECK (quota_bytes IS NULL OR quota_bytes > 0),
  sharing_enabled    boolean NOT NULL DEFAULT true,   -- admin per-project off switch; sharing is on by default (D8)
  storage_key        uuid NOT NULL UNIQUE,            -- directory name on disk; never derived from the display name
  created_at         timestamptz NOT NULL DEFAULT now(), created_by uuid,
  updated_at         timestamptz NOT NULL DEFAULT now(),
  archived_at        timestamptz, deleted_at timestamptz
);

CREATE TABLE app.project_grants (
  id              uuid PRIMARY KEY,
  project_id      uuid NOT NULL REFERENCES app.projects(id),
  principal_type  text NOT NULL CHECK (principal_type IN ('client','user')),
  principal_id    uuid NOT NULL,
  profile         text NOT NULL CHECK (profile IN ('full','contributor','read_only','upload_only','custom')),
  permissions     text[],                              -- only for profile='custom'
  can_share       boolean NOT NULL DEFAULT true,    -- D8: on with any profile that includes download; admin may withhold per grant
  expires_at      timestamptz,
  created_at      timestamptz NOT NULL DEFAULT now(), created_by uuid NOT NULL,
  revoked_at      timestamptz, revoked_by uuid
);
CREATE UNIQUE INDEX project_grants_one_active
  ON app.project_grants (project_id, principal_type, principal_id) WHERE revoked_at IS NULL;
CREATE INDEX ON app.project_grants (principal_type, principal_id) WHERE revoked_at IS NULL;

CREATE TABLE app.client_member_access (
  user_id      uuid NOT NULL REFERENCES app.users(id) ON DELETE CASCADE,
  project_id   uuid NOT NULL REFERENCES app.projects(id),
  profile      text NOT NULL CHECK (profile IN ('full','contributor','read_only','upload_only','custom')),
  permissions  text[],                               -- only for profile='custom'
  created_by   uuid NOT NULL,
  created_at   timestamptz NOT NULL DEFAULT now(),
  revoked_at   timestamptz,
  PRIMARY KEY (user_id, project_id)
);

CREATE TABLE app.folder_rules (
  id           uuid PRIMARY KEY,
  project_id   uuid NOT NULL REFERENCES app.projects(id),
  path         text NOT NULL,                  -- normalised, project-relative, e.g. '/Contract Documents'
  audience     text NOT NULL CHECK (audience IN ('clients','non_admins','principal')),
  principal_type text, principal_id uuid,
  allowed      text[] NOT NULL,                -- intersection mask (can only narrow)
  created_at   timestamptz NOT NULL DEFAULT now(), created_by uuid NOT NULL,
  UNIQUE (project_id, path, audience, principal_type, principal_id)
);

-- +goose Down
DROP TABLE IF EXISTS app.folder_rules;
DROP TABLE IF EXISTS app.client_member_access;
DROP TABLE IF EXISTS app.project_grants;
DROP TABLE IF EXISTS app.projects;
