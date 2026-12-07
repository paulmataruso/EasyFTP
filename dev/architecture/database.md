# Database Design

Status: **Phase 1 proposal**. The DDL below is a design artifact: it fixes names, keys, constraints and indexes. It becomes real migrations in Phase 3. Column lists may grow, but the boundaries and invariants described here should not change.
Related: [permissions](permissions.md) · [audit-system](audit-system.md) · [storage](storage.md)

## 1. Two databases, clear ownership

One PostgreSQL 18 server hosts two databases with separate roles. Neither application can read the other's database.

| Database | Owner / writer | Authoritative for | Notes |
|---|---|---|---|
| `easyftp` | EasyFTP (`app`, `worker`, `migrate` roles) | **Everything business-related**: users, credentials, clients, projects, grants, folder rules, file index, transfers, shares, notifications, settings, branding, **audit** | Single source of truth. |
| `sftpgo` | SFTPGo (its own role) | SFTPGo operational state only: the *derived* user records written by external auth, virtual-folder objects, the single service admin + API key, defender state, quota counters | **Derived and disposable.** Every user row can be regenerated from `easyftp`. EasyFTP never reads this DB directly; it uses the SFTPGo REST API. |

Why this avoids conflicting copies:

- **Passwords are stored only in `easyftp`.** SFTPGo uses the **external authentication hook**; EasyFTP verifies the password. **Caveat (verified, [spike Q1](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)):** SFTPGo persists a **bcrypt hash of the last password it accepted** in its own DB and validates locally within the `external_auth_cache_time` (300 s) window. This is a derived credential copy, mitigated by: `sftpgo` DB isolated (own role, internal `db` network, never exposed); every password change, suspension or deactivation **DELETEs** the SFTPGo user, wiping the hash (sessions drop immediately, spike Q10); and a Phase 3 test of returning a random `password` in the user JSON so the client's password is never stored.
- **Authorisation is computed only from `easyftp`** (`internal/authz`). The SFTPGo user record is a compiled, cacheable projection.
- A drift detector (worker job) compares SFTPGo users and folders to what EasyFTP would generate by **periodic comparison**, and deletes or re-syncs any difference (SFTPGo provider actions do not fire for external-auth user create/update, [spike Q13](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md), so they cover only REST/admin-made changes). Virtual **folder objects are not auto-created** and login fails without them ([spike Q1](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)): they are created synchronously at project creation (`POST /api/v2/folders`) and ensured by the resync job. SFTPGo provider-action hooks flag any change made by anyone other than the EasyFTP service admin as a security event.

## 2. Roles and privileges (`easyftp` DB)

| Role | Used by | Privileges |
|---|---|---|
| `easyftp_owner` | `migrate` one-shot container only | Owns all schemas and tables, and runs DDL. Its credential is not mounted into long-running containers. |
| `easyftp_app` | API server | DML on `app.*`. On `audit.events`: **INSERT** (non-chain columns only) and **SELECT**. No UPDATE, DELETE or TRUNCATE anywhere in `audit`. |
| `easyftp_worker` | worker | Same as `app`, plus EXECUTE on `audit.seal_batch()` and `audit.drop_archived_partition()` (SECURITY DEFINER functions with strict internal checks). |
| `easyftp_readonly` | optional reporting / backup verification | SELECT only. |

