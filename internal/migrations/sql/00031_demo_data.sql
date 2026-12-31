-- SPDX-License-Identifier: AGPL-3.0-only

-- Demo data (internal/httpapi h_demo). An admin seeds a single demo client, a
-- demo client-master user and a demo project with a top-level "Demo" folder of
-- sample files, and can later remove ALL of it with one button. The is_demo
-- flag marks every row the seed owns so the teardown is exact and idempotent:
-- it deletes the is_demo projects (and their on-disk storage), then the is_demo
-- users, then the is_demo clients. Nothing else is ever touched.
-- +goose Up
ALTER TABLE app.clients  ADD COLUMN is_demo boolean NOT NULL DEFAULT false;
ALTER TABLE app.projects ADD COLUMN is_demo boolean NOT NULL DEFAULT false;
ALTER TABLE app.users    ADD COLUMN is_demo boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE app.users    DROP COLUMN IF EXISTS is_demo;
ALTER TABLE app.projects DROP COLUMN IF EXISTS is_demo;
ALTER TABLE app.clients  DROP COLUMN IF EXISTS is_demo;
