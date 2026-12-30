# HTTP API

Status: **Phase 3 contract**, authoritative for Phases 4 to 8. The machine-readable contract is [`api/openapi.yaml`](../../api/openapi.yaml) (OpenAPI 3.1). This page holds the conventions that do not fit in the schema and an index of every operation by implementation phase.
Related: [permissions](permissions.md) · [security](security.md) · [audit-system](audit-system.md) · [file-transfer](file-transfer.md) · [storage](storage.md) · [database](database.md) · [implementation-plan](implementation-plan.md)

How the spec is used:

- Backend: `oapi-codegen` generates the server interface and types. Handlers never hand-write routes outside the spec (health endpoints, hooks and tus aside).
- Frontend: `openapi-typescript` generates types from the same file. Every response type below is a named schema.
- Tests: the route-enumeration tests (unauthenticated access, wrong-role access, isolation matrix, "every mutating route declares an audit event") iterate over the spec. The `x-*` extensions below are part of the contract.

## 1. Conventions

### 1.1 Basics

| Topic | Rule |
|---|---|
| Base path | `/api/v1`. The spec's `servers` entry is `/api/v1`, so paths in the spec omit it. Breaking changes need `/api/v2`; additive changes (new optional fields, new operations, new enum values on response-only enums) do not. Clients must ignore unknown fields. |
| Excluded | `/healthz`, `/readyz` (outside `/api`), the SFTPGo hook listener (internal), the tus endpoint `/uploads/` (section 3) and WebDAV `/dav/`. |
| Format | JSON (`application/json`, UTF-8). Property names are `snake_case`, matching the database. Enums are lower-case strings. Request bodies on mutating operations must be `application/json` (or `multipart/form-data` for branding assets), else 415 `unsupported_media_type`. Unknown request properties are rejected (400 `validation_failed`). |
| IDs | UUIDv7 strings (`format: uuid`). Possessing an ID never grants access (I3). Share tokens are separate 256-bit URL-safe secrets (section 1.7). |
| Timestamps | RFC 3339 in UTC with a `Z` suffix, microsecond precision at most. Sizes are integer bytes (`int64`). |
| Paths | Files and folders are addressed by **node ID**. Project-relative paths (`/02 Drawings/A-101.pdf`: leading `/`, `/` separators, NFC, no `.`/`..`) appear in responses for display and are accepted only where stated (`GET /projects/{project_id}/nodes/by-path`, folder-rule `path`, effective-access `path`). A path is resolved inside the project root and then authorised by `(user, node)`; it is never an authority. |
| Pagination | Cursor based: query `cursor` and `limit` (default 50, max 200); response `{items, next_cursor}` with `next_cursor: null` on the last page. Cursors are opaque keyset tokens and valid for 24 hours. Lists of bounded size (roles, grants, rules) return `{items}` without a cursor. The audit list may add `total_estimate`. |
| Sorting | Only where a `sort` parameter exists (file listings: `name`, `modified`, `size`, `kind`, plus `order`). Folders always sort first. Everything else has a fixed order stated in the operation. |
| Caching | Authenticated responses carry `Cache-Control: no-store`. Exceptions: `GET /branding` (ETag, `If-None-Match` honoured, 304), versioned branding assets (immutable). User content is `private, no-store`. |
| Request ID | The server returns `X-Request-Id` on every response (and accepts a client-supplied one up to 64 chars). It is echoed in `Problem.request_id` and the audit `request_id`. |
| Long operations | Large copy, move, delete-restore and project purge return **202** with a `Job`; poll `GET /jobs/{job_id}` (progress, result) and cancel with `DELETE /jobs/{job_id}`. Small operations complete synchronously with 200 and per-item results. |
| Bulk operations | `POST /node-operations/{move,copy,delete}` and `POST /trash/restore` take a list of node/trash IDs and return `BulkResult` with one entry per input. A failing item does not fail the call; per-item `code` is a problem code. Items the caller cannot see are reported as `not_found`, identical to missing ones. All items share one audit `correlation_id`. |
| Idempotency | Not provided. `PUT` and `DELETE` are idempotent by nature. Creating operations return 409 on duplicates where a natural key exists (`code_taken`, `username_taken`, `grant_exists`). tus uploads have their own resumability. |

### 1.2 Errors (RFC 9457)

Every non-2xx response is `application/problem+json` with the `Problem` schema: `type`, `title`, `status`, `detail`, `instance`, **`code`** (stable, machine-readable), `request_id`, optional `errors[]` (`{field, code, message}`), optional `metadata` and `retry_after_seconds`. Clients branch on `code`; `title` and `detail` are human text and may change.

Status usage:

| Status | When |
|---|---|
| 400 | Validation (`validation_failed` with `errors[]`), domain validation (`name_invalid` with `metadata.rule`, `exceeds_ceiling`, `capability_not_delegable`, `invalid_cursor`, `invalid_path`) |
| 401 | No valid session (`unauthenticated`). Login with bad credentials, unknown user, suspended or invited accounts: `invalid_credentials`, always identical (T8) |
| 403 | **Request-level refusals only**: `csrf_invalid`, `origin_invalid`, `reauth_required` (step-up needed), `password_change_required` (must_change_password is set). 403 is never used for "you may not access this" |
| 404 | `not_found`: the object does not exist **or the caller may not see or use it** (invariant I3). This also applies to `/admin/*` and `/team/*` routes the caller has no capability for, to nodes in projects without a grant, and to share tokens that are unknown, revoked, expired or out of scope. Each denial is logged as `security.access.denied` (rate limited) |
| 409 | State conflicts: `name_conflict`, `version_conflict` (stale settings `version`), `quota_exceeded`, `scan_pending`, `scan_error`, `quarantined`, `restore_parent_missing`, `grant_exists`, `master_protected`, `admin_protected`, `role_in_use`, `role_built_in`, `pin_limit`, `sharing_disabled`, `invitation_not_pending`, `verification_running`, `audit_unhealthy`, `would_lock_out_caller`, `client_not_deletable`, `user_not_deletable`, `project_not_deleted`, `version_current`, `code_taken`, `username_taken`, `email_taken`, `cad_preview_not_ready` |
| 413 | `payload_too_large`, `file_too_large` |
| 415 | `unsupported_media_type`, `preview_unsupported` |
| 416 | `range_not_satisfiable` |
| 429 | `rate_limited`, `account_locked`, `share_locked`; always with `Retry-After` (seconds) |
| 503 | `audit_unavailable` (fail-closed: audit store down, mutations refused, the kill switch may be active) and `service_unavailable`; with `Retry-After` |

