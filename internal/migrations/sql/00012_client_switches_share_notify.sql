-- SPDX-License-Identifier: AGPL-3.0-only

-- API gaps 5 and 6: per-client protocol and sharing switches; share_links.notify_on_download.
-- +goose Up
ALTER TABLE app.clients
  ADD COLUMN allowed_protocols text[] NOT NULL DEFAULT '{}'
    CHECK (allowed_protocols <@ ARRAY['sftp','ftps','ftp','webdav']),
  ADD COLUMN sharing_enabled boolean NOT NULL DEFAULT true,
  ADD COLUMN upload_requests_enabled boolean NOT NULL DEFAULT true;
ALTER TABLE app.share_links
  ADD COLUMN notify_on_download boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE app.share_links DROP COLUMN notify_on_download;
ALTER TABLE app.clients
  DROP COLUMN upload_requests_enabled,
  DROP COLUMN sharing_enabled,
  DROP COLUMN allowed_protocols;
