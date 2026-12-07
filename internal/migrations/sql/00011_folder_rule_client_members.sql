-- SPDX-License-Identifier: AGPL-3.0-only

-- API gap 4: folder-rule audience "client_members" (client members, not the master).
-- +goose Up
ALTER TABLE app.folder_rules DROP CONSTRAINT folder_rules_audience_check;
ALTER TABLE app.folder_rules ADD CONSTRAINT folder_rules_audience_check
  CHECK (audience IN ('clients','client_members','non_admins','principal'));

-- +goose Down
DELETE FROM app.folder_rules WHERE audience = 'client_members';
ALTER TABLE app.folder_rules DROP CONSTRAINT folder_rules_audience_check;
ALTER TABLE app.folder_rules ADD CONSTRAINT folder_rules_audience_check
  CHECK (audience IN ('clients','non_admins','principal'));