Every mutating operation can return 503 `audit_unavailable` ([audit-system §4](audit-system.md)).

### 1.3 Authentication and sessions

| Item | Rule |
|---|---|
| Credential | A session cookie. Named **`__Host-ef_session`** (Secure, HttpOnly, SameSite=Lax, Path=/, no Domain) over HTTPS and **`ef_session`** (HttpOnly, SameSite=Lax, no Secure) in `http` TLS mode ([security §4.2, §4.14](security.md)). The value is an opaque 256-bit token; only its SHA-256 is stored. |
| Login | `POST /auth/login {username, password}`. 200 sets the cookie and returns `SessionInfo`; 401 `invalid_credentials` (generic); 429 `account_locked` / `rate_limited` with `Retry-After`. `username` also accepts the email. One throttle is shared with SFTP/FTPS/WebDAV. Login is also exempt from the CSRF header but not from the Origin check. |
| Bootstrap | `GET /auth/session` returns `SessionInfo`: user, `csrf_token`, session expiry times, `capabilities` (company), `client_capabilities` (client master), and `features` (sharing switches, available protocols, ClamAV, insecure transport). 401 when signed out. The SPA calls it on load. Any authenticated request extends the idle timeout; the absolute timeout is fixed. Defaults: idle 30 min and absolute 12 h for admin and staff, idle 8 h and absolute 7 d for clients (configurable in the `session` settings section). |
| Logout | `POST /auth/logout` revokes the session server-side. |
| Forced change | While `user.must_change_password` is true, every operation except `POST /auth/password/change`, `GET /auth/session`, `POST /auth/logout` returns 403 `password_change_required`. |
| Password change | `POST /auth/password/change {current_password, new_password}`: revokes all other web sessions, re-syncs SFTPGo (drops protocol connections), emails the user. The same password serves web, SFTP, FTPS and WebDAV (D3; no MFA in v1). Policy: 12 to 128 characters, no composition rules, offline common-password list. |
| Reset | `POST /auth/password/forgot` always returns 202. `POST /auth/password/reset {token, new_password}` (single use, short expiry) invalidates all sessions. |
| Invitations | `GET /auth/invitations/{token}` describes the invitation (screen P2); `POST .../accept {display_name?, password}` activates the account and signs in. Admins and masters never set or see passwords. |
| Step-up | Security.md requires re-authentication for password change, grant and role changes, ownership and master transfers, and similar. `POST /auth/reauth {password}` opens a 5-minute window (`session.reauth_valid_until`). Operations marked "step-up" in `x-authz` return 403 `reauth_required` outside it. Operations that carry a `password` field in the body (transfers, purge) verify it inline instead. |
| Unauthenticated surface | Only the operations with `security: []`: meta, branding, about, login, password forgot/reset/check, invitation get/accept, and `/public/shares/...`. |

### 1.4 CSRF

Defence in depth ([security §4.3](security.md)): SameSite=Lax cookie, **`X-CSRF-Token`** header on every non-GET request made with the session cookie, a strict `Origin` check (must equal `public_url`; a missing Origin on a non-GET is rejected), JSON content type. The token comes from `GET /auth/session` (or the login/accept response) and is constant for the life of the session. Failure is 403 `csrf_invalid` or `origin_invalid`. Unauthenticated mutating operations (login, forgot/reset, accept, public share unlock/OTP/zip) skip the token but keep the Origin check. GET and HEAD never change state. tus requests use the same header and Origin rules.

### 1.5 Authorisation vocabulary (`x-authz`)

Every operation has an `x-authz` string. It names what the caller must hold; the server enforces it with `authz.Can` and `authz.Effective` only ([permissions §3.4](permissions.md)).

| Vocabulary | Meaning |
|---|---|
| `public` | No session. Rate limited. |
| `session (any signed-in user)` | Any authenticated user; data is always scoped to the caller. |
| `capability <name>` | Company capability from [permissions §2.1](permissions.md): `clients.view`, `clients.manage`, `users.manage`, `projects.view_all`, `projects.manage`, `projects.grants.manage`, `files.access_all`, `shares.manage_all`, `audit.view`, `audit.export`, `audit.verify`, `settings.manage`, `branding.manage`, and the non-delegable `staff.manage`, `security.manage`, `protocols.manage`, `audit.settings`, `ownership.transfer`. The portal admin holds all. |
| `project permission <p>` | An effective file permission (`list`, `download`, `upload`, `overwrite`, `create_dirs`, `rename`, `delete`, `copy`, `share`) for `(caller, project, path)`, computed by the §3.4 algorithm (grants, member access, folder rules, project status). Holders of `files.access_all` have all of them. |
| `client master (team.*)` | The caller has `client_role=master`; the client always comes from the session, never the request (I8). |
| `step-up` | See 1.3. |

Combined strings ("A or B") mean either suffices. "Per section" on settings maps sections to capabilities as listed on the operations.

### 1.6 Audit extension (`x-audit-event`)

Every **mutating** operation has `x-audit-event`: a catalogue event type from [audit-system §2.1](audit-system.md), a list of the event types the operation can write (for example `[file.renamed, folder.renamed]`, chosen by node kind, or `[account.client.created, account.invitation.sent]` written together), or `none` with `x-audit-none-reason`. Reads that write events (`downloadFile`, `previewFile`, `listAuditEvents`) also declare it. The audit event is written in the same transaction as the change (pattern A) or through a write-ahead intent (pattern B); a failure to audit refuses the mutation with 503.

Operations without an event are limited to personal preferences (stars, pins, notification read state and preferences, theme), pure computations (password check, branding preview, name check), unpublished branding drafts, and retries whose outcome is audited elsewhere. The route-enumeration test asserts that no other mutating route says `none`.

### 1.7 Sharing and the public surface

