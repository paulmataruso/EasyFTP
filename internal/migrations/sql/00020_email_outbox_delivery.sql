-- SPDX-License-Identifier: AGPL-3.0-only

-- Phase 7: outbox delivery columns. dedupe_key makes enqueue idempotent; locked_until is the
-- claim lease taken by a worker (FOR UPDATE SKIP LOCKED claim, send outside the transaction).
-- status: pending (waiting or retrying), sent, failed (attempts exhausted; admin notified).
-- +goose Up
ALTER TABLE app.email_outbox
  ADD COLUMN dedupe_key   text,
  ADD COLUMN locked_until timestamptz;
CREATE UNIQUE INDEX email_outbox_dedupe_key ON app.email_outbox (dedupe_key) WHERE dedupe_key IS NOT NULL;
CREATE INDEX email_outbox_due ON app.email_outbox (next_attempt_at) WHERE status = 'pending';
CREATE INDEX email_outbox_created ON app.email_outbox (created_at);

-- +goose Down
DROP INDEX app.email_outbox_created;
DROP INDEX app.email_outbox_due;
DROP INDEX app.email_outbox_dedupe_key;
ALTER TABLE app.email_outbox DROP COLUMN locked_until, DROP COLUMN dedupe_key;
