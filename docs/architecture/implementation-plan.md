# Implementation Plan

Status: **Phase 1 proposal**, awaiting review.
Related: [overview](overview.md) · [permissions](permissions.md) · [audit-system](audit-system.md) · [file-transfer](file-transfer.md) · [storage](storage.md) · [database](database.md) · [security](security.md) · [licensing](licensing.md) · [sftpgo-assessment](sftpgo-assessment.md) · [deployment/docker](../deployment/docker.md)

Sizes are rough relative effort (S < M < L < XL), not calendar estimates. Version numbers are pinned in Phase 3, not here.

## Phase plan

| Phase | Goal | Key deliverables | Depends on | Exit criteria (testable) | Size |
|---|---|---|---|---|---|
| 1 Architecture | Agree the design | Architecture docs, this plan, spike findings | none | Owner reviews docs; D1 to D3 resolved; remaining decisions answered or explicitly deferred | M |
| 2 UX & visual design | Design before frontend code, using the Impeccable design skill workflow | Visual direction, information architecture, client portal, admin area, file manager, upload queue, audit viewer, branding UI, design tokens, component inventory | 1 | Every screen in the IA has a design; tokens exported as CSS variables; WCAG 2.2 AA contrast checked on tokens; owner signs off | M |
| 3 Infrastructure | Runnable skeleton end to end | Compose stack, PostgreSQL 18, Go skeleton (`serve`, `worker`, `migrate`), SFTPGo integration skeleton (pinned image, hook listener), storage layout, config and secrets (`easyftp init`), health endpoints, migrations, CI pipeline | 1 (D1, D4, D6) | `docker compose up` on a clean host reaches `/readyz` green; all four TLS modes (`acme`, `selfsigned`, `http`, `external`) start and pass smoke tests, and `http` refuses to start without `EASYFTP_ALLOW_INSECURE_HTTP=true`; migrations up/down clean; SFTPGo reaches the internal hook listener; CI gates (see Engineering workflow) pass; SFTPGo contract-test harness runs | L |
| 4 Identity & permissions | Who can do what, enforced everywhere | Auth, sessions, company roles (single portal admin + company staff with capability roles), clients, client master + client team management, projects, grants, `authz` package, SFTPGo external auth + user provisioning + propagation, protocol access policy | 3 (D2, D3) | Authz matrix tests green; suspension closes open sessions on all protocols within the configured bound; login over SFTP/FTPS/WebDAV works with the same credentials; single-admin and one-master-per-client invariants hold (partial unique indexes); I8 isolation tests green; no route lacks an authz check (route-enumeration test) | XL |
| 5 Audit foundation | Tamper-evident audit of every operation, **complete and tested before file management expands** | Writer, sealer, checkpoints, `audit verify` CLI, hook capture for SFTP/FTP/FTPS/WebDAV, log witness reconciler, transfer reconciler, kill switch, failure handling | 4 (D7) | Tamper tests fail verification at the exact seq; DB fault injection denies mutations and trips the kill switch; reconciler backfills a hook-less operation; all protocol capture tests green; "no new operation without an audit event type" test in CI | XL |
| 6 File management | Core product value | File index + reconciler, browser API, tus uploads, downloads, previews, rename/move/copy/delete, trash, versions, ClamAV | 5 (D9, D10) | Multi-GB upload resumes after interruption; every file op emits audit events on web and protocols; index drift detected and repaired; isolation matrix green for all file operations | XL |
| 7 Sharing & notifications | External sharing and email | Share links (hashed tokens, creator re-check), admin per-project and global off switch, email outbox, notification preferences | 6 (D8) | Revoked, expired, and out-of-scope links return 404 and an audit event; share access re-checks creator permissions; emails are sent via outbox with retry | M |
| 8 Administration | Operate the system from the UI | Dashboard, client/project/user management UI, branding (logo pipeline), staff and client-team management UI, About/legal page (AGPL notice, SFTPGo attribution, source links), storage management, audit viewer, system config | 2, 6, 7 (D5) | Admin can onboard a client, project, and user end to end in the UI; staff roles and client team members manageable in the UI; About page shows the AGPL and SFTPGo items (D1); audit viewer filters, verifies, and exports; logo pipeline rejects malicious SVG | L |
| 9 Hardening & release | Prove it, document it, ship it | Security review, isolation tests, audit completeness suite, performance tests, backup/restore, deployment tests, docs review | 8 | ZAP baseline clean of high findings; http-mode warning banner, dashboard notice and `security.insecure_transport` audit tests green (including cookie flags and HSTS off); k6 targets met (set in Phase 3); restore drill passes; license compliance items verified (LICENSE and SPDX headers, SFTPGo attribution, trademark line, source links, SBOM licences); all mandatory tests in [Testing strategy](#testing-strategy) green; release SBOM published | L |

Phase 2 and Phase 3 run in parallel after Phase 1. Frontend implementation starts only after Phase 2 sign-off; backend work in Phases 3 to 5 needs no UI beyond a minimal login for testing.

```mermaid
flowchart LR
    P1[1 Architecture] --> P2[2 UX & visual design]
    P1 --> P3[3 Infrastructure]
    P3 --> P4[4 Identity & permissions]
    P4 --> P5[5 Audit foundation]
    P5 --> P6[6 File management]
    P2 --> P6
    P6 --> P7[7 Sharing & notifications]
    P6 --> P8[8 Administration]
    P7 --> P8
    P2 --> P8
    P8 --> P9[9 Hardening & release]
    P5 -. "gate: audit complete and tested" .-> P6
```

Notes:

- Phase 5 is a hard gate. No file-management feature merges until audit capture for that operation class exists and its tests pass.
- Phase 4 can start audit-writer work early (the writer is a library the auth code calls), but the sealer, reconcilers, and kill switch belong to Phase 5.
- Phase 2 outputs feed Phase 6 (file manager, upload queue) and Phase 8 (admin, audit viewer, branding UI).

## Decisions needed from the owner

| ID | Decision | Options | Recommendation | Blocks | Status |
|---|---|---|---|---|---|
| D1 | Licensing path for SFTPGo (AGPL-3.0-only plus NOTICE terms), see [licensing](licensing.md) | A: license EasyFTP under AGPL-3.0. B: stay proprietary and obtain written permission or a commercial licence from SFTPGo. C: build our own protocol gateway (pkg/sftp, ftpserverlib, x/net/webdav) | A if this is single-company self-use. B, then C as the fallback, if EasyFTP becomes a commercial product | Phase 3 | ✅ Resolved 2026-12-06: license EasyFTP under AGPL-3.0-only (option A). LICENSE file and SPDX headers from Phase 3; SFTPGo NOTICE §7 terms and the AGPL §13 source offer implemented in the Phase 8 About/legal page and verified in Phase 9. Options B and C not pursued. |
| D2 | Client model | (a) A client is an organisation with one or more users (assumed throughout [permissions](permissions.md)). (b) Each client is a single user | (a). It also covers (b) as the one-user case | Phase 4 | ✅ Resolved 2026-12-06: company side has exactly one portal admin (non-delegable capabilities, transferable) plus any number of company staff with configurable roles (in scope for v1). A client is an organisation with exactly one client master and any number of client team members; the client's project grant is the permission ceiling; master manages the team within it (invariant I8). |
| D3 | Protocol credentials when MFA is enabled | Same password everywhere (the stated requirement) vs app passwords required once MFA is on | Default to the same password; enforce app passwords for admins and staff | Phase 4 | ✅ Resolved 2026-12-06: no MFA and no app passwords in v1 (deferred, not dropped). One username and password works on web, SFTP, FTPS and WebDAV. Compensating controls listed under risk R16. |
| D4 | Plain (unencrypted) FTP | Disabled by default with an admin switch vs removed entirely | Keep disabled by default, admin may enable with a warning | Phase 3 | ✅ Resolved 2026-12-06: plain FTP is off by default with an admin switch in Settings (FTPS, SFTP and WebDAV are always available); enabling it shows a persistent warning and writes an audit entry. |
| D5 | Client activity visibility default | Off / own activity only / whole project | Members: own activity; client master: whole team within the client's projects (no IP/UA) | Phase 8 | ✅ Resolved by D2 (2026-12-06) |
| D6 | Deployment network | Public DNS with 80/443 for ACME vs provided certificates vs behind an existing reverse proxy. SFTP on host port 2222 vs 22 | Decide per site; default compose assumes ACME and 2222. Note a proxy in front changes client-IP handling (see uncertainties) | Phase 3 | ✅ Resolved 2026-12-06: production default is a public hostname with 80/443 open and automatic ACME TLS via Caddy, but EasyFTP must also run on a bare IP with no TLS (plain HTTP). `EASYFTP_TLS_MODE` = `acme` (default) / `selfsigned` / `http` (needs `EASYFTP_ALLOW_INSECURE_HTTP=true`) / `external`; `EASYFTP_PUBLIC_URL` is the canonical base URL. Controls for http mode in [security §4.14](security.md#414-transport-security); modes switchable later via `easyftp apply`. |
| D7 | Audit retention and anchoring | Default 7 years retention with a 24-month online window. External anchoring sink: SIEM, email, S3 Object Lock, or RFC 3161 TSA | Defaults as stated; pick one sink the owner already operates | Phase 5 | Open |
| D8 | Sharing for clients | On for all vs off by default with per-project enablement | Off by default, admins enable per project | Phase 7 | ✅ Resolved 2026-12-06: sharing is on for all clients (differs from the recommendation); any client user whose effective permissions include download and whose profile grants share may create links in any of their projects without per-project enablement, company staff can always share, admins keep a per-project and global off switch, and every link keeps hashed tokens, a creator permission re-check at access time, expiry and an audit entry. |
| D9 | Hold-until-scanned for unscanned downloads | On vs off when ClamAV is enabled | On when ClamAV is enabled | Phase 6 | ✅ Resolved 2026-12-06: hold-until-scanned is on when ClamAV is enabled; nobody can download a file until it is scanned clean. |
| D10 | Office document previews | Optional LibreOffice or Gotenberg container (heavy) vs PDF, image, and text previews only | Defer; PDF, image, and text only in v1 | Phase 6 | ✅ Resolved 2026-12-06: Office previews are deferred; v1 previews only PDF, images and text. |

## Risk register

| # | Risk | Likelihood | Impact | Mitigation | Owner phase |
|---|---|---|---|---|---|
| R1 | AGPL derivative-work dispute over SFTPGo integration | Low (resolved by D1: AGPL-3.0-only) | Low | EasyFTP is AGPL-3.0-only; follow the compliance plan in [licensing](licensing.md) (verified in Phase 9); keep the gateway interface narrow so option C stays a technical contingency | 3, 8, 9 |
| R2 | SFTPGo hooks for rename, mkdir, and copy are post-only; they cannot be pre-empted | High (by design) | Medium | Permissions enforced at SFTPGo user/folder level so denied ops never occur; hook records outcome; log witness reconciler catches gaps; documented in [audit-system](audit-system.md) | 5 |
| R3 | Synchronous hook latency degrades protocol UX | Medium | Medium | Internal listener on the same host, no external calls in hook path, indexed lookups, latency budget and k6 test; timeouts fail closed with clear client errors | 5, 9 |
| R4 | SFTPGo upgrade changes hook payload or semantics | Medium | High | Pin the image by digest; contract tests in CI run against the pinned image and fail on payload or behaviour change; upgrades are a deliberate PR | 3 |
| R5 | WebDAV client quirks (Windows 50 MB limit, locking, Office save patterns) | High | Medium | Document supported clients; test with gowebdav and a Windows client manually; recommend SFTP/web for large files | 5, 9 |
| R6 | FTP passive mode and NAT problems | High | Low to medium | Fixed passive range, `force_passive_ip`, firewall docs, deployment test; FTPS explicit only by default | 3, 9 |
| R7 | File index drifts from the filesystem | Medium | Medium | Lazy per-directory reconciliation, periodic reconciler, drift metric and audit events; filesystem is authoritative for content, index for listings | 6 |
| R8 | Audit sealer stalls behind long-running transactions | Medium | High | Seal only below the snapshot xmin; alert on seal lag; statement and transaction timeouts for app roles; health page shows lag | 5 |
| R9 | Large uploads fail through proxies or CDNs | Medium | Medium | tus chunking, Caddy body limits per [docker](../deployment/docker.md), documented CDN restrictions, toxiproxy resume tests | 6 |
| R10 | Storage growth from trash and version copies (reflink shares blocks; full copy on ext4) | Medium | Medium | Quota accounting that counts retained trash and version bytes, purge jobs, disk-free refusal threshold, storage management UI | 6, 8 |
| R11 | Scope creep (long feature list) | High | Medium | Phase exit criteria are the scope; new features need an owner decision; deferral list kept (D10, HA, MFA and app passwords) | all |
| R12 | Single host, no HA in v1 | Certain | Medium | State explicitly in docs; backup/restore drill; documented recovery time; stateless app containers simplify later HA | 9 |
| R13 | Key-person dependency on audit and crypto code | Medium | High | Design docs, small well-tested package, independent `audit verify` CLI and format spec, mandatory second review for these paths | 5 |
| R14 | Interrupted protocol overwrite loses the original (spike Q8) | Medium | High | Pre-upload reflink/copy into `versions/`; reconciler auto-restores the latest version; XFS/btrfs recommended; `protocol_copy_max_bytes` guard | 5, 6 |
| R15 | FTP/FTPS partial uploads are indistinguishable from complete ones (spike Q8) | Medium | Medium | `metadata.completeness="unverifiable"`; overwrites protected by version copy; recommend SFTP/web for large files | 5 |
| R16 | No MFA in v1 (D3): password compromise gives full account access | Medium | High | Password policy (min length 12, offline breached/common-password check); shared throttle, progressive delays and lockout across web and protocols plus SFTPGo defender; portal-admin protocol access off by default; optional IP allowlist for admin area and protocol access; email to the user on password change and login from a new IP (Phase 7); session idle/absolute timeouts; generic error messages; MFA and app passwords reserved for a later migration | 4, 7 |

## Technical uncertainties and spikes

Spike status refers to the empirical work in `research/sftpgo-spike/`. Results are being finalised; spike-resolved items are marked Verified with the outcome; remaining items are Phase 3 work.

| Item | Status | How to verify |
|---|---|---|
| Synchronous `upload` hook failure deletes the uploaded file | Verified (spike Q4): non-2xx after 3 retries deletes the target, even on overwrite; no other post-hook failure has effect | Contract test: hook returns 500, assert file absent and client receives an error |
| `file_size` in download events on partial or aborted downloads | Verified (spike Q3): bytes sent by server, no total; WebDAV aborts report status=1, SFTP/FTP status=2 | Contract test with interrupted SFTP and FTP reads; compare to log witness bytes |
| Pre-delete hook moves file into trash | Verified (spike Q5): move + 200 makes SFTPGo skip its removal and still fire `delete`; hardlink idea dropped | Contract test: delete over each protocol, assert inode survives in trash on the same filesystem |
| WebDAV recursive DELETE event shape | Verified (spike Q6): per-file pre-delete/delete, rmdir deepest-first, one session id per request, not atomic | Delete a populated directory over WebDAV; assert per-file or per-directory events and trash handling |
| WebDAV COPY and MOVE events | Verified (spike Q2/Q7): COPY fires no `copy` (pre-upload+pre-download+upload+download in one session); MOVE fires `rename`, overwritten target goes through delete | Issue COPY/MOVE via gowebdav; assert event types and fields |
| Interrupted upload status code in hook payload | Verified (spike Q8): SFTP/WebDAV status=2 and original lost on overwrite; FTP commits partial file as status=1 | Kill client mid-upload over each protocol; assert status and partial file handling |
| External auth auto-creates virtual folders | Verified (spike Q1): no; login fails if the folder object is missing; create via REST at project creation | Return user JSON with new folder; assert folder usable without prior REST creation |
| WebDAV user cache versus revocation | Verified (spike Q1/Q10): set `external_auth_cache_time=300`; DELETE user revokes immediately | Revoke grant while WebDAV client active; measure time until denial with REST delete and cache settings |
| Connection close API and `disconnect` parameter | Verified (spike Q10): DELETE user and `PUT ?disconnect=1` drop sessions immediately; `/connections` API works | Call the REST endpoints with open SFTP, FTP, and WebDAV sessions; assert closure |
| Folder quota usage API | Partly verified (spike Q10): `PUT /quotas/folders/{name}/usage?mode=add or reset` exists; decide in Phase 3 | Compare REST usage with our own accounting after uploads and deletes; decide if we use it or our own counters |
| River licence | To verify in Phase 3 | Read the licence of the pinned release and its dependencies; fall back to a small PG-native queue on `SKIP LOCKED` |
| resvg licence | To verify in Phase 3 | Check licence and the Go binding or CLI invocation path; alternative is a pure-Go rasteriser |
| TypeScript 7 tooling compatibility (typescript-eslint needs the TS API; may need TS 6) | To verify in Phase 3 | Build a skeleton with tsc 7, eslint, vitest, and Vite; if linting fails, pin TS 6 for tooling and revisit |
| `os.Root` cross-root rename (tus staging to project root) | Open | Prototype with `renameat` on directory file descriptors via `golang.org/x/sys/unix`; fuzz and race-test; keep staging and projects on one filesystem |
| Caddy to SFTPGo WebDAV client IP forwarding | To verify in Phase 3 | Check that SFTPGo honours `X-Forwarded-For` from a trusted proxy config; assert hook payload `ip` equals the real client |
| SFTPGo certificate reload for FTPS without restart | To verify in Phase 3 | Replace the cert file; test whether a signal or REST call reloads it; otherwise schedule a controlled restart |
| `temp_path` honoured for virtual-folder overwrites (R3) | To verify in Phase 3 | Set `temp_path=/data/staging/sftpgo-tmp`; overwrite over SFTP/WebDAV; assert no `.sftpgo-upload.*` in the target dir (index ignores them regardless) |
| Return a random `password` in user JSON to avoid hash persistence (R8) | To verify in Phase 3 | Login, inspect SFTPGo DB; assert the client's password is not hashed and login still works |
| `http.headers` shared secret on hooks (R7) | To verify in Phase 3 | Configure the header; assert every hook type carries it and the handler rejects requests without it |
| `filters.ftp_security` per user (R13) | To verify in Phase 3 | With plain FTP enabled, assert users requiring TLS are refused on plain FTP; confirm field name |
| Reflink/copy performance and pre-upload timeout (R2) | To verify in Phase 3 | Overwrite 1, 5 and 20 GB files on XFS and ext4; measure copy time against the hook timeout (>= 60 s) and `protocol_copy_max_bytes` |
| WebDAV COPY classification heuristic (R14) | To verify in Phase 3 | Session with pre-upload and pre-download classified as COPY; test with Finder, Windows, gowebdav, and a plain GET+PUT pair |
| FTP ABOR behaviour | Not tested in the spike | Abort uploads and downloads with ABOR; assert status and partial file handling |
| Controlled SFTPGo restart without Docker socket | Open | Options: healthcheck-driven restart policy plus an exit endpoint, or a host-side systemd timer; never mount the Docker socket into the app |

## Testing strategy

### Pyramid and tooling

| Layer | Scope | Tooling |
|---|---|---|
| Unit | Pure Go logic: path validator, name rules, authz, audit hashing, state machines | `go test -race`, table-driven tests; the authz matrix is generated from the permission model |
| Fuzz | Path validator, name rules, JCS canonicalisation, hook payload parsing | Go native fuzzing, seed corpus from traversal and Windows-reserved-name lists; run briefly in CI, longer nightly |
| Integration | Real PostgreSQL 18 and the pinned SFTPGo image, app, worker | testcontainers-go; real protocol clients: `github.com/pkg/sftp`, `github.com/jlaffaye/ftp` (FTPS), `github.com/studio-b12/gowebdav` |
| Contract | SFTPGo hook payloads and semantics, incl. never-200-empty auth (R7) and upload-hook deletion semantics (R4) | Integration tests tagged `contract`, run against the pinned image digest; fail CI on any change |
| Fault injection | Interrupted transfers, DB failure, slow hooks | toxiproxy between clients and services; PG fault injection by revoking privileges, pausing the container, or lock contention |
| E2E | Browser flows: login, browse, upload, share, admin | Playwright |
| Performance | Concurrent uploads and downloads, listing, hook latency | k6, targets fixed in Phase 3 from owner's sizing |
| Security | Baseline scan of a running stack | OWASP ZAP baseline in CI; manual checks from [security §6](security.md) |
| Backup/restore | Full restore into an empty host | Scripted drill, nightly in CI |

Principles:

- Isolation and audit tests are generated from matrices (protocol x operation x object) so new operations are covered automatically.
- Every denial test asserts three things: the operation failed, a security audit event exists, and zero bytes of the foreign object were returned.
- Integration tests never mock the database or SFTPGo.

### Mandatory tests mapped to approach

**Client isolation** (generated matrix: protocol x operation x foreign object, expect deny, security event, zero bytes leaked)

| Test | Approach | Phase |
|---|---|---|
| Client A cannot access client B's project | Matrix over list, stat, read, write, delete, rename, copy, mkdir with B's project as target, as A, on every protocol | 4, 6 |
| Client A cannot access client B's files | Same matrix at file level, including known file IDs and paths inside B's project | 6 |
| Guessed file URL | Request B's file by ID, storage key, and preview and download URLs as A; expect 404, not 403, identical to a nonexistent object | 6 |
| Via SFTP | pkg/sftp as A: try virtual paths of B, `..`, absolute paths, symlink names | 4, 6 |
| Via FTP/FTPS | jlaffaye/ftp as A: same set; plain FTP covered only when enabled | 4, 6 |
| Via WebDAV | gowebdav as A: PROPFIND, GET, PUT, MOVE, COPY, DELETE on B's paths | 4, 6 |
| Via API | HTTP client as A against every route with B's identifiers; route enumeration guarantees full coverage | 4, 6 |
| I8: client master confined to own client | As master of A, target B's users and projects by ID (invite, edit, suspend, remove, reset, set access, view activity, transfer master); expect 404 plus security event; no change to B | 4 |
| I8: ceiling | Master of A cannot grant a member a project outside A's grants or a profile above A's grant; cannot change A's grants or folder rules; cannot demote or remove self without transfer | 4 |
| Team visibility | Member sees own activity only; master sees whole team within A's projects incl. team account events and login success/failure; never IP or user agent, never other clients | 8 |

**File permissions**

| Test | Approach | Phase |
|---|---|---|
| Clients manage files in assigned projects | Per grant profile, verify each allowed and denied operation on web and protocols | 4, 6 |
| Clients cannot manage files outside assigned projects | Covered by the isolation matrix plus ungranted projects within the same client | 4, 6 |
| Admins access all | Admin sessions across all projects; admin protocol access verified off by default and on when enabled | 4, 6 |
| Suspension blocks every protocol | Suspend user and suspend client: new logins fail on web, SFTP, FTP/FTPS, WebDAV; an already-open SFTP session is closed; a cached WebDAV user is denied within the documented bound | 4 |

**Audit completeness**

| Test | Approach | Phase |
|---|---|---|
| Every successful file operation produces an event | Operation catalogue x protocol matrix; after each success, assert the expected event type and fields exist | 5, 6 |
| Failed operations produce events where observable | Denied, quota, and error cases per protocol; assert events or documented non-observable cases | 5, 6 |
| FTP, SFTP, and WebDAV operations recorded | Protocol client scripts; compare hook events with witness log reconciliation | 5 |
| Downloads record completion or failure | Complete, aborted, and failed downloads on each path; assert transfer state and event | 5, 6 |
| Uploads record completion or failure | Same for uploads including interrupted and quota-failed | 5, 6 |
| Admin changes recorded | Route and handler enumeration test: every mutating admin route declares an audit event type; behavioural spot checks | 4, 8 |
| Events cannot be modified through the app | Attempt UPDATE, DELETE, TRUNCATE using the app role; assert privilege error and trigger block; no API exposes edit | 5 |
| Integrity verification detects tampering | In a test database, as superuser edit, delete, and reorder rows; `audit verify` must fail at the exact seq in each case; also checkpoint signature tampering | 5 |
| Audit failure prevents unaudited critical mutations | Fault-inject the audit DB: mutations and protocol hooks are denied, kill switch closes SFTPGo sessions, after recovery the witness backfill creates reconciler events | 5 |

**Upload reliability**

| Test | Approach | Phase |
|---|---|---|
| Large uploads (multi-GB) | tus client in Go and Playwright with generated sparse files; checksum compare; memory stays bounded | 6 |
| Interrupted resume | toxiproxy cuts connection mid-upload; client resumes from the server offset; final hash matches | 6 |
| Retry | Server 5xx and timeout injection; client backoff completes the upload | 6 |
| Concurrent uploads | k6 and Go load test with many parallel uploads to one and many projects; no corruption, correct quota | 6, 9 |
| Progress accuracy | Playwright checks displayed progress against server offsets | 6 |
| Survives navigation and refresh | Playwright reloads and navigates mid-upload; queue restores and resumes | 6 |

**Security**

| Test | Approach | Phase |
|---|---|---|
| Path traversal | Fuzz path validator; HTTP and protocol-level traversal corpora; assert `os.Root` rejects escapes | 3, 6 |
| Unauthorized API access | Unauthenticated and wrong-role requests for every route via OpenAPI enumeration | 4 |
| Session expiration | Idle and absolute timeout with a controllable clock; security-stamp invalidation | 4 |
| Account suspension | See File permissions | 4 |
| Malicious filenames | Name-rule table tests and fuzzing: control chars, Windows reserved names, trailing dot or space, Unicode normalisation, length; applied on web and protocols | 3, 6 |
| Unauthorized share links | Revoked, expired, wrong-scope, guessed token, and creator-lost-access cases | 7 |
| Direct file access | Probe Caddy and SFTPGo for any path serving storage outside the API; check headers (nosniff, CSP sandbox) on user content | 6, 9 |
| Single-admin and master invariants | Second portal admin and second active master per client rejected by the partial unique indexes; master/admin transfer is atomic and audited; `easyftp admin reset-master-password` is audited (source=cli) | 4 |
| Privilege escalation | Role and capability tests for self-grant, client-to-admin, staff scope overreach; ZAP baseline | 4, 9 |

**Additional**

| Test | Approach | Phase |
|---|---|---|
| Backup/restore drill | Nightly CI: populate, back up, restore to a clean environment, run `audit verify`, compare file hashes and counts | 9 (script from 3) |
| SFTPGo contract tests | Pinned image digest; assert hook payload fields, event ordering, **auth never answers 200-empty (R7)**, **upload-hook deletion semantics (R4)**, and the behaviours in the uncertainties table; failing test blocks CI and upgrades | 3, then ongoing |

## Engineering workflow

- **Branching:** one branch per phase or feature, pull requests into `main`; no direct pushes. Phase branches may hold several feature branches.
- **Commits:** conventional commits (`feat:`, `fix:`, `docs:`, `test:`, `chore:`), scope by module (`authz`, `audit`, `transfer`).
- **Contract first:** the OpenAPI 3.1 file is the source of truth. Go server stubs (oapi-codegen) and TypeScript types (openapi-typescript) are generated; CI fails if generated output differs from committed output.

CI gates for every pull request:

| Gate | Tool |
|---|---|
| Formatting and lint | `gofmt`, `golangci-lint`, `go vet` |
| Vulnerabilities | `govulncheck`, `npm audit` |
| Tests | `go test -race`, contract tests against pinned SFTPGo |
| Generated code | `sqlc` diff, OpenAPI codegen diff |
| Migrations | Apply up, down, up on a scratch PostgreSQL 18; schema diff vs expected |
| Frontend | `tsc`, `eslint`, `vitest`, `playwright` |
| Packaging | `docker build` for all images, SBOM generation, images pinned by digest |

Nightly: long fuzz runs, backup/restore drill, ZAP baseline, k6 smoke.

**Definition of done** for any change:

1. Tests at the right layer, including isolation and denial cases for anything touching data access.
2. Documentation updated (architecture docs, OpenAPI, admin docs where relevant).
3. Audit events declared for every new operation: **no new operation without an audit event type**. A CI test enumerates registered routes, hook handlers, worker jobs, and CLI commands and fails if one lacks an event-type declaration (or an explicit, reviewed "no-audit" annotation with reason).
4. Migration is reversible or has a documented reason it is not.
5. No secrets in logs or audit events (redaction test passes).
6. Second reviewer for `authz`, `audit`, and crypto code paths.