- A link is created with `POST /shares`; the response carries the one-time `token` and `url` (`<public_url>/s/<token>`, screen P3). Only the SHA-256 is stored. Lists return `ShareLink` without the token.
- Public access lives under `/api/v1/public/shares/{token}/...` and needs no session. Unknown, revoked, expired, over-limit, out-of-scope and creator-lost-access links all return the same **404**. Each call re-validates link state, project state and the creator's current `share` plus `download`/`upload` permission (I6).
- Protected links: `POST .../unlock {password}` or the email-OTP pair (`POST .../otp`, `POST .../otp/verify`) set an HttpOnly cookie **`ef_share`** (Path `/api/v1/public/shares/{token}`, SameSite=Lax, 30-minute lifetime, bound to the link). Until unlocked, `GET .../{token}` returns only `requires_password`, `requires_email_otp`, `shared_by` and `company_name`; listing and downloads return 404.
- Upload-request links can neither list nor read anything. Uploads go through tus with the `share_token` metadata key (section 3); names are collision-renamed so existence is not revealed.
- Policy switches, all enforced on every call: global (`sharing` settings section), per client (`ClientProtocolsAndSharing.sharing`), per project (`PUT /admin/projects/{project_id}/sharing`) and per grant (`can_share`). `features.sharing_enabled` and each project's `can_share` tell the UI what to show.

### 1.8 Files, downloads and previews

- `GET /files/{node_id}/content` supports `Range` (206) and `If-None-Match`. Headers: `Content-Disposition: attachment; filename="<ascii>"; filename*=UTF-8''<percent>`, `X-Content-Type-Options: nosniff`, `Content-Security-Policy: sandbox; default-src 'none'`, `Cache-Control: private, no-store`. `file.download.started` is committed before the first byte.
- Inline preview is only `GET /files/{node_id}/preview` for PDF, raster images and plain text (D10: no Office previews). HTML and SVG are never rendered inline. Thumbnails: `GET /files/{node_id}/thumbnail`.
- Hold until scanned (D9): when ClamAV is enabled and `scan_mode=hold_until_scanned`, files with `scan_status` `pending` or `error` return 409 `scan_pending` / `scan_error` on download, preview, thumbnail, zip (excluded), shares and protocols. Infected files are quarantined and return 404 to clients (admin tombstones via `/admin/quarantine`). `Node.download_blocked_reason` lets the UI show the state before the click. Administrators may pass `override_scan=true` (audited `file.download.override_scan`).
- Zip: `POST /projects/{project_id}/downloads {node_ids}` streams `application/zip`; entries the caller cannot read are omitted silently.
- Archived projects are read-only for everyone without `files.access_all`; `archived_mode=hidden` hides them.

### 1.9 Names, conflicts and trash

Names are validated server-side per [storage §3.2](storage.md) (400 `name_invalid`, `metadata.rule` names the violated rule: `forbidden_character`, `reserved_name`, `trailing_dot_or_space`, `too_long`, `empty`). Conflict policy values: `keep_both`, `replace` (the old file becomes a version; needs `overwrite`), `skip`, `fail`. Deleting moves to trash (30 days by default); restore never silently overwrites.

### 1.10 Settings

`GET /admin/settings/{section}` returns a `SettingsDocument` discriminated by `section`; `PUT` replaces it and must echo `version` (409 `version_conflict` otherwise). Sections and the capability each needs: `protocols`, `transport` (protocols.manage); `security`, `session` (security.manage); `audit` (audit.settings); `upload`, `email`, `storage` (includes `clients_can_create_projects`, default true, and `client_project_quota_bytes`, default null), `retention`, `antivirus`, `sharing`, `backup` (settings.manage). Secrets are write-only with a `*_set` boolean readback.

## 2. Roles on the wire

| Caller | Sees |
|---|---|
| Portal admin | All routes. `capabilities` contains every capability. |
| Staff | `/admin/...` routes for the capabilities of the staff role (others: 404). File routes through direct grants or `files.access_all`. |
| Client master | The client portal routes plus `/team/...`, `/activity` (team scope), `/shares?scope=team`. |
| Client member | The client portal routes; `/activity` is their own activity. |
| Anonymous | Public operations only. |

The frontend drives menus from `SessionInfo.capabilities`, `client_capabilities`, `features` and each project's `permissions` and `can_share`.

## 3. tus uploads (`/uploads/`, not in the OpenAPI file)