Triggers on `audit.*` reject UPDATE, DELETE and TRUNCATE outright, **including for the owner role**, except inside the two SECURITY DEFINER functions, which set and check a transaction-local flag. See [audit-system §5](audit-system.md#5-integrity-append-only--hash-chain--signed-checkpoints).

## 3. Conventions

- Primary keys are **UUIDv7**, generated in Go: time-ordered, index-friendly, and unguessable enough to avoid enumeration. Authorisation never relies on them being unguessable.
- All timestamps are `timestamptz` in UTC, with microsecond precision.
- Case-insensitive identifiers (`username`, `email`) use `citext`. Names shown to users are stored as given, NFC-normalised.
- Status columns are `text` with `CHECK` constraints rather than PG enums, which are painful to migrate.
- `created_at`, `updated_at` and `*_by` columns appear on all mutable entities. The *history* of changes lives in the audit log, not in shadow tables.
- Extensions: `citext`, `pg_trgm` (filename search), `btree_gist` (exclusion constraints).

## 4. Schema `app`

### 4.1 Identity

```sql
CREATE TABLE app.clients (
  id              uuid PRIMARY KEY,
  name            text NOT NULL,
  code            citext NOT NULL UNIQUE,            -- short handle, e.g. "harbor-health"
  status          text NOT NULL DEFAULT 'active' CHECK (status IN ('active','suspended','archived')),
  contact_name    text, contact_email citext, contact_phone text,
  address         text, notes text,
  created_at      timestamptz NOT NULL DEFAULT now(),
  created_by      uuid,
  updated_at      timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE app.staff_roles (
  id              uuid PRIMARY KEY,
  name            text NOT NULL UNIQUE,
  capabilities    text[] NOT NULL,                   -- validated against the capability registry in Go
  built_in        boolean NOT NULL DEFAULT false,
  created_at      timestamptz NOT NULL DEFAULT now(),
  updated_at      timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE app.users (
  id                    uuid PRIMARY KEY,
  kind                  text NOT NULL CHECK (kind IN ('admin','staff','client')),
  username              citext NOT NULL UNIQUE CHECK (username ~ '^[a-z0-9][a-z0-9._-]{2,63}$'),
  email                 citext UNIQUE,
  display_name          text NOT NULL,
  status                text NOT NULL DEFAULT 'invited'
                          CHECK (status IN ('invited','active','suspended','deactivated')),
  client_id             uuid REFERENCES app.clients(id),
  staff_role_id         uuid REFERENCES app.staff_roles(id),
  password_hash         text,                        -- argon2id PHC string; NULL until invitation accepted
  password_changed_at   timestamptz,
  must_change_password  boolean NOT NULL DEFAULT false,
  allowed_protocols     text[] NOT NULL DEFAULT '{}' -- subset of {sftp,ftps,ftp,webdav}; web is always allowed
                          CHECK (allowed_protocols <@ ARRAY['sftp','ftps','ftp','webdav']),
  client_role           text CHECK (client_role IN ('master','member')),  -- required iff kind='client'
  member_access_mode    text CHECK (member_access_mode IN ('all_client_projects','selected')),  -- members only
  failed_login_count    integer NOT NULL DEFAULT 0,
  locked_until          timestamptz,
  last_login_at         timestamptz,
  security_stamp        uuid NOT NULL,               -- rotated on password/suspension change; invalidates caches
  created_at            timestamptz NOT NULL DEFAULT now(),
  created_by            uuid,
  updated_at            timestamptz NOT NULL DEFAULT now(),
  CHECK ((kind = 'client') = (client_id IS NOT NULL)),
  CHECK (kind <> 'staff' OR staff_role_id IS NOT NULL),
  CHECK ((kind = 'client') = (client_role IS NOT NULL)),
  CHECK (member_access_mode IS NULL OR client_role = 'member')
);
CREATE INDEX ON app.users (client_id) WHERE client_id IS NOT NULL;
-- exactly one portal admin; exactly one master per client (deactivated users do not count)
CREATE UNIQUE INDEX one_portal_admin ON app.users ((true)) WHERE kind = 'admin' AND status <> 'deactivated';
CREATE UNIQUE INDEX one_master_per_client ON app.users (client_id)
  WHERE client_role = 'master' AND status <> 'deactivated';

-- per-member project access chosen by the client master (member_access_mode='selected');
-- always bounded by the client's own grant (ceiling), enforced in internal/authz

-- deferred: MFA + app passwords (owner decision D3) — added by a later migration
-- reserved for later phases: app.webauthn_credentials, app.ssh_public_keys

CREATE TABLE app.sessions (
  id                   uuid PRIMARY KEY,
  user_id              uuid NOT NULL REFERENCES app.users(id) ON DELETE CASCADE,
  token_hash           bytea NOT NULL UNIQUE,        -- SHA-256 of a 256-bit random cookie value
  csrf_secret          bytea NOT NULL,
  security_stamp       uuid NOT NULL,                -- must equal users.security_stamp to be valid
  created_at           timestamptz NOT NULL DEFAULT now(),
  last_seen_at         timestamptz NOT NULL DEFAULT now(),
  idle_expires_at      timestamptz NOT NULL,
  absolute_expires_at  timestamptz NOT NULL,
  ip                   inet, user_agent text,
  revoked_at           timestamptz, revoke_reason text
);
CREATE INDEX ON app.sessions (user_id) WHERE revoked_at IS NULL;

CREATE TABLE app.one_time_tokens (                   -- invitations, password resets, email verification
  id uuid PRIMARY KEY, user_id uuid REFERENCES app.users(id) ON DELETE CASCADE,
  purpose text NOT NULL CHECK (purpose IN ('invite','password_reset','email_verify','share_email_otp')),
  token_hash bytea NOT NULL UNIQUE, expires_at timestamptz NOT NULL, used_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE app.auth_throttle (                     -- shared brute-force counters for web + all protocols
  scope text NOT NULL,                               -- 'ip' | 'user' | 'ip_user'
  key   text NOT NULL,
  window_start timestamptz NOT NULL, failures integer NOT NULL,
  PRIMARY KEY (scope, key, window_start)
);
```

**Per-client switches, theme, pins, notification preferences (migrations 00012, 00013) (added Phase 4)**

```sql
ALTER TABLE app.clients
  ADD COLUMN allowed_protocols text[] NOT NULL DEFAULT '{}' CHECK (allowed_protocols <@ ARRAY['sftp','ftps','ftp','webdav']),
  ADD COLUMN sharing_enabled boolean NOT NULL DEFAULT true,
  ADD COLUMN upload_requests_enabled boolean NOT NULL DEFAULT true;   -- allowed_protocols bounds users.allowed_protocols
ALTER TABLE app.users ADD COLUMN theme_preference text NOT NULL DEFAULT 'system' CHECK (theme_preference IN ('light','dark','system'));
CREATE TABLE app.pinned_projects (
  user_id uuid NOT NULL REFERENCES app.users(id) ON DELETE CASCADE,
  project_id uuid NOT NULL REFERENCES app.projects(id) ON DELETE CASCADE,
  position smallint NOT NULL CHECK (position BETWEEN 0 AND 7),        -- at most 8 pins
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, project_id), UNIQUE (user_id, position) DEFERRABLE INITIALLY DEFERRED
);
CREATE TABLE app.notification_preferences (
  user_id uuid PRIMARY KEY REFERENCES app.users(id) ON DELETE CASCADE,
  email_on_share_download boolean NOT NULL DEFAULT true,
  email_on_upload_request_received boolean NOT NULL DEFAULT true,
  email_on_new_ip_login boolean NOT NULL DEFAULT true CHECK (email_on_new_ip_login),   -- locked on
  email_on_quota_warning boolean NOT NULL DEFAULT true,
  email_on_malware_detected boolean NOT NULL DEFAULT true,
  email_on_audit_mismatch boolean NOT NULL DEFAULT true CHECK (email_on_audit_mismatch), -- locked on
  created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now()
);
-- DML for easyftp_app and easyftp_worker, SELECT for easyftp_readonly (section 2), granted explicitly.
```

### 4.2 Projects and access

```sql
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
```

**Folder-rule audience (added Phase 4, migration 00011):** the CHECK becomes `audience IN ('clients','client_members','non_admins','principal')`; `client_members` means client members, not the master.

The principal FK is polymorphic (`client` or `user`). Integrity is enforced by a trigger plus the service layer. This is the one deliberate exception to declarative FKs; the alternative was two nullable FK columns with a CHECK, and either is acceptable.

### 4.3 File index

The filesystem holds the **content** and is authoritative for whether a path exists. `file_nodes` is an **index** that adds stable IDs, attribution, checksums, scan state and fast queries. It is kept current by the operation paths and repaired by reconciliation ([storage §4](storage.md#4-file-index-and-reconciliation)).

```sql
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
```

**Trash grouping (migration 00015) (added Phase 4)**

```sql
ALTER TABLE app.trash_items ADD COLUMN correlation_id uuid;   -- groups items deleted together
CREATE INDEX ON app.trash_items (correlation_id) WHERE correlation_id IS NOT NULL;
```

Per-file version numbers are derived by `created_at` order, not stored.

### 4.4 Transfers and file-operation intents

```sql
-- One row per upload/download, regardless of channel. Drives "active transfers",
-- "failed transfers" and the dangling-transfer reconciler.
CREATE TABLE app.transfers (
  id                 uuid PRIMARY KEY,
  direction          text NOT NULL CHECK (direction IN ('upload','download')),
  source             text NOT NULL,          -- web|share|sftp|ftp|ftps|webdav
  user_id            uuid, share_id uuid, project_id uuid, node_id uuid,
  path               text NOT NULL,
  state              text NOT NULL CHECK (state IN
                       ('started','in_progress','finalizing','completed','failed','cancelled','interrupted','unknown')),
  bytes_expected     bigint, bytes_transferred bigint,
  byte_range         int8range,              -- for ranged web downloads
  started_at         timestamptz NOT NULL, last_progress_at timestamptz, ended_at timestamptz,
  external_ref       text,                   -- tus upload id | sftpgo session id
  client_ip          inet,
  error              text
);
CREATE INDEX transfers_open ON app.transfers (state, started_at) WHERE state IN ('started','in_progress','finalizing');
CREATE INDEX transfers_external ON app.transfers (external_ref, path);

-- Write-ahead intent for non-transactional filesystem mutations made by EasyFTP itself
-- (web/API/worker). See audit-system §4.2.
CREATE TABLE app.fs_intents (
  id           uuid PRIMARY KEY,
  op           text NOT NULL,                -- move|rename|copy|delete|mkdir|restore|finalize_upload|purge
  project_id   uuid NOT NULL, actor_id uuid, source text NOT NULL,
  params       jsonb NOT NULL,               -- from/to paths, storage keys
  state        text NOT NULL CHECK (state IN ('pending','applied','failed','recovered')),
  created_at   timestamptz NOT NULL DEFAULT now(), resolved_at timestamptz
);
CREATE INDEX ON app.fs_intents (created_at) WHERE state = 'pending';
```

### 4.5 Sharing, notifications, settings, integration state

```sql
CREATE TABLE app.share_links (
  id                  uuid PRIMARY KEY,
  token_hash          bytea NOT NULL UNIQUE,        -- SHA-256 of a 256-bit token; the token is shown once
  kind                text NOT NULL CHECK (kind IN ('download','upload_request')),
  project_id          uuid NOT NULL, node_id uuid NOT NULL,   -- file or folder
  created_by          uuid NOT NULL,
  label               text,
  password_hash       text,                          -- argon2id, optional
  require_email_otp   boolean NOT NULL DEFAULT false,
  allowed_email_domains text[],
  expires_at          timestamptz,
  max_downloads       integer, download_count integer NOT NULL DEFAULT 0,
  max_upload_bytes    bigint,
  failed_password_attempts integer NOT NULL DEFAULT 0, locked_at timestamptz,
  created_at          timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(),
  last_accessed_at    timestamptz,
  revoked_at          timestamptz, revoked_by uuid, revoke_reason text
);
CREATE INDEX ON app.share_links (project_id) WHERE revoked_at IS NULL;

CREATE TABLE app.notifications (
  id uuid PRIMARY KEY, user_id uuid NOT NULL, type text NOT NULL, payload jsonb NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(), read_at timestamptz
);
CREATE TABLE app.email_outbox (                     -- transactional outbox; worker delivers
  id uuid PRIMARY KEY, to_address citext NOT NULL, template text NOT NULL, payload jsonb NOT NULL,
  status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','sent','failed','dead')),
  attempts integer NOT NULL DEFAULT 0, next_attempt_at timestamptz NOT NULL DEFAULT now(),
  sent_at timestamptz, last_error text, created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE app.settings (                         -- typed settings documents, one row per section
  section     text PRIMARY KEY,                     -- 'protocols','security','retention','upload','email','branding','sharing' (global on/off switch, on by default per D8),...
  value       jsonb NOT NULL,                       -- validated by Go structs; secrets never stored here
  version     integer NOT NULL,
  updated_at  timestamptz NOT NULL, updated_by uuid
);
CREATE TABLE app.branding_assets (
  id uuid PRIMARY KEY, kind text NOT NULL,          -- logo|logo_dark|favicon|...
  variant text NOT NULL,                            -- original|w480|h64|ico|apple-touch|...
  storage_key uuid NOT NULL, mime_type text NOT NULL, width int, height int,
  sha256 bytea NOT NULL, created_at timestamptz NOT NULL, created_by uuid,
  active boolean NOT NULL DEFAULT false
);

CREATE TABLE app.sftpgo_sync (                      -- what EasyFTP last pushed to SFTPGo, per user
  user_id uuid PRIMARY KEY, definition_hash bytea, synced_at timestamptz, last_error text
);
CREATE TABLE app.ingest_checkpoints (               -- SFTPGo log tailing position etc.
  source text PRIMARY KEY, position jsonb NOT NULL, updated_at timestamptz NOT NULL
);
CREATE TABLE app.ip_rules (
  id uuid PRIMARY KEY, cidr cidr NOT NULL, action text NOT NULL CHECK (action IN ('allow','deny')),
  scope text NOT NULL,                              -- web|protocols|all|admin_web
  note text, created_at timestamptz NOT NULL DEFAULT now(), created_by uuid
);
```

**Share notification, branding state, jobs (migrations 00012, 00014, 00015) (added Phase 4)**

```sql
ALTER TABLE app.share_links ADD COLUMN notify_on_download boolean NOT NULL DEFAULT false;

CREATE TABLE app.branding_state (                   -- one row per state; publish copies draft to published
  state text PRIMARY KEY CHECK (state IN ('draft','published')),
  company_name text NOT NULL, tagline text, support_email citext, support_phone text, email_footer text,
  brand_color text NOT NULL CHECK (brand_color ~ '^#[0-9A-Fa-f]{6}$'),
  logo_asset_id uuid REFERENCES app.branding_assets(id),
  logo_dark_asset_id uuid REFERENCES app.branding_assets(id),
  favicon_asset_id uuid REFERENCES app.branding_assets(id),
  version integer NOT NULL DEFAULT 1,
  created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(), updated_by uuid
);

CREATE TABLE app.jobs (                             -- the API Job; River runs it, this row is progress and result
  id uuid PRIMARY KEY,
  kind text NOT NULL CHECK (kind IN ('copy','move','delete','restore','zip_prepare','purge')),
  state text NOT NULL DEFAULT 'queued' CHECK (state IN ('queued','running','succeeded','failed','cancelled')),
  owner_id uuid NOT NULL, project_id uuid,
  items_done integer NOT NULL DEFAULT 0, items_total integer NOT NULL DEFAULT 0,
  bytes_done bigint, bytes_total bigint,
  error text, result jsonb, correlation_id uuid, river_job_id bigint, cancel_requested_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(), started_at timestamptz, finished_at timestamptz,
  updated_at timestamptz NOT NULL DEFAULT now()
);
```

Background jobs use a PostgreSQL-native queue so a job can be enqueued **in the same transaction** as the change that requires it, as in the access-change pipeline. The candidate is River; its license and version get checked in Phase 3. A minimal in-house `SKIP LOCKED` queue is the fallback.

## 5. Schema `audit`

Full rationale in [audit-system.md](audit-system.md). Core DDL:

```sql
CREATE TABLE audit.events (
  id              uuid        NOT NULL,                     -- UUIDv7
  recorded_at     timestamptz NOT NULL DEFAULT clock_timestamp(),
  occurred_at     timestamptz NOT NULL,                     -- source clock (e.g. SFTPGo ns timestamp, truncated)
  writer_xid      xid8        NOT NULL DEFAULT pg_current_xact_id(),
  content_hash    bytea       NOT NULL,                     -- SHA-256(JCS(event content)), computed by writer
  -- chain fields: written once by audit.seal_batch(); NULL until sealed
  chain_seq       bigint,
  prev_hash       bytea,
  chain_hash      bytea,
  sealed_at       timestamptz,
  -- content
  event_type      text NOT NULL,                            -- e.g. 'file.upload.completed'
  category        text NOT NULL,                            -- auth|file|folder|account|project|share|admin|security|system|audit
  outcome         text NOT NULL CHECK (outcome IN ('success','failure','denied','partial','unknown')),
  severity        text NOT NULL DEFAULT 'info' CHECK (severity IN ('debug','info','notice','warning','critical')),
  actor_type      text NOT NULL CHECK (actor_type IN ('user','share_link','anonymous','system')),
  actor_user_id   uuid, actor_username text, actor_kind text, actor_role text,
  client_id       uuid, project_id uuid,
  object_type     text, object_id uuid, object_name text, object_path text, target_path text,
  previous_value  jsonb, new_value jsonb,
  source          text NOT NULL,     -- web|api|share|sftp|scp|ftp|ftps|webdav|worker|system|cli|reconciler
  source_ip       inet, user_agent text,
  session_ref     text,              -- web session id (never the token) | sftpgo session id
  request_id      text, correlation_id uuid, transfer_id uuid,
  failure_reason  text,
  metadata        jsonb NOT NULL DEFAULT '{}'::jsonb,
  schema_version  smallint NOT NULL DEFAULT 1,
  PRIMARY KEY (id, recorded_at)
) PARTITION BY RANGE (recorded_at);                         -- monthly partitions, created ahead by the worker

CREATE UNIQUE INDEX events_chain_seq ON audit.events (chain_seq, recorded_at);
CREATE INDEX events_unsealed     ON audit.events (writer_xid) WHERE chain_seq IS NULL;
CREATE INDEX events_time         ON audit.events (recorded_at DESC);
CREATE INDEX events_actor        ON audit.events (actor_user_id, recorded_at DESC);
CREATE INDEX events_project      ON audit.events (project_id, recorded_at DESC);
CREATE INDEX events_client       ON audit.events (client_id, recorded_at DESC);
CREATE INDEX events_type         ON audit.events (event_type, recorded_at DESC);
CREATE INDEX events_ip           ON audit.events (source_ip, recorded_at DESC) WHERE source_ip IS NOT NULL;
CREATE INDEX events_object       ON audit.events (object_id, recorded_at DESC) WHERE object_id IS NOT NULL;
CREATE INDEX events_name_trgm    ON audit.events USING gin (object_name gin_trgm_ops);
CREATE INDEX events_failures     ON audit.events (recorded_at DESC) WHERE outcome <> 'success';

CREATE TABLE audit.attachments (     -- large payloads (bulk-download manifests); hashed into the parent event
  id uuid PRIMARY KEY, event_id uuid NOT NULL, content jsonb NOT NULL, content_hash bytea NOT NULL,
  recorded_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE TABLE audit.chain_head (      -- single row; updated only by seal_batch()
  id boolean PRIMARY KEY DEFAULT true CHECK (id), last_seq bigint NOT NULL, last_hash bytea NOT NULL
);
CREATE TABLE audit.checkpoints (
  chain_seq bigint PRIMARY KEY, chain_hash bytea NOT NULL, created_at timestamptz NOT NULL,
  key_id text NOT NULL, signature bytea NOT NULL,             -- Ed25519 over (seq || hash || created_at)
  anchor_kind text, anchor_ref text, anchored_at timestamptz   -- external anchoring receipt
);
CREATE TABLE audit.verification_runs (
  id uuid PRIMARY KEY, started_at timestamptz NOT NULL, finished_at timestamptz,
  from_seq bigint, to_seq bigint, result text NOT NULL CHECK (result IN ('running','ok','mismatch','error')),
  first_bad_seq bigint, detail jsonb
);
CREATE TABLE audit.archives (
  partition_name text PRIMARY KEY, range_start timestamptz, range_end timestamptz,
  first_seq bigint, last_seq bigint, first_prev_hash bytea, last_hash bytea, event_count bigint,
  file_path text, file_sha256 bytea, exported_at timestamptz, verified_at timestamptz, dropped_at timestamptz
);
```

The writer (`app`/`worker` role) has column-level INSERT on the content columns only, so it can't pre-fill chain columns. Only `audit.seal_batch()` assigns `chain_seq`, `prev_hash`, `chain_hash` and `sealed_at`, and a trigger rejects any second write to them.

## 6. Query performance notes

- **Directory listings** use keyset pagination on `(project_id, parent_id, kind, name)`: folders first, then name. No `OFFSET` scans. Sorting by size or date uses short-lived per-request ordering over the single directory, which is bounded.
- **Folder tree**: children-of-node queries only. The full tree is never materialised.
- **Search**: `pg_trgm` on `name`, scoped by the subject's granted `project_id`s, which are always a WHERE predicate, never a post-filter.
- **Audit viewer**: every filter in the requirement maps to an index above. Time-range predicates prune partitions. Keyset pagination is on `(recorded_at, id)`. Counts use estimates unless the user asks for exact totals.
- **Moves of large folders** update `path` for the subtree in one `UPDATE … WHERE path LIKE prefix||'/%'`. This is acceptable at construction-project scale (10⁴–10⁵ nodes per project) and can be revisited if it measures slow.
