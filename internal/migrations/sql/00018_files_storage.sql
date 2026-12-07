-- SPDX-License-Identifier: AGPL-3.0-only

-- Phase 6 storage core: scan queue state, versions numbering, trash snapshots.
-- +goose Up
ALTER TABLE app.file_nodes
  ADD COLUMN name_fold      text NOT NULL DEFAULT '',          -- NFC + Unicode case fold, for case-collision detection
  ADD COLUMN version_no     integer NOT NULL DEFAULT 1,        -- number of the current content; older ones live in file_versions
  ADD COLUMN scan_attempts  integer NOT NULL DEFAULT 0,
  ADD COLUMN scan_next_at   timestamptz,                       -- lease / backoff for the scan queue
  ADD COLUMN scan_signature text,
  ADD COLUMN scanned_at     timestamptz;
CREATE INDEX file_nodes_fold ON app.file_nodes (project_id, parent_id, name_fold);
CREATE INDEX file_nodes_scan_queue ON app.file_nodes (scan_next_at NULLS FIRST) WHERE scan_status = 'pending' AND kind = 'file';

ALTER TABLE app.file_versions
  ADD COLUMN version_number integer NOT NULL DEFAULT 0,        -- 1 = oldest
  ADD COLUMN mime_type text;
CREATE INDEX file_versions_node ON app.file_versions (node_id, version_number DESC) WHERE purged_at IS NULL;

ALTER TABLE app.trash_items
  ADD COLUMN node_id uuid,                                     -- the deleted node, restored with the same id when free
  ADD COLUMN params  jsonb;                                    -- snapshot of the deleted subtree (ids, relative paths, metadata)
CREATE INDEX trash_items_live ON app.trash_items (project_id, deleted_at DESC) WHERE restored_at IS NULL AND purged_at IS NULL;

-- +goose Down
DROP INDEX IF EXISTS app.trash_items_live;
ALTER TABLE app.trash_items DROP COLUMN params, DROP COLUMN node_id;
DROP INDEX IF EXISTS app.file_versions_node;
ALTER TABLE app.file_versions DROP COLUMN mime_type, DROP COLUMN version_number;
DROP INDEX IF EXISTS app.file_nodes_scan_queue;
DROP INDEX IF EXISTS app.file_nodes_fold;
ALTER TABLE app.file_nodes DROP COLUMN scanned_at, DROP COLUMN scan_signature, DROP COLUMN scan_next_at,
  DROP COLUMN scan_attempts, DROP COLUMN version_no, DROP COLUMN name_fold;
