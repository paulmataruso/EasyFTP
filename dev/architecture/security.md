# Security Architecture and Threat Assessment

Status: **Phase 1 proposal**, awaiting review.
Related: [overview](overview.md) · [permissions](permissions.md) · [database](database.md) · [audit-system](audit-system.md) · [file-transfer](file-transfer.md) · [sftpgo-assessment](sftpgo-assessment.md) · [storage](storage.md) · [implementation-plan](implementation-plan.md)

Scope: one self-hosted deployment for one construction company exchanging files with external clients. The overriding requirement is **strict client isolation** plus a **tamper-evident audit** of every operation on every channel. Anything not yet verified by a spike or test is marked *unverified*. Numeric parameters (argon2id cost, timeouts, limits) are starting targets to be benchmarked or tuned in Phase 3.

## 1. Assets and trust boundaries

| Asset | Why it matters | Where it lives |
|---|---|---|
| Client project files | Contractual and commercial confidentiality; isolation between clients is the product | `${DATA_ROOT}/projects/<uuid>/files`, trash, versions, quarantine |
| Credentials | Argon2id password hashes, share-link tokens/passwords | `easyftp` DB (hashes only) |
| Audit log | Evidence of who did what; value depends on tamper-evidence | `audit.events`, chain, signed checkpoints, external anchors |
| Secrets | DB passwords, hook shared secret, audit signing key, encryption key, SFTPGo admin credential | `/srv/easyftp/config`, injected via `*_FILE` |
| Backups | Contain everything above | `/srv/easyftp/backups` |
| Availability | Clients need drawings during bid and build deadlines | Disk space, DB, SFTPGo ports |

```mermaid
flowchart TB
  NET((Internet))
  subgraph HOST["Host (root, Docker daemon = full trust)"]
    subgraph EDGE["edge network"]
      CADDY["web: Caddy<br/>80/443 TLS, SPA"]
      SFTPGO["sftpgo<br/>SFTP 2222 - FTP/FTPS 21 + passive - WebDAV :8090 internal"]
    end
    subgraph BACKEND["backend network"]
      APP["app<br/>public API :8080"]
      HOOK["app internal hook listener :8081<br/>shared secret, never routed by Caddy"]
      WORKER["worker"]
      CLAM["clamav (optional)"]
    end
    subgraph DB["db network (internal only)"]
      PG[("postgres 18<br/>easyftp + sftpgo DBs")]
    end
    DATA[("/data bind mount<br/>one filesystem, UID 1000, umask 027")]
  end
  NET -->|"443: SPA, /api, /uploads, /dav"| CADDY
  NET -->|"SFTP / FTP(S) ports"| SFTPGO
  CADDY -->|/api, /uploads| APP
  CADDY -->|/dav| SFTPGO
  SFTPGO -->|"auth + ops hooks"| HOOK
  APP --- HOOK
  APP --> PG
  WORKER --> PG
  SFTPGO --> PG
  APP --> DATA
  WORKER --> DATA
  SFTPGO --> DATA
  WORKER --> CLAM
  APP -->|"SFTPGo REST :8080 (internal)"| SFTPGO
```

| Boundary | Crossing rule |
|---|---|
| Internet to Caddy | TLS 1.2+, HSTS; only `/`, `/api`, `/uploads`, `/dav` are routed. Hook listener and SFTPGo REST are not reachable. |
| Internet to SFTPGo ports | SFTPGo is the **least-trusted component that touches client files**: it parses hostile protocol input. Every login goes through our external auth hook; every operation through our ops hooks. SFTPGo WebAdmin/WebClient are disabled. |
| SFTPGo to app hook listener | Separate listener on the backend network, shared-secret header, constant-time compare, fail closed. |
| App/worker/SFTPGo to Postgres | Separate roles: app INSERT-only on audit, worker sealer, owner credentials only for `migrate`. SFTPGo has no access to the `easyftp` DB. `db` network is internal only. |
| Containers to `/data` | One UID:GID. SFTPGo, app and worker can all write project files, so isolation between projects relies on SFTPGo virtual-folder mapping (not on OS permissions). See section 5. |
| Host | Root, Docker socket and DB superuser are outside the threat model for confidentiality; see section 5 for what the design still detects. |

## 2. Threat actors

| Actor | Capability | Primary goals |
|---|---|---|
| Anonymous internet attacker | Network access to 80/443 and protocol ports; scanners, botnets | Account takeover, exploit SFTPGo/Caddy/app, DoS |
| Curious or malicious client user | Valid credentials, full file manager in granted projects | Read or modify another client's projects (cross-client), upload malware |
| Malicious or compromised client master | Client-scoped team management (invite, suspend, set member access, view team activity) | Exceed the client's project ceiling, target other clients' users or projects, create backdoor members |
| Compromised client account | Stolen password, possibly stolen session | Exfiltrate that client's data, pivot to other clients, persist via share links |
| Share-link recipient | A link, maybe a password | Exceed link scope, brute force, keep access after revocation |
| Malicious or compromised staff | Capability-scoped access | Exceed capabilities, hide actions |
| Compromised portal admin | The single portal admin: full application access, including non-delegable settings; protocol access only if enabled | Mass exfiltration, erase evidence, create backdoor accounts or staff, transfer the admin role |
| Compromised SFTPGo process (CVE) | Code execution as UID 1000 in the sftpgo container, `/data` rw, `sftpgo` DB, hook secret | Read all projects, forge hook calls, tamper with files |
| Host/root/DB-superuser attacker | Everything on the machine | Read data, rewrite audit |
| Supply chain | Malicious dependency, image or update | Code execution in any container |

## 3. Threat register

STRIDE tags: **S**poofing, **T**ampering, **R**epudiation, **I**nformation disclosure, **D**enial of service, **E**levation of privilege. L/I = likelihood / impact.

