-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
CREATE TABLE app.file_nodes (
  id              uuid PRIMARY KEY,
  project_id      uuid NOT NULL REFERENCES app.projects(id),
  parent_id       uuid REFERENCES app.file_nodes(id),      -- NULL = project root's children
  kind            text NOT NULL CHECK (kind IN ('file','dir')),
  name            text NOT NULL,
  path            text NOT NULL,                           -- project-relative, '/A/B/c.pdf'; maintained on move
  size_bytes      bigint,
  fs_mtime        timestamptz,
  fs_inode        bigint,                                  -- helps detect out-of-band renames during reconciliation
  sha256          bytea,                                   -- computed asynchronously
  mime_type       text,
  name_issue      text,                                    -- non-portable name flag set by reconciler (e.g. 'windows_reserved','case_collision')
  scan_status     text NOT NULL DEFAULT 'pending'
                    CHECK (scan_status IN ('pending','clean','infected','error','skipped')),
  created_at      timestamptz NOT NULL, created_by uuid, created_via text,
  modified_at     timestamptz NOT NULL, modified_by uuid, modified_via text,
  indexed_at      timestamptz NOT NULL DEFAULT now(),
  UNIQUE (project_id, path)
);
CREATE INDEX file_nodes_children ON app.file_nodes (project_id, parent_id, kind, name);
CREATE INDEX file_nodes_path_prefix ON app.file_nodes (project_id, path text_pattern_ops);
CREATE INDEX file_nodes_name_trgm ON app.file_nodes USING gin (name gin_trgm_ops);
CREATE INDEX file_nodes_recent ON app.file_nodes (project_id, modified_at DESC);

CREATE TABLE app.file_versions (
  id uuid PRIMARY KEY, node_id uuid NOT NULL, project_id uuid NOT NULL,
  storage_key uuid NOT NULL UNIQUE, size_bytes bigint NOT NULL, sha256 bytea,
  created_at timestamptz NOT NULL, created_by uuid, created_via text,
  purge_after timestamptz NOT NULL, purged_at timestamptz
);
CREATE TABLE app.trash_items (
  id uuid PRIMARY KEY, project_id uuid NOT NULL,
  original_path text NOT NULL, kind text NOT NULL, size_bytes bigint,
  storage_key uuid NOT NULL UNIQUE,
  deleted_at timestamptz NOT NULL, deleted_by uuid, deleted_via text,
  purge_after timestamptz NOT NULL, restored_at timestamptz, purged_at timestamptz
);
CREATE TABLE app.project_usage (                    -- incremental rollup, verified by the nightly full scan
  project_id uuid PRIMARY KEY REFERENCES app.projects(id),
  live_bytes bigint NOT NULL DEFAULT 0, live_files bigint NOT NULL DEFAULT 0,
  trash_bytes bigint NOT NULL DEFAULT 0, versions_bytes bigint NOT NULL DEFAULT 0,
  quarantine_bytes bigint NOT NULL DEFAULT 0, updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE app.stars (user_id uuid, node_id uuid, created_at timestamptz NOT NULL DEFAULT now(),
                        PRIMARY KEY (user_id, node_id));
CREATE TABLE app.recent_items (user_id uuid, node_id uuid, action text, at timestamptz,
                               PRIMARY KEY (user_id, node_id));

-- +goose Down
DROP TABLE IF EXISTS app.recent_items;
DROP TABLE IF EXISTS app.stars;
DROP TABLE IF EXISTS app.project_usage;
DROP TABLE IF EXISTS app.trash_items;
DROP TABLE IF EXISTS app.file_versions;
DROP TABLE IF EXISTS app.file_nodes;