Uploads use tusd v2 embedded at `/uploads/` ([file-transfer §7](file-transfer.md#7-web-uploads), [storage §5.1](storage.md#51-web-uploads-tus)). It is a protocol, not a JSON API, so it is documented here rather than in `openapi.yaml`. `GET /uploads/config` (`getUploadConfig`) returns the parameters the client needs.

| Aspect | Rule |
|---|---|
| Protocol | tus 1.0.0 with the extensions `creation`, `creation-with-upload`, `termination`, `checksum` (SHA-256 per chunk) (no `concatenation`). Header `Tus-Resumable: 1.0.0`. Cross-origin is not supported (same origin only). |
| Auth | The session cookie plus `X-CSRF-Token` and the Origin check, on `POST`, `PATCH` and `DELETE`. Share uploads authenticate by the `share_token` metadata value instead (no session). The upload ID is bound to the creating principal; possessing it grants nothing (I3): other principals get 404. |
| Create | `POST /uploads/` with `Upload-Length` and `Upload-Metadata`. `pre-create` is fail-closed: session and CSRF, authz (`upload`, plus `overwrite` for `replace`) on `(project, parent)`, `Upload-Length` against quota, disk floor and `max_upload_bytes`, name and extension policy, then the `transfers` row and `file.upload.started` in one transaction. Errors are problem+json with the codes in 1.2 (`quota_exceeded` 409, `file_too_large` 413, `name_invalid` 400, `not_found` 404, `name_conflict` 409 when `conflict=fail`). |
| Chunks | `PATCH` with `Upload-Offset`, `Content-Type: application/offset+octet-stream`. Default chunk 32 MiB (32 to 64, `UploadConfig.chunk_size_bytes`). `HEAD` returns the current offset. |
| Finish | The final chunk triggers finalize: atomic rename into place (never partially visible), `file.upload.completed` with `metadata.disposition` `created` or `replaced`, then checksum, AV and preview jobs. The completed file appears with `scan_status` `pending`. |
| Cancel | `DELETE /uploads/{id}` by the owner: removes staging, `file.upload.cancelled`. Idle uploads are purged after `abandon_after_hours` (default 24): `file.upload.abandoned`. |
| Conflict check | `POST /projects/{project_id}/nodes/check-names` before creating, to prompt per file. |

**Metadata keys** (all untrusted and validated; values are base64 per tus):

| Key | Required | Meaning |
|---|---|---|
| `project_id` | yes (not for shares) | Target project UUID. |
| `parent_node_id` | yes (not for shares) | Destination folder node UUID, or the empty value for the project root. Never a free-form path. |
| `filename` | yes | Display name, validated per storage §3.2. |
| `relative_path` | folder uploads | Sub-path under the parent: segments validated, no `..`, no absolute, no empty segments. Intermediate folders are created (`folder.created`). |
| `conflict` | no | `replace`, `keep_both` or `skip` (default `keep_both`; the API's extra value `fail` is also accepted). |
| `client_mtime` | no | RFC 3339 last-modified of the source file, stored as metadata only. |
| `share_token` | share uploads | Upload-request link token. Replaces session auth; `project_id` and `parent_node_id` are derived from the link and any supplied values are ignored. `conflict` is forced to `keep_both`. |
| `uploader_name`, `uploader_email` | share uploads, optional | Shown to the link creator. |

## 4. Endpoint index by phase

Phase numbers follow [implementation-plan](implementation-plan.md): 4 identity and permissions, 5 audit foundation, 6 file management, 7 sharing and notifications, 8 administration. The audit column lists the catalogue events an operation can write (GET rows are empty unless the read itself is audited). Authorisation is abbreviated; the spec holds the full text.

### Phase 4 (86 operations)

| Method | Path | operationId | Tag | Authorisation | Audit event(s) |
|---|---|---|---|---|---|
| GET | `/account/connection-info` | `getConnectionInfo` | account | session (any signed-in user) (protocols available to the user) |  |
| PATCH | `/account/profile` | `updateProfile` | account | session (any signed-in user) | account.user.updated |
| DELETE | `/account/sessions` | `revokeOtherSessions` | account | session (any signed-in user) | auth.session.revoked |
| GET | `/account/sessions` | `listAccountSessions` | account | session (any signed-in user) |  |
| DELETE | `/account/sessions/{session_id}` | `revokeAccountSession` | account | session (any signed-in user) (own sessions only) | auth.session.revoked |
| GET | `/auth/invitations/{token}` | `getInvitation` | auth | public (single-use token) |  |
| POST | `/auth/invitations/{token}/accept` | `acceptInvitation` | auth | public (single-use token) | account.invitation.accepted |
| POST | `/auth/login` | `login` | auth | public (rate limited and locked out per username and IP) | auth.login.succeeded, auth.login.failed, auth.account.locked |
| POST | `/auth/logout` | `logout` | auth | session (any signed-in user) | auth.logout |
| POST | `/auth/password/change` | `changePassword` | auth | session (any signed-in user), step-up by supplying the current password | auth.password.changed |
| POST | `/auth/password/check` | `checkPassword` | auth | public (rate limited) | none |
| POST | `/auth/password/forgot` | `forgotPassword` | auth | public (rate limited per account, IP and recipient) | auth.password.reset.requested |
| POST | `/auth/password/reset` | `resetPassword` | auth | public (single-use token) | auth.password.reset.completed |
| POST | `/auth/reauth` | `reauthenticate` | auth | session (any signed-in user) | none |
| GET | `/auth/session` | `getSession` | auth | session (any signed-in user) | none |
| GET | `/branding` | `getBranding` | branding | public |  |
| GET | `/branding/assets/{kind}` | `getBrandingAsset` | branding | public |  |
| GET | `/admin/clients` | `listClients` | clients | capability clients.view |  |
| POST | `/admin/clients` | `createClient` | clients | capability clients.manage (granting projects also needs capability projects.grants.mana... | account.client.created, account.user.created, account.invitation.sent, project.grant.added |
| DELETE | `/admin/clients/{client_id}` | `deleteClient` | clients | capability clients.manage, step-up | account.client.deleted |
| GET | `/admin/clients/{client_id}` | `getClient` | clients | capability clients.view |  |
| PATCH | `/admin/clients/{client_id}` | `updateClient` | clients | capability clients.manage | account.client.updated |
| POST | `/admin/clients/{client_id}/archive` | `archiveClient` | clients | capability clients.manage | account.client.archived |
| GET | `/admin/clients/{client_id}/grants` | `listClientGrants` | clients | capability clients.view and capability projects.view_all |  |
| PUT | `/admin/clients/{client_id}/master` | `replaceClientMaster` | clients | capability clients.manage, step-up | account.client.master.transferred, account.invitation.sent |
| POST | `/admin/clients/{client_id}/reactivate` | `reactivateClient` | clients | capability clients.manage | account.client.reactivated |
| POST | `/admin/clients/{client_id}/suspend` | `suspendClient` | clients | capability clients.manage | account.client.suspended |
| GET | `/admin/projects/{project_id}/effective-access` | `getEffectiveAccess` | grants | capability projects.grants.manage or capability projects.view_all |  |
| GET | `/admin/projects/{project_id}/folder-rules` | `listFolderRules` | grants | capability projects.grants.manage or capability projects.view_all |  |
| POST | `/admin/projects/{project_id}/folder-rules` | `createFolderRule` | grants | capability projects.grants.manage | folder.permissions.changed |
| DELETE | `/admin/projects/{project_id}/folder-rules/{rule_id}` | `deleteFolderRule` | grants | capability projects.grants.manage | folder.permissions.changed |
| PUT | `/admin/projects/{project_id}/folder-rules/{rule_id}` | `updateFolderRule` | grants | capability projects.grants.manage | folder.permissions.changed |
| GET | `/admin/projects/{project_id}/grants` | `listProjectGrants` | grants | capability projects.grants.manage or capability projects.view_all |  |
| POST | `/admin/projects/{project_id}/grants` | `createProjectGrant` | grants | capability projects.grants.manage, step-up | project.grant.added |
| DELETE | `/admin/projects/{project_id}/grants/{grant_id}` | `revokeProjectGrant` | grants | capability projects.grants.manage, step-up | project.grant.revoked |
| PATCH | `/admin/projects/{project_id}/grants/{grant_id}` | `updateProjectGrant` | grants | capability projects.grants.manage, step-up | project.grant.changed |
| GET | `/meta` | `getMeta` | meta | public |  |
| GET | `/admin/projects` | `listProjects` | projects | capability projects.view_all |  |
| POST | `/admin/projects` | `createProject` | projects | capability projects.manage | project.created, folder.created |
| DELETE | `/admin/projects/{project_id}` | `deleteProject` | projects | capability projects.manage, step-up | project.deleted |
| GET | `/admin/projects/{project_id}` | `getProject` | projects | capability projects.view_all |  |
| PATCH | `/admin/projects/{project_id}` | `updateProject` | projects | capability projects.manage | project.updated |
| POST | `/admin/projects/{project_id}/archive` | `archiveProject` | projects | capability projects.manage | project.archived |
| PUT | `/admin/projects/{project_id}/quota` | `setProjectQuota` | projects | capability projects.manage | project.quota.changed |
| POST | `/admin/projects/{project_id}/unarchive` | `unarchiveProject` | projects | capability projects.manage | project.unarchived |
| GET | `/projects` | `listMyProjects` | projects | session (any signed-in user) (grants; scope=all needs capability files.access_all) |  |
| GET | `/projects/{project_id}` | `getMyProject` | projects | project: any permission, else 404 |  |
| DELETE | `/projects/{project_id}/pin` | `unpinProject` | projects | project: any permission | none |
| PUT | `/projects/{project_id}/pin` | `pinProject` | projects | project: any permission | none |
| GET | `/admin/capabilities` | `listCapabilities` | staff-roles | capability staff.manage or capability users.manage |  |
| GET | `/admin/staff-roles` | `listStaffRoles` | staff-roles | capability staff.manage or capability users.manage |  |
| POST | `/admin/staff-roles` | `createStaffRole` | staff-roles | capability staff.manage, step-up | admin.staff_role.created |
| DELETE | `/admin/staff-roles/{role_id}` | `deleteStaffRole` | staff-roles | capability staff.manage, step-up | admin.staff_role.deleted |
| GET | `/admin/staff-roles/{role_id}` | `getStaffRole` | staff-roles | capability staff.manage |  |
| PATCH | `/admin/staff-roles/{role_id}` | `updateStaffRole` | staff-roles | capability staff.manage, step-up | admin.staff_role.changed |
| GET | `/team/members` | `listTeamMembers` | team | client master (team.manage or team.access) |  |
| POST | `/team/members` | `inviteTeamMember` | team | client master capability team.invite | account.team.member.invited, account.invitation.sent |
| DELETE | `/team/members/{user_id}` | `removeTeamMember` | team | client master capability team.manage | account.team.member.removed |
| GET | `/team/members/{user_id}` | `getTeamMember` | team | client master capability team.manage |  |
| PATCH | `/team/members/{user_id}` | `updateTeamMember` | team | client master capability team.manage | account.team.member.updated |
| PUT | `/team/members/{user_id}/access` | `setTeamMemberAccess` | team | client master capability team.access | account.team.access.changed |
| POST | `/team/members/{user_id}/invitation` | `resendTeamInvitation` | team | client master capability team.invite | account.invitation.sent |
| POST | `/team/members/{user_id}/password-reset` | `sendTeamMemberPasswordReset` | team | client master capability team.manage | auth.password.reset.requested |
| PUT | `/team/members/{user_id}/protocols` | `setTeamMemberProtocols` | team | client master capability team.manage | account.user.protocols.changed |
| POST | `/team/members/{user_id}/reactivate` | `reactivateTeamMember` | team | client master capability team.manage | account.team.member.reactivated |
| POST | `/team/members/{user_id}/suspend` | `suspendTeamMember` | team | client master capability team.manage | account.team.member.suspended |
| GET | `/team/projects` | `listTeamProjects` | team | client master (team.invite or team.access) |  |
| POST | `/team/projects` | `createTeamProject` | team | client master capability team.projects.create, when settings storage.clients_can_create_projects is on | project.created, project.grant.added |
| POST | `/team/transfer-master` | `transferClientMaster` | team | client master capability team.transfer_master, step-up | account.client.master.transferred |
| POST | `/admin/clients/{client_id}/users` | `createClientUser` | users | capability users.manage | account.user.created, account.invitation.sent |
| POST | `/admin/ownership/transfer` | `transferOwnership` | users | capability ownership.transfer (non-delegable), step-up | account.admin.master.transferred |
| GET | `/admin/users` | `listUsers` | users | capability users.manage or capability clients.view (client users) or capability staff.m... |  |
| POST | `/admin/users/staff` | `createStaffUser` | users | capability staff.manage | account.user.created, account.invitation.sent |
| DELETE | `/admin/users/{user_id}` | `deleteUser` | users | capability users.manage or capability staff.manage (by kind), step-up | account.user.deleted |
| GET | `/admin/users/{user_id}` | `getUser` | users | capability users.manage or capability staff.manage (by kind) |  |
| PATCH | `/admin/users/{user_id}` | `updateUser` | users | capability users.manage or capability staff.manage (by kind) | account.user.updated |
| POST | `/admin/users/{user_id}/deactivate` | `deactivateUser` | users | capability users.manage or capability staff.manage (by kind), step-up | account.user.deactivated |
| POST | `/admin/users/{user_id}/invitation` | `resendInvitation` | users | capability users.manage or capability staff.manage (by kind) | account.invitation.sent |
| POST | `/admin/users/{user_id}/password-reset` | `sendUserPasswordReset` | users | capability users.manage or capability staff.manage (by kind) | account.user.password.reset_by_admin |
| PUT | `/admin/users/{user_id}/password` | `setUserPassword` | users | capability users.manage or capability staff.manage (by kind) | account.user.password.set_by_admin |
| GET | `/admin/users/{user_id}/project-access` | `getUserProjectAccess` | users | capability users.manage or capability projects.grants.manage |  |
| PUT | `/admin/users/{user_id}/protocols` | `setUserProtocols` | users | capability users.manage (staff and admin: capability protocols.manage) | account.user.protocols.changed |
| POST | `/admin/users/{user_id}/reactivate` | `reactivateUser` | users | capability users.manage or capability staff.manage (by kind) | account.user.reactivated |
| DELETE | `/admin/users/{user_id}/sessions` | `revokeUserSessions` | users | capability users.manage or capability staff.manage (by kind) | auth.session.revoked |
| GET | `/admin/users/{user_id}/sessions` | `listUserSessions` | users | capability users.manage or capability staff.manage (by kind) |  |
| PUT | `/admin/users/{user_id}/staff-role` | `setUserStaffRole` | users | capability staff.manage, step-up | account.user.role.changed |
| POST | `/admin/users/{user_id}/suspend` | `suspendUser` | users | capability users.manage or capability staff.manage (by kind) | account.user.suspended |
| POST | `/admin/users/{user_id}/unlock` | `unlockUser` | users | capability users.manage or capability staff.manage (by kind) | auth.account.unlocked |

### Phase 5 (9 operations)

| Method | Path | operationId | Tag | Authorisation | Audit event(s) |
|---|---|---|---|---|---|
| GET | `/admin/audit/event-types` | `listAuditEventTypes` | audit | capability audit.view |  |
| GET | `/admin/audit/events` | `listAuditEvents` | audit | capability audit.view | audit.accessed |
| GET | `/admin/audit/events/{event_id}` | `getAuditEvent` | audit | capability audit.view |  |
| GET | `/admin/audit/health` | `getAuditHealth` | audit | capability audit.view |  |
| POST | `/admin/audit/kill-switch/deactivate` | `deactivateKillSwitch` | audit | capability audit.settings, step-up | security.kill_switch.deactivated |
| GET | `/admin/audit/status` | `getAuditStatus` | audit | capability audit.view |  |
| GET | `/admin/audit/verification-runs` | `listVerificationRuns` | audit | capability audit.view or audit.verify |  |
| POST | `/admin/audit/verification-runs` | `startVerification` | audit | capability audit.verify | audit.verification.completed |
| GET | `/admin/audit/verification-runs/{run_id}` | `getVerificationRun` | audit | capability audit.view or audit.verify |  |

### Phase 6 (31 operations)

| Method | Path | operationId | Tag | Authorisation | Audit event(s) |
|---|---|---|---|---|---|
| GET | `/admin/quarantine` | `listQuarantine` | files | capability files.access_all |  |
| DELETE | `/admin/quarantine/{node_id}` | `purgeQuarantined` | files | capability files.access_all | file.purged |
| POST | `/admin/quarantine/{node_id}/release` | `releaseQuarantined` | files | capability files.access_all, step-up | security.file.released |
| GET | `/files/{node_id}/content` | `downloadFile` | files | project permission download | file.download.started, file.download.completed, file.download.failed, file.download.interrupted, file.download.override_scan |
| GET | `/files/{node_id}/preview` | `previewFile` | files | project permission download | file.previewed |
| GET | `/files/{node_id}/cad-preview` | `getCadPreview` | files | project permission download |  |
| GET | `/files/{node_id}/cad-preview/content` | `getCadPreviewContent` | files | project permission download | file.previewed |
| GET | `/files/{node_id}/cad-info` | `getCadInfo` | files | project permission download | file.previewed |
| GET | `/files/{node_id}/cad-info/thumbnail` | `getCadInfoThumbnail` | files | project permission download | file.previewed |
| GET | `/files/{node_id}/thumbnail` | `getFileThumbnail` | files | project permission download |  |
| DELETE | `/jobs/{job_id}` | `cancelJob` | files | job owner (or capability files.access_all) | none |
| GET | `/jobs/{job_id}` | `getJob` | files | job owner (or capability files.access_all) |  |
| POST | `/node-operations/copy` | `copyNodes` | files | project permissions copy (or download) at the source, upload/create_dirs at the destina... | file.copied, folder.copied |
| POST | `/node-operations/delete` | `deleteNodes` | files | project permission delete | file.deleted, folder.deleted |
| POST | `/node-operations/move` | `moveNodes` | files | project permissions rename (and delete) at the source, create_dirs/upload at the destin... | file.moved, folder.moved |
| GET | `/nodes/{node_id}` | `getNode` | files | project permission list |  |
| POST | `/nodes/{node_id}/rename` | `renameNode` | files | project permission rename | file.renamed, folder.renamed |
| DELETE | `/nodes/{node_id}/star` | `unstarNode` | files | project permission list | none |
| PUT | `/nodes/{node_id}/star` | `starNode` | files | project permission list | none |
| POST | `/projects/{project_id}/downloads` | `downloadZip` | files | project permission download (entries the caller cannot read are omitted silently) | file.download.bulk.started, file.download.bulk.completed, file.download.bulk.failed |
| POST | `/projects/{project_id}/folders` | `createFolder` | files | project permission create_dirs | folder.created |
| GET | `/projects/{project_id}/nodes` | `listNodes` | files | project permission list (rows hidden by folder rules are omitted) |  |
| GET | `/projects/{project_id}/nodes/by-path` | `getNodeByPath` | files | project permission list |  |
| POST | `/projects/{project_id}/nodes/check-names` | `checkNames` | files | project permission upload | none |
| GET | `/recent` | `listRecent` | files | session; items re-authorised on read |  |
| GET | `/search` | `searchNodes` | files | project permission list (search is scoped by granted projects, never post-filtered) |  |
| GET | `/starred` | `listStarred` | files | session; items re-authorised on read |  |
| GET | `/trash` | `listTrash` | trash | project permission delete (own deletions) or capability files.access_all |  |
| DELETE | `/trash/items/{trash_item_id}` | `purgeTrashItem` | trash | capability files.access_all | file.purged |
| POST | `/trash/restore` | `restoreTrashItems` | trash | project permission delete at the original location (or files.access_all) | file.restored, folder.restored, folder.created |
| GET | `/uploads/config` | `getUploadConfig` | uploads | session (any signed-in user) |  |
| GET | `/files/{node_id}/versions` | `listFileVersions` | versions | project permission download |  |
| DELETE | `/files/{node_id}/versions/{version_id}` | `purgeFileVersion` | versions | capability files.access_all | file.version.purged |
| GET | `/files/{node_id}/versions/{version_id}/content` | `downloadFileVersion` | versions | project permission download | file.download.started, file.download.completed, file.download.failed, file.download.interrupted |
| POST | `/files/{node_id}/versions/{version_id}/restore` | `restoreFileVersion` | versions | project permission overwrite | file.version.restored |

### Phase 7 (24 operations)

| Method | Path | operationId | Tag | Authorisation | Audit event(s) |
|---|---|---|---|---|---|
| GET | `/account/notification-preferences` | `getNotificationPreferences` | notifications | session (any signed-in user) |  |
| PUT | `/account/notification-preferences` | `updateNotificationPreferences` | notifications | session (any signed-in user) | none |
| GET | `/notifications` | `listNotifications` | notifications | session (any signed-in user) |  |
| POST | `/notifications/read-all` | `markAllNotificationsRead` | notifications | session (any signed-in user) | none |
| POST | `/notifications/{notification_id}/read` | `markNotificationRead` | notifications | session (any signed-in user) (own notifications) | none |
| PUT | `/admin/projects/{project_id}/sharing` | `setProjectSharing` | projects | capability projects.manage | project.sharing.changed |
| GET | `/public/shares/{token}` | `getPublicShare` | public-shares | public (no session); the token plus re-validation of link, project and creator on every... | share.link.accessed |
| POST | `/public/shares/{token}/downloads` | `downloadPublicShareZip` | public-shares | public (no session); the token plus re-validation of link, project and creator on every... | file.download.bulk.started, file.download.bulk.completed, file.download.bulk.failed |
| GET | `/public/shares/{token}/files/{node_id}/content` | `downloadPublicShareFile` | public-shares | public (no session); the token plus re-validation of link, project and creator on every... | file.download.started, file.download.completed, file.download.failed |
| GET | `/public/shares/{token}/nodes` | `listPublicShareNodes` | public-shares | public (no session); the token plus re-validation of link, project and creator on every... | none |
| POST | `/public/shares/{token}/otp` | `requestShareOtp` | public-shares | public (no session); the token plus re-validation of link, project and creator on every... | share.email_otp.sent |
| POST | `/public/shares/{token}/otp/verify` | `verifyShareOtp` | public-shares | public (no session); the token plus re-validation of link, project and creator on every... | share.email_otp.verified, share.email_otp.failed |
| POST | `/public/shares/{token}/unlock` | `unlockShare` | public-shares | public (no session); the token plus re-validation of link, project and creator on every... | share.link.accessed, share.password.failed, share.locked |
| GET | `/admin/email/outbox` | `listEmailOutbox` | settings | capability settings.manage |  |
| POST | `/admin/email/outbox/{outbox_id}/retry` | `retryEmail` | settings | capability settings.manage | none |
| POST | `/admin/settings/email/test` | `sendTestEmail` | settings | capability settings.manage | none |
| GET | `/admin/shares` | `listAllShares` | shares | capability shares.manage_all |  |
| POST | `/admin/shares/{share_id}/revoke` | `adminRevokeShare` | shares | capability shares.manage_all | share.link.revoked |
| GET | `/shares` | `listShares` | shares | session; own links, or client master (scope=team) |  |
| POST | `/shares` | `createShare` | shares | project permissions share + download (upload_request: upload) AND grant.can_share, with... | share.link.created |
| GET | `/shares/{share_id}` | `getShare` | shares | link creator, client master of the creator's client, or capability shares.manage_all |  |
| PATCH | `/shares/{share_id}` | `updateShare` | shares | link creator, or capability shares.manage_all | share.link.updated |
| GET | `/shares/{share_id}/accesses` | `listShareAccesses` | shares | link creator, or capability shares.manage_all |  |
| POST | `/shares/{share_id}/revoke` | `revokeShare` | shares | link creator, client master of the creator's client, or capability shares.manage_all | share.link.revoked |

### Phase 8 (27 operations)

| Method | Path | operationId | Tag | Authorisation | Audit event(s) |
|---|---|---|---|---|---|
| GET | `/activity` | `listActivity` | activity | client member: own activity; client master (team.activity): the whole team; scoped to g... |  |
| GET | `/nodes/{node_id}/activity` | `listNodeActivity` | activity | project permission list; same redaction as /activity |  |
| GET | `/admin/audit/archives` | `listAuditArchives` | audit | capability audit.settings |  |
| GET | `/admin/audit/checkpoints` | `listAuditCheckpoints` | audit | capability audit.view |  |
| POST | `/admin/audit/export` | `exportAudit` | audit | capability audit.export | audit.exported |
| GET | `/admin/branding` | `getBrandingAdmin` | branding | capability branding.manage |  |
| DELETE | `/admin/branding/assets/{kind}` | `deleteBrandingAsset` | branding | capability branding.manage | none |
| GET | `/admin/branding/assets/{kind}` | `getDraftBrandingAsset` | branding | capability branding.manage |  |
| PUT | `/admin/branding/assets/{kind}` | `uploadBrandingAsset` | branding | capability branding.manage | none |
| DELETE | `/admin/branding/draft` | `discardBrandingDraft` | branding | capability branding.manage | none |
| PUT | `/admin/branding/draft` | `updateBrandingDraft` | branding | capability branding.manage | none |
| POST | `/admin/branding/preview` | `previewBranding` | branding | capability branding.manage | none |
| POST | `/admin/branding/publish` | `publishBranding` | branding | capability branding.manage | admin.branding.changed |
| GET | `/admin/dashboard` | `getDashboard` | dashboard | any administrative capability (sections filtered by capability) |  |
| GET | `/admin/sessions` | `listLiveSessions` | dashboard | capability security.manage |  |
| DELETE | `/admin/sessions/{session_id}` | `endLiveSession` | dashboard | capability security.manage | auth.session.revoked |
| GET | `/about` | `getAbout` | meta | public |  |
| POST | `/admin/projects/{project_id}/purge` | `purgeProject` | projects | capability projects.manage and capability files.access_all, step-up | project.purged |
| GET | `/admin/ip-rules` | `listIpRules` | settings | capability security.manage |  |
| POST | `/admin/ip-rules` | `createIpRule` | settings | capability security.manage, step-up | admin.ip_rule.changed |
| DELETE | `/admin/ip-rules/{ip_rule_id}` | `deleteIpRule` | settings | capability security.manage, step-up | admin.ip_rule.changed |
| PUT | `/admin/ip-rules/{ip_rule_id}` | `updateIpRule` | settings | capability security.manage, step-up | admin.ip_rule.changed |
| GET | `/admin/settings` | `listSettings` | settings | any settings capability (settings.manage, protocols.manage, security.manage, audit.sett... |  |
| GET | `/admin/settings/{section}` | `getSettings` | settings | per section: protocols, transport: protocols.manage; security, session: security.manage... |  |
| PUT | `/admin/settings/{section}` | `updateSettings` | settings | per section: protocols, transport: protocols.manage; security, session: security.manage... | admin.settings.changed, audit.settings.changed, security.insecure_transport |
| GET | `/admin/transport/status` | `getTransportStatus` | settings | capability protocols.manage |  |
| GET | `/admin/storage` | `getStorageOverview` | storage | capability settings.manage |  |

## 5. Gaps and contradictions found in the architecture documents

Builders must reconcile these. Where a choice was needed, the spec follows the item in bold.

| # | Finding | Choice in the spec / action |
|---|---|---|
| 1 | Cookie name: security.md §4.2 says `__Host-session`; the brief says `__Host-ef_session`. | **`__Host-ef_session` / `ef_session`.** Update security.md. (docs reconciled) |
| 2 | Audit event names differ between docs. file-transfer §8-9 and storage §6-7 use `file.delete`, `file.restore`, `file.purge`, `file.bulk_download`, `file.create`, `file.move`, `folder.create`; the catalogue (audit-system §2.1) has `file.deleted`, `file.restored`, `file.purged`, `file.download.bulk.*`, `file.moved`, `folder.created`. `file.version.skipped` (storage §7.1) and `file.quarantined` (storage §8) are not in the catalogue (the catalogue has `security.file.quarantined`). | **Catalogue names.** Add `file.version.skipped` to the catalogue or drop it; fix the other docs. |
| 3 | Hold-until-scanned: storage §8 says the policy is "default off"; D9 and security §4.11 say on when ClamAV is enabled. | **D9** (`scan_mode=hold_until_scanned`). (docs reconciled) |
| 4 | Folder-rule audience: the prototype (A5) shows "Client members, not the master", but `folder_rules.audience` allows only `clients`, `non_admins`, `principal`. | API enum adds **`client_members`**; database §4.2 CHECK constraint must be extended. |
| 5 | Per-client protocol and sharing switches (A3: protocols allowed, share links, upload requests) have no columns; security §4.12 mentions a per-client kill switch. | API exposes them on the client (`allowed_protocols`, `sharing.links_enabled`, `sharing.upload_requests_enabled`). Add `clients.allowed_protocols text[]`, `clients.sharing_enabled`, `clients.upload_requests_enabled`; propagate to `users.allowed_protocols` (bounded). |
| 6 | Share dialog (C9) has "Notify me when someone downloads" and "Allow downloads"; `share_links` has neither. | `notify_on_download` is in the API (needs a column). "Allow downloads" (view-only links) is **not** in the API: no preview-only mode exists in the sharing policy. Decide or drop from the design. |
| 7 | Missing storage for: pinned projects (IA: up to 8), notification preferences, user theme preference, branding draft/published state and fields (tagline, support email/phone, email footer), a `jobs` table (file-transfer §9 mentions one; no DDL), `trash_items.correlation_id` (storage §6.2 groups by it), a per-file version number (derive by order, or add a column). | Spec assumes these exist; add migrations. |
| 8 | Step-up re-authentication is required by security §4.2 but no mechanism is defined. | `POST /auth/reauth` with a 5-minute window; inline `password` on transfer and purge operations. |
| 9 | storage.md mentions a "restore permission" and a "purge capability" that permissions.md does not define. | Restore needs `delete` at the original location (or `files.access_all`); early purge, version purge and quarantine actions need `files.access_all`. (docs reconciled) |
| 10 | Transport mode: the TLS mode is host configuration (`EASYFTP_TLS_MODE`, `easyftp apply`), but IA screen A8 edits it in the UI. | `transport` settings are writable, but `pending_apply=true` until the host applies them; `allow_insecure_http` is read-only. Needs an apply mechanism design (no Docker socket in the app). |
| 11 | Live protocol sessions (dashboard, account sessions) have no table; `app.sessions` is web only. "Current activity" and "End session" for protocol sessions need the SFTPGo connections API. Prototype session locations ("Portland, OR") need GeoIP, which is not planned. | `LiveSession` and `AccountSession` are assembled from `app.sessions` plus SFTPGo `/connections`; location is dropped. |
| 12 | Session lifetimes are marked "defaults to be confirmed" (security §4.2). | The defaults from security.md are used and exposed in the `session` settings section. (docs reconciled) |
| 13 | Client activity is a top-level `/activity`, not `/team/...`: members use it too. The `team.activity` capability gates only the team-wide scope. | As documented on `listActivity`. |
| 14 | Public share URL is `/s/:token` (IA P3), API is `/api/v1/public/shares/{token}`. | Created links use `<public_url>/s/<token>`; the SPA calls the public API. |
| 15 | OpenAPI 3.1 and oapi-codegen: 3.1 type arrays (`type: [string, "null"]`), `const` and `oneOf` with `{type: 'null'}` are used throughout. oapi-codegen (kin-openapi) has limited 3.1 support. | Validated with Redocly and openapi-typescript. For the Go side, either use a 3.1-capable generator version or add a generation step that down-converts to 3.0 (nullable); test this in Phase 4 before writing handlers. |
| 16 | Protocol "hold until scanned" and quota on protocols are enforced in SFTPGo hooks, not this API. | Not described here; see file-transfer §5 to §6. |