| # | Threat | STRIDE | Component | L/I | Mitigations (this design) | Residual |
|---|---|---|---|---|---|---|
| T1 | IDOR / cross-client access by guessing project, file, share or upload IDs | I, E | API, hooks | M/H | I1/I3: every query is `(subject, id)` joined through `project_grants`; no subject-less getters; unauthorised returns 404 and logs `security.access.denied`; UUIDv4 IDs; cross-client integration test suite on every endpoint (generated from the OpenAPI contract) | Developer omits join in a new query; CI lint on sqlc queries touching client-visible tables |
| T2 | Path traversal and symlink escape (web, tus, hooks, zip, SFTPGo) | T, I, E | app, SFTPGo | M/H | All web file access via `os.Root` rooted at the project dir; paths are validated relative segments, never joined strings; SFTPGo confined by virtual folders, `create_symlinks` never granted, SSH commands and SCP disabled; zip extraction is not offered; ingestion rejects symlinks and special files found by the reconciler | Hardlinks are not symlinks: a UID-1000 process could link across projects (see T12) |
| T3 | Malicious filenames: NUL, control chars, backslash, Unicode confusables, RTL override (U+202E), Windows reserved names (`CON`, `NUL`, `COM1`), trailing dot/space, over-long names, case-collisions | T, I | validator, UI, downloads | H/M | Single validator (section 4.6), applied at web, tus pre-create and SFTPGo pre-* hooks; names stored NFC; bidi controls and C0/C1 rejected (not stripped); length limits per segment and path; case-insensitive collision check per directory; UI renders names escaped with bidi isolation; `Content-Disposition` uses RFC 5987 encoding | Post-only protocol ops (rename, mkdir, copy) are checked after the fact: bad names created that way are flagged by the reconciler and renamed or quarantined |
| T4 | Stored XSS via filename, SVG, HTML or other active content | T, I, E | SPA, file serving | H/H | React escapes by default, no `dangerouslySetInnerHTML`; strict CSP; user content served with `Content-Security-Policy: sandbox; default-src 'none'`, `nosniff`, `Content-Disposition: attachment` for risky types; HTML/SVG never inline; SVG thumbnails are sanitised (allowlist) then rasterised with resvg; user content served from the same origin only as sandboxed downloads or pdf.js/image previews fed as blobs | Browser or pdf.js bugs; pdf.js kept current, `isEvalSupported=false` |
| T5 | CSRF on state-changing requests | T, E | API | M/M | `SameSite=Lax` `__Host-` cookie; per-session CSRF token header on all non-GET; Origin/Referer check; no state change on GET; JSON-only bodies with content-type enforcement | Subdomain takeover is out of scope (`__Host-` prefix prevents cookie injection) |
| T6 | Session theft or fixation | S | auth | M/H | Opaque 256-bit session ID, stored hashed; new ID on login and password change; HttpOnly, Secure; idle and absolute timeouts; `security_stamp` invalidates all sessions on password or role change; session list with revoke; IP/UA change logged | Malware on the user device; infostealer takes cookie. Mitigation: short absolute timeout for admins, re-auth for sensitive actions |
| T7 | Credential stuffing and brute force across web and protocols | S | auth, SFTPGo | H/H | Single throttle in the app keyed on (username) and (IP), shared by web login and the external auth hook; SFTPGo defender enabled as a second layer on the protocol ports; progressive delay then temporary lockout; offline breached/common-password check; new-IP login and password-change email notifications; optional IP allowlists for admin area and protocols; aggregated audit events for noise | Lockout-DoS: an attacker can lock a victim out. Tradeoff: per-username lockout is soft (exponential delay, not hard lock), IP-scoped component keeps the legitimate IP usable, admins can unlock. **No MFA in v1 (D3)**: a correct stolen password succeeds, so the compensating controls above are the defence (section 4.4) |
| T8 | User enumeration (responses, timing, reset and invite flows) | I | auth | H/L | Identical error and status for unknown user, wrong password and suspended; unknown user still runs a dummy argon2id verify with the same parameters; reset and invite responses are uniform ("if the account exists, an email was sent"); same behaviour from the hook for protocols | Residual timing from DB or email queue differences is minimal; SFTP banners and protocol behaviour reveal nothing user-specific |
| T9 | Plaintext FTP exposes passwords and files | I | SFTPGo | M/H | Plain FTP **off by default**; FTPS explicit with `tls_mode=1` (TLS required for control and data); implicit FTPS optional; per-client protocol allowlist; admins' protocol access off by default | If an operator enables plain FTP, risk is accepted and shown in the admin UI as a warning banner |
| T10 | WebDAV Basic auth credentials exposed | I | Caddy, SFTPGo | M/H | WebDAV only reachable at `/dav` through Caddy over HTTPS; SFTPGo WebDAV listener bound to the backend network, no published port; HSTS | Credentials are sent on every request (same password as web in v1, D3); throttle, IP allowlist option and HTTPS only (section 4.4) |
| T37 | Interception of credentials, session cookies and file contents in `http` TLS mode (D6) | I, S | Network path, web, WebDAV | Depends on network / H | Mode requires `EASYFTP_ALLOW_INSECURE_HTTP=true`; persistent admin warning banner and dashboard notice; `security.insecure_transport` audited at startup and daily; HSTS off, cookie keeps HttpOnly + SameSite=Lax, CSRF unchanged; SFTP recommended; `selfsigned` recommended for IP deployments; mode change audited and behind non-delegable `protocols.manage` | Residual risk on any shared or untrusted network; accepted only for trusted LAN or VPN (section 5) |
| T11 | Stale SFTPGo user definitions after revocation or grant change | E | SFTPGo, sync | M/H | SFTPGo users are derived and short-lived: `external_auth_cache_time=300` (not extended by activity; 300 s is only the fallback bound if the SFTPGo API is unreachable, [spike Q1](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)); app-side 60 s verified-credential cache keyed by (username, HMAC(password), security_stamp); proactive DELETE user (drops live sessions immediately, [spike Q10](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)) or `PUT ?disconnect=1` in the same audited operation; queued retry in the same tx; pre-* hooks re-check authz per operation; drift detector reconciles every definition against authz | Window between commit and SFTPGo reaction (immediate when DELETE succeeds; <= 300 s if SFTPGo's API is down); bounded by pre-* hook checks for upload, download and delete (not for post-only ops, see section 5) |
| T12 | SFTPGo compromised (CVE): blast radius | E, I, T | SFTPGo | L/H | Runs UID 1000 non-root, no capabilities, read-only root FS, `edge`+`backend` networks only, no access to `easyftp` DB or audit; hooks are the only path to authz data; WebAdmin/Client UIs off; image pinned by digest; Caddy fronts WebDAV; filesystem changes appear in the reconciler and fs index; audit written by app, not SFTPGo | Process can read/write all `/data` (shared UID). Accepted: containment of confidentiality inside SFTPGo is not achievable with one shared UID. Detection: unmatched filesystem events, drift alerts. Alternative gateway (see licensing/sftpgo-assessment) would reduce surface |
| T13 | Hook endpoint spoofing (forged auth/ops events) | S, E, R | hook listener | L/H | Separate listener, not routed by Caddy, only on `backend` network; shared secret header with constant-time compare; secret rotated via `easyftp` CLI; payload `session_id` correlated with live sessions; JSON-log reconciliation catches events that never reached hooks | A compromised container on `backend` with the secret can forge events; the reconciler flags mismatches with the SFTPGo log |
| T14 | Privilege escalation through grants or folder rules | E | authz | M/H | Folder rules can only narrow (permissions = profile AND NOT deny); permission profiles are evaluated by one `authz` package; client users cannot create or edit grants; grant/role changes are audited and admin-only; exactly one portal admin (partial unique index), with ownership transfer and CLI recovery (T36); staff capabilities enumerated (no wildcard); property tests assert `effective ⊆ profile` | Misconfiguration by an admin; surfaced by a "who can access" report |
| T15 | Share-link guessing and password brute force | S, I | sharing | L/M | 256-bit random tokens, hashed in DB; constant-time lookup by hash; per-link and per-IP throttle; optional password (argon2id) with attempt limit; optional email OTP; uniform 404 for invalid/expired/revoked | Weak link password chosen by users; policy minimum length |
| T16 | Share link outlives creator's access | E | sharing | M/M | Links re-validate creator state, project state and creator's current `share` + `download`/`upload` permission on every access (I6); suspension deactivates links (I7); expiry mandatory by default; download caps; revocation immediate. SFTPGo's own shares were not used partly because v2.7.6 fixed "share links not revoked when owner disabled" (GHSA-5jhj-cjcp-jr8r), a bug class we avoid by owning the check | New bugs of the same class are possible in our code; covered by tests |
| T17 | Disk exhaustion and DoS via uploads | D | tusd, SFTPGo, storage | H/M | Free-space threshold refuses new uploads (web, hooks, tus pre-create); per-project quota (client masters can create projects, so the `client_project_quota_bytes` setting caps each one they create, and `clients_can_create_projects` switches the feature off); max file size; staging purge of abandoned uploads; one filesystem so ENOSPC is detected early; per-user concurrent upload and connection limits; Caddy request-body and timeout limits | Distributed slow-upload attacks by authenticated users; per-user limits and audit make the account identifiable |
| T18 | Decompression and image bombs in thumbnailer/preview | D | worker | M/M | Image decode limits (pixel count, dimensions, memory) before decoding; thumbnailer runs in the worker with CPU/memory/time limits and a job timeout; no ImageMagick or shell-outs; SVG rasterised by resvg with resource caps; PDF previews rendered client-side by pdf.js; zip bulk download streams, never expands uploaded archives | Parser bugs in image libraries; worker container has no network except DB and optional clamd, and holds no signing key |
| T19 | Malware distribution through shared files | T, I | clamav, quarantine | M/M | ClamAV scan on finish (optional profile); infected files moved to `quarantine/<uuid>` and removed from index; admin notification; hold-until-scanned by default when ClamAV is enabled (D9; file not downloadable or shareable until clean); scan results audited; clients are warned that scanning is best effort | Zero-days, encrypted archives, and files from protocols that finish before scan when hold mode is off |
| T20 | Audit tampering by admin or DB user | R, T | audit | M/H | App role INSERT-only; triggers block UPDATE/DELETE/TRUNCATE; archival only via SECURITY DEFINER after verified export; content hash per event, hash chain, Ed25519-signed checkpoints, optional external anchoring (see [audit-system](audit-system.md)); `audit verify` CLI; admins have no SQL access through the app | A DB superuser or root can rewrite events not yet sealed or anchored, and can replace the signing key if it is on the same host. External anchoring narrows this to the unanchored tail |
| T21 | Secrets leaked in logs, audit events or error pages | I | all | M/H | Central slog redaction handler (denylist of keys plus typed `Secret` wrapper that renders `[redacted]`); audit event schema has no free-form request-body field; no passwords or tokens in URLs (share tokens only in path, excluded from access logs via Caddy log filter); CI test greps logs from the integration run for known canary secrets | Third-party library logging; SFTPGo debug logs can contain usernames (not passwords) |
| T22 | Backup theft | I | backups | M/H | Backups encrypted (age or restic with a key outside the backup location); DB dump and `/data` backed up separately; keys excluded from backups or sealed separately; restore tested; backup directory 0700 | Loss of the backup key plus backups is a full breach |
| T23 | Email header injection and open redirect | T, S | email, login | M/M | Recipient and subject sanitised (reject CR/LF); templates are static, user-controlled values only in body (escaped); email built with a library that rejects header injection; `next`/redirect parameters accepted only as same-origin relative paths; links in emails built from a configured base URL, never from the Host header | Host-header attacks mitigated by Caddy host matching and configured `public_url` |
| T24 | Clickjacking | T | SPA | L/M | `frame-ancestors 'none'` in CSP plus `X-Frame-Options: DENY`; share pages share the policy | None |
| T25 | Supply chain: Go modules, npm, base images, SFTPGo/Caddy/ClamAV | T, E | build | M/H | Go modules pinned with `go.sum` and `GOFLAGS=-mod=readonly`; `govulncheck`, `npm audit`, lockfiles, `npm ci --ignore-scripts` where possible; images pinned by digest; SBOM per release; minimal runtime images (distroless for the Go binary); dependency additions reviewed; update cadence defined (monthly, immediately for advisories on SFTPGo/Caddy/Go) | Zero-day or compromised maintainer; reduced by minimal runtime privileges and network segmentation |
| T26 | Invitation or password-reset token abuse | S, E | auth | M/H | Single-use 256-bit tokens, stored hashed, short expiry; reset invalidates all sessions (`security_stamp`) and re-syncs the SFTPGo user; token not logged; reset requires no information about account existence | Mailbox compromise is out of scope (no MFA in v1, so a mailbox compromise can take over an account; see section 5) |
| T28 | **External-auth contract bypass**: SFTPGo treats a `200` with an empty body as a successful login of an *existing* user with **any** password ([spike Q1](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)) | S, E | hook listener | L/H | Handler always answers `200` + full user JSON or `403`, never `200`-empty (including on panic/timeout paths: recover middleware returns 403); CI contract test asserts a wrong password and an empty body never log in; SFTPGo users are deleted on revocation | A regression in the handler or a proxy that strips the body; guarded by the contract test on every build |
| T29 | Hook endpoint has no authentication by default: SFTPGo sends **no auth header** on hooks ([spike Q1](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)) | S, E | hook listener | L/H | Shared-secret header configured through SFTPGo `http.headers` (*unverified*, Phase 3 test) plus network isolation: internal listener only, source-network check, not routed by Caddy | If `http.headers` cannot carry the secret, only network isolation remains |
| T30 | **Password hash persisted in the SFTPGo DB**: SFTPGo stores a bcrypt hash of the last password accepted through external auth and validates locally within the cache window ([spike Q1](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)) | I | SFTPGo DB | M/M | `sftpgo` DB has its own role, internal `db` network, never exposed; every password change, suspension or deactivation **DELETEs** the SFTPGo user (wipes the hash; sessions drop immediately, [spike Q10](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)); cache window bounds local validation; Phase 3 test: return a random `password` in the user JSON so the client's password is never hashed | A derived credential copy exists for active users; theft of the `sftpgo` DB yields bcrypt hashes of users' account passwords |
| T31 | Hook retries and duplicate deliveries: SFTPGo retries `5xx` 3 times (+2, +6, +14 s) for pre-hooks and sync actions; `4xx` and external auth are never retried ([spike Q1/Q4/Q11](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)) | T, R | hooks | M/M | All hook handlers idempotent (dedupe key per session/path/action); deliberate denies are `403`, transient failures `503`; `http.retry_max=3` set explicitly | Added latency (up to ~22 s) under audit-store failure |
| T32 | Interrupted protocol overwrite loses the original: with `upload_mode=1` SFTPGo moves the existing file to a temp path at upload start and truncates it ([spike Q8/Q9](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)); a failed `upload` hook also deletes the target ([spike Q4](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)) | T, D | SFTPGo, storage | M/H | Pre-upload makes a **reflink (else full) copy** into `versions/` before returning 200 (hardlink does not work); reconciler auto-restores the latest version when an overwrite ends interrupted with nothing at the target (`file.version.restored`, `recovered=true`); XFS/btrfs recommended; on ext4 copies above `versioning.protocol_copy_max_bytes` are denied (`403`) by default | Copy cost and pre-upload timeout (>= 60 s) on large files; `allow_unversioned` policy trades protection for availability (audited `file.version.skipped`) |
| T33 | FTP/FTPS interrupted uploads are committed as complete (`status=1`), undetectable ([spike Q8](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)) | T, R | SFTPGo | M/M | Completions get `metadata.completeness="unverifiable"`; overwrites protected by the version copy; users advised to use SFTP or web for large files | A truncated file can look complete; accepted (FTP stream-mode limitation) |
| T34 | WebDAV denied GET returns HTTP `200` with headers and 0 body bytes ([spike Q4](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)) | I | SFTPGo | M/L | No data leaked; denial audited; clients may show an empty/truncated-file error; documented in user troubleshooting; reported upstream | Confusing client UX only |
| T35 | **Client master abuses team management** or tries to reach other clients: forged `user_id`/`project_id`, granting members more than the client holds, backdoor members, self-promotion (invariant I8) | E, I | authz, API | M/H | Every team-management action is checked in `authz` against the actor's `client_id` and the client's granted projects; other clients' IDs return 404 plus a `security.access.denied` event; member access = subset of the client's grants with profile <= the client's grant (ceiling), never above; master cannot change grants, folder rules, or create clients/projects; cannot remove or demote themselves without a transfer; all actions audited (`account.team.*`, `account.client.master.transferred`); suspending a member closes sessions and protocol connections (I7); one active master per client by partial unique index | A compromised master can add or remove members within their own client and see that team's activity. Bounded by the client ceiling; visible in the audit trail |
| T36 | **Single portal admin lockout or compromise** | D, E | auth, admin | L/H | Exactly one portal admin (partial unique index); non-delegable powers cannot be given to staff; master role transfer to a staff user is audited (`account.admin.master.transferred`) and requires step-up; lockout recovery by host-side `easyftp admin reset-master-password` (audited, `source=cli`); admin protocol access off by default; optional IP allowlist for the admin area; shorter admin session timeouts | Recovery needs host access (trusted by the threat model); no MFA in v1 (section 4.4), so a stolen admin password is the main risk |
| T27 | Hook-vs-audit ordering: operation succeeds when audit store is down | R | hooks | L/H | Auth and pre-* hooks fail closed if the audit write fails; kill switch closes all SFTPGo connections when the audit store is unhealthy | See section 5: post-only ops in flight |

## 4. Control catalogue

### 4.1 Authentication

| Control | Specification |
|---|---|
| Password hashing | argon2id, target ~64 MiB memory, 3 iterations, parallelism tuned to host cores; **benchmark in Phase 3** so a single verify is about 200-500 ms on the production host. Parameters stored per hash; rehash on login when parameters change. |
| Concurrency guard | Verification limited by a semaphore (memory bound: N x 64 MiB) so login floods cannot exhaust RAM. Requests over the limit get the throttle response. |
| Password policy | Length >= 12, no composition rules, maximum 128, any Unicode (NFKC normalised). Optional offline breached-password list (k-anonymity not needed, local file). No periodic rotation. |
| Invitations | By default the admin creates the user and the user sets the password through a single-use emailed link; the admin never sees a password. |
| Admin-set passwords | For installs without email (or users who cannot receive it), the admin may instead give a new account an `initial_password` at creation, or set the password of an existing user (`PUT /admin/users/{id}/password`, same capability as a reset: `users.manage` for client users, `staff.manage` for staff; never for portal admins or the caller). The password policy is enforced, the account is active at once (an invited user is activated and pending invitations are invalidated), no invitation is sent, and `account.user.created` / `account.user.password.set_by_admin` record the choice (metadata only, never the password). By default the user must choose a new password at the next web sign-in (`must_change_password`); this does not affect SFTP, FTPS or WebDAV logins. Setting a password rotates the `security_stamp`, ending web sessions and cached protocol logins. The admin knows the password until it is changed, so the must-change default should be kept unless the admin is trusted with that account. |
| Reset | Single-use, short expiry, rate limited. On completion: all sessions invalidated, SFTPGo user re-synced and connections closed, user notified by email. |
| Unknown user | Dummy argon2id verify with identical parameters (T8). |
| Lockout and throttle | One throttle shared by web and the external auth hook (T7). Delay grows with failures; temporary lock after a threshold; admin unlock; all failures audited with aggregation of unauthenticated noise. |
| Service accounts | None in v1. SFTPGo public keys and keyboard-interactive are disabled; scope is password only. |

### 4.2 Sessions

| Control | Specification |
|---|---|
| Cookie | `__Host-ef_session`, Secure, HttpOnly, SameSite=Lax, Path=/, no Domain. In `http` TLS mode (D6, section 4.14) the `__Host-` prefix and `Secure` flag are dropped (cookie `ef_session`); HttpOnly and SameSite=Lax are kept and CSRF protection is unchanged. |
| Token | 256-bit random, only the SHA-256 is stored. |
| Lifetime | Idle timeout (default 30 min for admins, 8 h for clients) and absolute timeout (default 12 h admins, 7 d clients); configurable. |
| Invalidation | `security_stamp` mismatch rejects the session on the next request; logout deletes server-side; suspension revokes all. |
| Step-up | Re-authentication required for: changing password, admin role/grant changes, staff or client-master transfer, enabling share links. |
| Sensitive responses | `Cache-Control: no-store` on API responses and authenticated pages. |

### 4.3 CSRF

Defence in depth: SameSite=Lax cookie, per-session CSRF token in a custom header on every non-GET request, strict `Origin` check (must equal `public_url`; missing Origin on non-GET is rejected), JSON content type required, no state change on GET or on the hook listener's behalf. tus uploads use the same header and Origin checks.

### 4.4 MFA and protocol credentials

**MFA is deferred in v1 (owner decision D3).** TOTP, recovery codes and app passwords are out of scope for the first release. This is an explicit deferral of the brief's "MFA support" item, not a silent drop. The **same username and password work on web, SFTP, FTPS and WebDAV**; there is no per-protocol credential and no `protocol_auth_mode` setting.

Because a stolen password therefore reaches files on every channel, v1 relies on compensating controls:

| Compensating control | Detail |
|---|---|
| Password policy | Length >= 12, offline breached/common-password list check (section 4.1) |
| Shared throttle | One throttle, progressive delays and temporary lockout across web and protocols (T7), plus the SFTPGo defender on the protocol ports |
| Portal-admin protocol access | **Off by default**; enabling it is audited |
| IP allowlists | Optional allowlist for the admin area and for protocol access |
| Notifications | Email to the user on password change and on login from a new IP (Phase 7) |
| Sessions | Idle and absolute timeouts (section 4.2), `security_stamp` invalidation |
| Error messages | Generic, uniform responses (T8) |

**Future path.** The design keeps room for MFA: a later migration adds `user_totp`, `user_recovery_codes`, `app_passwords`, `sessions.mfa_verified_at` and `users.protocol_auth_mode`, and the audit event types `auth.mfa.*` and `auth.app_password.*` are reserved in the catalogue as "(future)". When MFA arrives, protocols would need app passwords (WebDAV Basic auth cannot carry a TOTP prompt), which is why the schema reserves them together.

### 4.5 Authorisation

Authorisation is defined in [permissions](permissions.md); the security-relevant invariants are **I1-I8** (project resolution only through grants; path confinement; identifiers never grant access with 404-not-403; protocol view equals web view; client isolation of audit data; share links never widen access; immediate suspension; client-master management confined to the same client and its granted projects). Security-specific rules:

- A single `authz` package decides; handlers never compare roles inline.
- Folder rules only narrow. Effective permissions = profile permissions minus denies.
- Every hook call re-derives authz from the database, never from SFTPGo's cached user definition.
- Denied attempts produce `security.access.denied` with subject, resource reference and channel, rate-limited per subject to avoid log flooding.

### 4.6 Input and path validation

One implementation (`internal/pathx`) used by web, tus, hooks and tests. A name segment is rejected, not silently repaired, if any of:

| Rule | Detail |
|---|---|
| Empty, `.`, `..` | Rejected as a segment; paths are lists of segments, never `..`-resolved strings |
| NUL, C0/C1 controls, DEL | Rejected |
| `/` inside segment; `\` anywhere | Rejected (backslash is a separator on Windows clients) |
| Bidi controls (U+202A-202E, U+2066-2069), zero-width and format characters (Cf), line/paragraph separators | Rejected |
| Not valid UTF-8, not NFC | Normalised to NFC if valid; invalid UTF-8 rejected |
| Windows reserved names | `CON PRN AUX NUL COM1-9 LPT1-9` with or without extension, case-insensitive |
| Trailing dot or space; leading space | Rejected |
| Characters `< > : " \| ? *` | Rejected (portable names for Windows users) |
| Length | Segment <= 255 bytes, full path <= 1024 bytes (limits to be tuned); depth limit (e.g. 32) |
| Case/normalisation collisions | Compared by case-folded NFC key within a directory; collision rejected |
| Reserved names | `.easyftp*`, `.sftpgo*`, temp-upload suffixes |
| Symlinks, devices, FIFOs | Never created; ignored and flagged by the reconciler |

Other inputs: OpenAPI-validated request bodies (unknown fields rejected), maximum body sizes per route, strict parsing of pagination and sort fields (allowlists), SQL only through sqlc (no string-built queries), IDs parsed as UUIDs before use. Native Go fuzzing covers the path validator (section 6).

### 4.7 File serving

| Control | Rule |
|---|---|
| Disposition | `Content-Disposition: attachment` for anything not on the inline allowlist (images raster formats, PDF, plain text). Filename encoded per RFC 5987/6266. |
| Never inline | HTML, XHTML, SVG, XML, JS, and anything whose sniffed type disagrees with its extension. |
| Headers on every user-content response | `X-Content-Type-Options: nosniff`, `Content-Security-Policy: sandbox; default-src 'none'; style-src 'unsafe-inline'` (where an inline preview needs it), `Cross-Origin-Resource-Policy: same-origin`, `Cache-Control: private, no-store` (previews may be cached per user with `private`). |
| Content type | Chosen from our allowlist by extension; magic-byte sniffing is used **only to decide preview eligibility**, never to widen what is served inline. |
| Direct access | Files are never served by Caddy from disk; `/data` is not mounted in `web`. Every download is an authorised app request counted by the transfer state machine. |
| Range requests | Supported via `http.ServeContent`; authorisation checked per request. |
| SVG | Stored as-is; previews are sanitised (allowlist) then rasterised with resvg; the original is download-only. |

### 4.8 HTTP security headers and CSP

Set by Caddy for all routes and by the app for API responses:

| Header | Value |
|---|---|
| `Content-Security-Policy` (SPA) | `default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' blob: data:; font-src 'self'; connect-src 'self'; worker-src 'self' blob:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'; object-src 'none'` (no `unsafe-inline` for scripts; pdf.js worker via same-origin file; tune in Phase 3) |
| `Strict-Transport-Security` | `max-age=63072000; includeSubDomains` (preload optional, operator choice) |
| `X-Content-Type-Options` | `nosniff` |
| `X-Frame-Options` | `DENY` |
| `Referrer-Policy` | `no-referrer` (share pages: `no-referrer` so tokens in paths never leak) |
| `Permissions-Policy` | camera, microphone, geolocation, payment disabled |
| `Cross-Origin-Opener-Policy` | `same-origin` |
| `Server` / version | Removed |

### 4.9 Rate limiting

| Scope | Limit (starting values) |
|---|---|
| Login and auth hook | Per username and per IP; shared (T7) |
| Password reset / invite / share OTP email | Per account, per IP, per recipient; global email cap |
| Share link access and share password attempts | Per token and per IP |
| API general | Per session and per IP token bucket, stricter for expensive endpoints (zip, search, audit export) |
| Uploads | Concurrent uploads per user, bytes per day optional |
| Protocol connections | SFTPGo per-IP connection limits, `max_total_connections`, defender thresholds |

Rate-limit state lives in Postgres or memory with a documented single-instance assumption (one app container). Behind Caddy, the client IP is taken only from the trusted proxy header; the app trusts `X-Forwarded-For` solely from the Caddy address. Unauthenticated noise is aggregated into periodic audit summary events instead of one event per request.

### 4.10 Upload validation

- Authorisation, quota, free-space threshold and name validation run in tus `pre-create` (and SFTPGo `pre-upload`) before bytes arrive; the audit `started` record is written fail-closed.
- Limits: max file size (global, per project override), max upload length declared and enforced on received bytes, max concurrent uploads.
- Optional per-deployment extension **deny** list (for example `.exe .bat .js .msi`, off by default since CAD/engineering formats are broad) or **allow** list per project.
- Magic-byte sniffing only decides whether a preview is attempted; mismatch flags the file in the UI and audit but does not block.
- Uploads land in staging, are renamed atomically into place only after validation; abandoned staging is purged.

### 4.11 Antivirus

ClamAV via clamd over the backend network, optional compose profile. Worker scans after upload finish; verdict stored on the file version. Infected: moved to `quarantine/<uuid>` (not deleted), hidden from clients, admins notified, audit event. Default when ClamAV is enabled: `scan_mode=hold_until_scanned` (owner decision D9): the file is not downloadable and not shareable until clean. `scan_mode=async` (file available while queued, marked "not scanned yet") is an admin opt-out, recorded in the audit log. Signature freshness is monitored and surfaced on the admin health page. Files over the clamd size limit are marked `unscanned` explicitly, never `clean`.

### 4.12 Sharing

Policy: **enabled by default for all clients**: a client user whose effective permissions include download and whose profile grants `share` may create links in any of their projects without per-project enablement. Admins keep a kill switch, globally and per project (and per client). Company staff can always share. A share is re-validated on every access (I6, T16).

| Kind | Behaviour |
|---|---|
| Download link (file) | Read one file; no listing |
| Folder link | Browse and download within one folder subtree; no navigation above it |
| Upload-request link | Write-only drop box; **cannot list or read** anything, including existing names; names collide-renamed so existence is not revealed |

| Option | Specification |
|---|---|
| Token | 256-bit random, URL-safe, SHA-256 stored; shown once |
| Password | Optional, argon2id, attempt-limited; mandatory option per policy |
| Email OTP | Optional: recipient enters an emailed one-time code (bound to the link and the recipient address, short expiry) |
| Expiry | Required by default (maximum configurable, e.g. 30 days) |
| Download cap | Optional maximum count, enforced atomically in the DB |
| Revocation | Creator or admin; immediate; also automatic on suspension, grant removal, project archive |
| Audit | Every access, denial and password failure audited with the link ID (not the token) |
| Page headers | `Referrer-Policy: no-referrer`, `noindex`, same CSP as the app, files served per section 4.7 |

### 4.13 Secrets management

- Generated by `easyftp init` with 32 random bytes where applicable; stored as files in `/srv/easyftp/config` (0600 or 0640 with a dedicated group), passed as `*_FILE`; never in images, compose files, or environment dumps.
- Distinct secrets: Postgres roles (app, worker, sftpgo, owner), hook shared secret, SFTPGo admin credential, session/CSRF key, audit signing key (Ed25519; only the sealer in the worker reads it; public key published for verification and external anchors).
- Rotation procedures documented per secret; hook secret and DB passwords rotate without data migration; the encryption key supports key IDs for re-encryption.
- The `migrate` container is the only user of owner DB credentials.

### 4.14 Transport security

TLS 1.2 minimum (1.3 preferred) with Caddy defaults (modern cipher suites); OCSP stapling where available; HSTS. SFTP uses SFTPGo's default modern algorithms with legacy KEX/ciphers disabled (*list to be fixed in Phase 3*); host keys generated once and persisted. FTPS: explicit TLS with `tls_mode=1` (required on control and data), certificate shared with Caddy via the config directory, passive range limited and `force_passive_ip` set. Internal traffic (backend, db networks) is unencrypted by default on an isolated Docker network; optional Postgres TLS is a hardening item. Plain FTP is off by default.

**TLS modes (D6).** `EASYFTP_TLS_MODE` is `acme` (default, public hostname, 80/443), `selfsigned` (IP or hostname, Caddy `tls internal`, users accept or trust the certificate; recommended for IP deployments), `http` (no TLS), or `external` (behind an existing TLS-terminating proxy). `EASYFTP_PUBLIC_URL` is the canonical base for links and instructions. Switching modes later is supported (`easyftp apply`).

**`http` mode controls.** It requires a second explicit flag, `EASYFTP_ALLOW_INSECURE_HTTP=true`; without it startup refuses. Credentials (web and WebDAV Basic auth), session cookies and file contents are cleartext, so it is acceptable only on a trusted LAN or VPN. HSTS is disabled; the session cookie is `ef_session` without `__Host-` or `Secure`, keeping HttpOnly and SameSite=Lax; CSRF protection is unchanged. A persistent warning banner shows in the admin area and a notice on the dashboard security panel. The audit log records `security.insecure_transport` at startup and daily while active, and the mode change is audited as `admin.settings.changed` (section protocols/security; requires the non-delegable `protocols.manage`). SFTP is unaffected (SSH) and is the recommended protocol in this mode. FTPS in IP, `http` and `selfsigned` modes uses a self-signed certificate generated by `easyftp init` (clients prompt to accept); plain FTP stays off (D4).

### 4.15 Logging hygiene

- Structured slog with a redaction handler; request logs record method, route template (not full path with tokens), status, duration, user ID, request ID.
- Never logged: passwords, session/CSRF/share tokens, reset tokens, `Authorization` headers, file contents.
- SFTPGo logs in JSON to `/srv/easyftp/logs/sftpgo` are ingested then rotated; debug level is off in production.
- Audit events are the system of record; application logs are not evidence and are rotated and size-capped.
- User-supplied values written to logs are escaped (no log injection through newlines in filenames).

### 4.16 Dependency and image hygiene

Images pinned by digest and rebuilt on a schedule; Go binary built in CI with `-trimpath`, distroless/static runtime, non-root user, read-only root FS, dropped capabilities, `no-new-privileges`; `govulncheck` and `npm audit` gate CI; SBOM and signed images per release; renovate-style update PRs reviewed; security advisories for SFTPGo, Caddy, ClamAV, Go and Postgres monitored with a documented patch SLA (*proposed: critical within 7 days*).

## 5. Residual risks and explicit limitations

| Limitation | Detail | Mitigation / acceptance |
|---|---|---|
| Root or host compromise | Root can read all files and secrets and tamper with containers. With DB superuser, they can rewrite audit events that are **not yet sealed or externally anchored**, and, if the signing key is on the same host, can re-sign a forged chain. | Frequent sealing and checkpoints; external anchoring (e.g. remote syslog, object-lock bucket, or email of checkpoint hashes) bounds the window to the unanchored tail; `audit verify` against anchors off-host. Not defendable against a fully compromised host. |
| No MFA in v1 | MFA is deferred by owner decision (D3). A stolen or guessed password gives access on web and on SFTP/FTPS/WebDAV alike. | Compensating controls (section 4.4): password policy and breached-list check, shared throttle and defender, portal-admin protocol access off by default, IP allowlists, new-IP and password-change notifications, session timeouts. MFA and app passwords are a planned later migration. |
| Cleartext transport in `http` mode | Owner decision D6 allows plain HTTP on a bare IP. Web and WebDAV credentials, session cookies and file contents can be read or altered by anyone on the network path (T37). | Trusted LAN or VPN only; explicit opt-in flag, banner, audit events; prefer `selfsigned` or SFTP. Accepted by the operator who enables it. |
| Single portal admin | One account holds all non-delegable powers; its loss or compromise is high impact (T36). | Strong password and optional IP allowlist; ownership transfer; host-side `easyftp admin reset-master-password` (audited, `source=cli`); admin protocol access off by default. |
| Post-only SFTPGo operations | SFTPGo has no pre-rename, pre-mkdir, pre-copy hooks. If the audit store fails mid-session, these can still happen before the kill switch closes the connection; they are logged afterwards by the SFTPGo JSON log reconciler. | Kill switch closes all connections on audit failure; connections are short-lived enough; reconciler flags gaps with `source=reconciler`. Accepted. |
| WebDAV per-request cached auth | Without `external_auth_cache_time` the hook runs on every WebDAV request ([spike Q1](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)). With `external_auth_cache_time=300` a revoked user could validate locally for up to 300 s if the DELETE could not be delivered. | Immediate revocation by DELETE user (verified); 300 s fallback bound; pre-* hooks; Caddy limits `/dav` methods. |
| SFTPGo-side password hash | bcrypt of the last accepted password lives in the `sftpgo` DB (T30). | DB isolation, DELETE on change/suspend, cache bound; Phase 3 test of random-password return. |
| Hook authentication | No auth header by default (T29); contract relies on network isolation until `http.headers` is verified. | Phase 3 verification; contract test that auth never answers 200-empty (T28). |
| Protocol overwrite and FTP completeness | Interrupted SFTP/WebDAV overwrite loses the original unless the pre-upload copy exists; interrupted FTP uploads look complete (T32, T33). | Reflink/copy versioning and reconciler restore; `completeness="unverifiable"`; recommend SFTP/web for large files. |
| Failed `upload` hook deletes the target | Audit-store failure on the `upload` hook ends with the file deleted after 3 retries (fail closed, [spike Q4](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)); other post-hooks have no effect on failure. | `503` only for audit failure; version copy lets the reconciler restore the previous content. |
| SFTPGo shared UID | SFTPGo can read/write all projects and can create hardlinks across projects if compromised. | Accepted (T12); detection through reconciler and drift alerts. |
| FTP inherent issues | Separate data channel, passive port range exposure, clients that fall back to plaintext, NAT/ALG interference, weak server-side verification of data-connection ownership. | FTPS required, plain FTP off, port range small; FTP is the least-recommended protocol and is off by default per client. |
| Filename rendering | Unicode confusables cannot be fully eliminated (homoglyphs). | Reject bidi/control; display escaped; flag mixed-script names for admin review (optional). |
| Antivirus coverage | ClamAV is signature-based. | Best effort, documented to users and the operator. |
| Single-instance assumption | Rate limiting and lockouts are per app instance. | Single app instance supported in v1. |
| Email | Reset and share-OTP security equals mailbox security; with no MFA in v1 a mailbox compromise can take over an account. | Short expiry; single-use tokens; notification on change; MFA is a future addition. |

## 6. Security testing plan

Mandatory tests map to the threat register and run in CI (integration tests start the full compose stack).

| Mandatory test | Threats | Method |
|---|---|---|
| Path traversal | T2, T3 | Go integration tests send `../`, encoded variants, absolute paths, symlinks planted in staging, over-long and NUL names to web, tus and SFTP/FTP/WebDAV; native Go **fuzzing** of `pathx` (seed corpus from the rules in section 4.6) asserting no output escapes the root or violates the rule set |
| Unauthorised API access | T1, T14 | Table-driven test over every OpenAPI operation: unauthenticated, wrong-role, wrong-client user must get 401/404 (never 403 with detail, never data); the table is generated from the contract so new endpoints fail CI until covered |
| Session expiry and invalidation | T6, T26 | Idle and absolute timeout with a fake clock; `security_stamp` bump after password reset; logout; concurrent sessions revoke |
| Suspension across protocols | T11, I7 | Suspend user/client while live SFTP, FTPS and WebDAV sessions are open: assert connections closed, new logins fail, share links dead, within the stated bound. Real protocol clients (Go `pkg/sftp`, `jlaffaye/ftp`, `x/net/webdav` client) against SFTPGo |
| Malicious filenames | T3, T4 | Corpus (RTL override, NUL, `CON`, trailing dot, 300-char names, confusables, `<script>` names) through every entry channel; assert rejected or safely stored, UI escaped (Playwright), download headers correct |
| Unauthorised share links | T15, T16 | Guessed/expired/revoked tokens; creator suspended or loses `share` permission; upload-request link cannot list or read; download cap race; password brute force throttled |
| Direct file access | T1, T2 | Assert `/data` is not reachable via Caddy; no URL maps to storage paths; fetching another project's file ID returns 404 |
| Privilege escalation | T14 | Property tests: effective permissions always subset of profile; folder rules never add; client cannot create grants or shares when disabled; staff capability boundaries |
| Client-master confinement (I8) | T35 | A client master targeting another client's user or project IDs (invite, edit, suspend, reset, set access, view activity) gets 404 and a `security.access.denied` event; member access never exceeds the client's grant or profile; the master cannot change grants or folder rules, demote or remove themselves without transferring, or see other clients' activity or IP/user-agent; team-activity view limited to the client's projects |
| Single portal admin | T36 | Second active portal admin rejected by the unique index; non-delegable capabilities refused for staff; master transfer is audited and invalidates sessions; `reset-master-password` CLI works with the app down, is audited with `source=cli` and needs host access |
| Hook spoofing and fail-closed | T13, T27 | Calls to hook listener without/with wrong secret; unreachable from edge network; audit DB made unhealthy: assert auth denied and connections closed |
| Brute force and enumeration | T7, T8 | Shared throttle across web and SFTP; timing comparison unknown vs known user (statistical threshold); uniform responses |
| Active content | T4, T24 | Playwright: upload HTML/SVG, verify no script execution, headers (`sandbox`, `nosniff`, `attachment`), CSP violations absent, framing refused |
| Log hygiene | T21 | Canary secrets in requests; grep all logs and audit rows |

Additional tooling: **OWASP ZAP baseline scan** on every release candidate against a seeded staging stack (authenticated scan with a client session as a stretch goal); `govulncheck`, `npm audit`, container image scan (Trivy or Grype), `gosec` and `staticcheck` in CI; `testssl.sh` for TLS and FTPS; periodic `audit verify` and restore drills; an external penetration test before first production use with real client data is recommended (*not yet planned*).
