-- SPDX-License-Identifier: AGPL-3.0-only

-- API gap 7: user theme, pinned projects (max 8 via position 0..7), notification preferences.
-- +goose Up
ALTER TABLE app.users
  ADD COLUMN theme_preference text NOT NULL DEFAULT 'system'
    CHECK (theme_preference IN ('light','dark','system'));

CREATE TABLE app.pinned_projects (
  user_id    uuid NOT NULL REFERENCES app.users(id) ON DELETE CASCADE,
  project_id uuid NOT NULL REFERENCES app.projects(id) ON DELETE CASCADE,
  position   smallint NOT NULL CHECK (position BETWEEN 0 AND 7),   -- bounds the pins at 8
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, project_id),
  UNIQUE (user_id, position) DEFERRABLE INITIALLY DEFERRED
);

CREATE TABLE app.notification_preferences (
  user_id                          uuid PRIMARY KEY REFERENCES app.users(id) ON DELETE CASCADE,
  email_on_share_download          boolean NOT NULL DEFAULT true,
  email_on_upload_request_received boolean NOT NULL DEFAULT true,
  email_on_new_ip_login            boolean NOT NULL DEFAULT true CHECK (email_on_new_ip_login),   -- locked on
  email_on_quota_warning           boolean NOT NULL DEFAULT true,
  email_on_malware_detected        boolean NOT NULL DEFAULT true,
  email_on_audit_mismatch          boolean NOT NULL DEFAULT true CHECK (email_on_audit_mismatch), -- locked on
  created_at                       timestamptz NOT NULL DEFAULT now(),
  updated_at                       timestamptz NOT NULL DEFAULT now()
);

GRANT SELECT, INSERT, UPDATE, DELETE ON app.pinned_projects, app.notification_preferences
  TO easyftp_app, easyftp_worker;
GRANT SELECT ON app.pinned_projects, app.notification_preferences TO easyftp_readonly;

-- +goose Down
DROP TABLE app.notification_preferences;
DROP TABLE app.pinned_projects;
ALTER TABLE app.users DROP COLUMN theme_preference;
