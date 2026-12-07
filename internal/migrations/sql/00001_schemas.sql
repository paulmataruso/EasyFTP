-- SPDX-License-Identifier: AGPL-3.0-only

-- Schemas only. Extensions (citext, pg_trgm, btree_gist) are created by the
-- Postgres init script as superuser; migrations run as easyftp_owner and
-- assume they exist.

-- +goose Up
CREATE SCHEMA app;
CREATE SCHEMA audit;

-- +goose Down
DROP SCHEMA audit;
DROP SCHEMA app;
