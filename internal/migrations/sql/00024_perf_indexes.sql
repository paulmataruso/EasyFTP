-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- Performance indexes found by the load test (tests/perf/RESULTS.md finding 5).
--
-- Folder listing: one index per common sort, matching ORDER BY exactly (folders
-- first, then the key, then name_fold, id) so a page is an index range scan with
-- no sort. Root (parent_id IS NULL) and non-root (parent_id = $x) both use them.
CREATE INDEX file_nodes_list_name      ON app.file_nodes (project_id, parent_id, (kind = 'dir') DESC, name_fold, id);
CREATE INDEX file_nodes_list_name_desc ON app.file_nodes (project_id, parent_id, (kind = 'dir') DESC, name_fold DESC, id);
CREATE INDEX file_nodes_list_size_desc ON app.file_nodes (project_id, parent_id, (kind = 'dir') DESC, size_bytes DESC NULLS LAST, name_fold, id);
CREATE INDEX file_nodes_list_mod_desc  ON app.file_nodes (project_id, parent_id, (kind = 'dir') DESC, modified_at DESC, name_fold, id);

-- Dashboard "transfers today" counts by started_at.
CREATE INDEX transfers_started ON app.transfers (started_at);

-- Dashboard recent security/failure events. The predicate is the exact text of
-- the dashboard query. Created on the partitioned parent so every partition has it.
CREATE INDEX events_attention ON audit.events (recorded_at DESC, id DESC)
  WHERE category = 'security' OR outcome IN ('failure', 'denied');

-- +goose Down
DROP INDEX IF EXISTS audit.events_attention;
DROP INDEX IF EXISTS app.transfers_started;
DROP INDEX IF EXISTS app.file_nodes_list_mod_desc;
DROP INDEX IF EXISTS app.file_nodes_list_size_desc;
DROP INDEX IF EXISTS app.file_nodes_list_name_desc;
DROP INDEX IF EXISTS app.file_nodes_list_name;
