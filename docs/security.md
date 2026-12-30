# Security

This document describes the security model of EasyFTP 1.0.0 for IT staff and security reviewers who are deciding whether to run it. It covers what the product enforces, what it leaves to you, and where its limits are. Statements here were checked against the code in this repository; where the design notes in `dev/architecture/` differ, the code is what is described.

Contents:

- [Overview](#overview)
- [Authentication](#authentication)
- [Authorization](#authorization)
- [File protocols](#file-protocols)
- [Audit log](#audit-log)
- [Malware scanning](#malware-scanning)
- [Data at rest and in transit](#data-at-rest-and-in-transit)
- [Secrets handling](#secrets-handling)
- [Container hardening](#container-hardening)
- [Web security headers](#web-security-headers)
- [The Windows app](#the-windows-app)
- [Dependencies and supply chain](#dependencies-and-supply-chain)
- [Hardening checklist](#hardening-checklist)
- [Limitations](#limitations)
- [Reporting vulnerabilities](#reporting-vulnerabilities)

## Overview

EasyFTP is a self-hosted file-sharing portal for one company and its clients. The two properties the design puts first are strict isolation between clients and a tamper-evident record of every file operation on every channel.

The main building blocks are:

| Component | Role | Reachable from outside |
|---|---|---|
| Caddy (`web` service) | TLS termination, static web app, routes `/api`, `/uploads`, `/dav` | Yes: ports 80 and 443 |
| `app` (Go) | API, tus uploads, SFTPGo hook listener | No: only through Caddy (`/api`, `/uploads`) |
| `worker` (Go) | Audit sealing, checkpoints, verification, archival, scanning, background jobs | No |
| SFTPGo 2.7.6 | SFTP, FTPS and WebDAV | SFTP and FTPS ports published; WebDAV only through Caddy at `/dav` |
| PostgreSQL 18 | Application, audit and SFTPGo databases | No (internal network) |
| ClamAV (optional) | Malware scanning | No |

Security-relevant design decisions:

- One authorization function (`internal/authz`) decides every file permission. The web API, the SFTPGo hooks and share links all call it. Anything malformed fails closed.
- Web, SFTP, FTPS and WebDAV share one set of credentials, one login throttle and one audit log. There is no protocol path that skips them.
- "You may not access this" and "this does not exist" both answer 404. Holding an identifier (file, project, share, upload ID) never grants access.
- The audit log is append-only in the database, hash-chained and signed. If it cannot be written, file operations stop rather than going unrecorded.
- The files themselves are stored unencrypted on the host disk (see [Data at rest](#data-at-rest-and-in-transit)). The host and anyone with root on it are inside the trust boundary.

There is no multi-factor authentication and no single sign-on in 1.0. API tokens do not exist (see [api.md](api.md)).

## Authentication

### Passwords

| Item | Value |
|---|---|
| Algorithm | argon2id |
| Parameters | 64 MiB memory, 3 iterations, parallelism up to 4 (tuned to the host's CPU count), 16-byte random salt, 32-byte key |
| Stored format | PHC string (`$argon2id$v=19$m=65536,t=3,p=...$salt$hash`); hashes are upgraded on the next successful login if the parameters change |
| Concurrency limit | A fixed number of hashes may run at once (default 4) so a login burst cannot exhaust memory; excess requests are refused as busy |
| Unknown users | Every login runs one argon2id verification, against a dummy hash if the user does not exist, so timing does not reveal valid usernames. The error is the same for an unknown user, a wrong password, and suspended or not-yet-activated accounts (`invalid_credentials`) |

Password policy:

- 12 to 128 characters (Unicode, NFKC-normalised); an administrator can raise the minimum, up to 128, in Settings.
- No composition rules (no "must contain a digit" requirement).
- Rejected if it is in the embedded list of 10,000 common passwords (case-insensitive, also after stripping trailing digits and symbols, so `password123!` is refused), or if it contains the username (3 or more characters) or the local part of the email address.
- The only password check beyond length and username is the offline common-password list above; nothing is sent to an external breach service. The `breached_password_check` field in the settings API is reserved and has no effect.
- One exception: a **new** first administrator on an install with `EASYFTP_TLS_MODE=http` and `EASYFTP_ALLOW_INSECURE_HTTP=true` may use a weak password. This is for LAN test boxes, produces a warning and a `security.weak_password_bootstrap` audit event, and never applies to resets.

Invitation links are valid for 72 hours, password-reset links for 1 hour, and email-verification links for 24 hours. Tokens are single use. Admins and client masters never see or set another user's password unless they use the explicit "initial password" option, which is meant for installs without email and forces a change at first web sign-in.

### Login throttling and lockout

One throttle covers web login, step-up re-authentication, SFTP, FTPS and WebDAV. Failures are counted in PostgreSQL (so they survive restarts) in three scopes, over a 15-minute look-back window:

| Scope | Free failures | Then | Locks at | Lock duration |
|---|---|---|---|---|
| Username and IP together | 3 | Delay doubling from 1 s up to 60 s | 10 failures | 15 minutes |
| Username (any IP) | 10 | Delay up to 30 s | 50 failures | 15 minutes |
| IP (any username) | 20 | Delay up to 60 s | 60 failures | 15 minutes |

The username-only scope is deliberately soft, so an attacker cannot easily lock a real user out from elsewhere; the strict limit is on the (username, IP) pair. The lockout threshold, duration and window are adjustable in Settings (Security). A locked login answers 429 with `Retry-After`. An administrator can unlock an account. A correct password on a channel the user is not allowed to use is refused generically and is not counted against the throttle.

The client IP comes from the TCP peer, or from `X-Forwarded-For` only when the peer is in `EASYFTP_TRUSTED_PROXIES` (the right-most untrusted hop is used). In `external` mode set that variable correctly, or the throttle and the audit log will see the proxy's address.

Other endpoints have in-memory per-process rate limits: public password-reset requests, share-link unlock attempts (20 per 10 minutes per link and IP), email-code requests and verification, audit export (5 per minute per user), the SMTP test mail, and team-member invitations and resets. Share links also lock after 5 wrong passwords in 15 minutes.

Optional IP allow-lists can restrict the admin area and the file protocols (Settings, Security). By default people are emailed when they sign in from a new address (Settings, **Passwords and sign-in**, **Email people when they sign in from a new address**). Users cannot turn this off for themselves; only an administrator can.

### Sessions

| Item | Value |
|---|---|
| Credential | Opaque 256-bit random token in a cookie. Only its SHA-256 hash is stored in the database |
| Cookie name | `__Host-ef_session` over HTTPS; `ef_session` in `http` mode (the `__Host-` prefix requires `Secure`) |
| Cookie flags | `HttpOnly`, `SameSite=Lax`, `Path=/`, no `Domain`; `Secure` in every mode except `http` |
| Idle timeout (defaults) | Portal admin and company staff 30 minutes; client users 8 hours |
| Absolute timeout (defaults) | Portal admin and company staff 12 hours; client users 14 days |
| Configurable | Settings, Security and sessions: staff idle 5 to 1440 minutes, staff absolute 1 to 168 hours, client idle 1 to 168 hours, client absolute 1 to 90 days |
| Idle sliding | Any authenticated request extends the idle expiry (writes are throttled to once a minute); the absolute expiry is fixed from sign-in |
| Rotation | A new token is issued at every sign-in. Password change revokes the user's other web sessions; a password reset revokes all of them |
| Revocation | Sessions are checked against the user's status and a per-user security stamp on every request. Suspending or deactivating a user or client revokes sessions immediately; admins can end sessions from the dashboard |

Idle and absolute timeouts are enforced on the server. Closing the browser does not end the session; the cookie is a persistent cookie that expires with the absolute timeout.

### Step-up re-authentication

Sensitive actions require the user to have re-entered their password in the last 5 minutes (`POST /auth/reauth`), otherwise the API answers 403 `reauth_required`. Operations that take a `password` field in the request body (ownership and client-master transfer, project purge, password change) verify it inline instead. Step-up applies to:

- ownership transfer and client-master replacement or transfer;
- changing, suspending, deactivating or deleting users and staff (as marked in the API spec);
- staff role creation, change and deletion;
- project deletion, purge, and grant and folder-rule changes;
- client deletion;
- releasing or deleting quarantined files;
- changing the protocol, transport, security, session and audit settings sections, IP rules, and deactivating the audit kill switch.

Failed re-authentication counts toward lockout. The step-up window is held in server memory, so a restart of the `app` container requires a fresh re-authentication.

### CSRF and Origin checks

Browsers are protected in three layers:

1. `SameSite=Lax` on the session cookie.
2. A strict `Origin` check on every non-GET/HEAD/OPTIONS request, signed in or not: the `Origin` header must equal the portal's public origin (`scheme://host[:port]` of the configured public URL). A missing `Origin` is rejected. Failure is 403 `origin_invalid`.
3. An `X-CSRF-Token` header on every state-changing request made with a session. The token is an HMAC-SHA256 of the session ID and a per-session secret under `csrf_key`, compared in constant time. Failure is 403 `csrf_invalid`. Public operations (login, password forgot and reset, invitation accept, public share POSTs) skip the token but keep the `Origin` check.

State-changing requests must also be `application/json` (multipart only for branding assets). The tus upload endpoint applies the same session, Origin and CSRF rules.

## Authorization

### Deny by default

Access is a set of explicit grants evaluated by one pure function. Nothing is allowed unless a rule allows it, and unrecognised profiles, permission names, folder-rule paths or roles remove access rather than add it. Every API operation declares the capability or permission it needs; a guard withholds the response (HTTP 500 `authz_not_enforced`) if a handler returns without having made an authorization decision, so a new route cannot accidentally be open.

There are three kinds of user: the portal administrator, company staff, and client users (a client has one master and any number of members).

**Company capabilities** (held by the portal admin, and by staff through roles): `clients.view`, `clients.manage`, `users.manage`, `projects.view_all`, `projects.manage`, `projects.grants.manage`, `files.access_all`, `shares.manage_all`, `audit.view`, `audit.export`, `audit.verify`, `settings.manage`, `branding.manage`, plus the administrator-level `staff.manage`, `security.manage`, `protocols.manage`, `audit.settings` and `ownership.transfer`. Capabilities such as `ownership.transfer` cannot be delegated to staff roles. Without a capability, `/admin/*` routes answer 404.

**Client-master capabilities** (`team.invite`, `team.manage`, `team.access`, `team.activity`, `team.transfer_master`, `team.projects.create`) let a client manage its own team. Every team operation derives the client from the caller's session, never from the request.

### Client isolation

- A non-privileged user reaches a project only through an active, company-issued grant: to their client (the ceiling), narrowed for team members by per-member access, or directly to the user.
- Member access is intersected with the client ceiling when it is evaluated, not when it is saved. Narrowing or revoking the client's grant shrinks every member's access immediately.
- Every file path is resolved inside exactly one project root; names are validated (no `..`, absolute paths, NUL, backslashes, control characters or Windows-reserved names) and symlinks are refused.
- Clients never see another client's audit data. The client activity feeds apply a fixed filter (members see their own actions, masters see their own client's users, only for granted projects) and omit IP addresses and user agents. There is no client access to the admin audit API.
- Suspending a user or client takes effect on every channel at once: web sessions are revoked, the SFTPGo account is deleted and live protocol connections are closed, and share links created by those users stop working.

### Projects, grants and folder rules

A grant carries a profile that expands to a set of permissions:

| Profile | Permissions |
|---|---|
| `full` (client default) | list, download, upload, overwrite, create folders, rename, delete, copy |
| `contributor` | `full` without delete |
| `read_only` | list, download |
| `upload_only` | upload, create folders (no list, no download) |
| `custom` | an explicit subset |

Grants can expire and can be revoked. Sharing (`share`) is derived: it exists only when the effective permissions include download, the grant allows sharing, and both the project and global sharing switches are on. Folder rules attach to a path and can only remove permissions below it for an audience (all clients, all non-admins, or one principal); they are compiled into SFTPGo per-directory permissions as well as enforced by the web API. Archived projects are read-only (or hidden, per project setting). Holders of `files.access_all` bypass folder rules but not the sharing switches. Deleted projects are inaccessible to everyone.

Use `GET /admin/projects/{id}/effective-access` (or the "check access" screen in the admin area) to see why a user has or lacks a permission.

### Share links

| Item | Behaviour |
|---|---|
| Token | 256 bits from the system random source, URL-safe. Only the SHA-256 hash is stored; the full URL is shown once at creation |
| Binding | A link is bound to one folder or file in one project. Download links and upload-request links (folders only) are separate kinds. An upload-request link can neither list nor read anything |
| Access check | Every access re-validates the link (not revoked, not expired), the project, and the creator's current permissions. If the creator loses access or sharing, the link stops working |
| Expiry | Optional by default; an administrator can require one. Maximum expiry is capped by the sharing policy (default 90 days, adjustable up to 3650) |
| Password | Optional; an administrator can require one. Stored as an argon2id hash. 5 wrong attempts in 15 minutes lock the link |
| Email code | Optional one-time code sent to an email address (optionally restricted to allowed domains); needs email to be configured |
| Limits | Optional maximum number of downloads, and a maximum upload size for upload-request links |
| Revocation | By the creator or an administrator; revoking is immediate. Unknown, expired, revoked and out-of-scope tokens all answer 404 |

Anyone holding a link without a password or email code can use it. Treat links like passwords.

### PDF signing links

A user with download and share rights on a PDF, and upload rights on its folder, can email one person a link to sign it. This is a simple electronic signature: the record is the signer's typed or drawn mark, the address the link was sent to, the time and the IP address, printed on the signed copy and written to the audit log. No cryptographic (PAdES) signature or identity check is applied, and stamping invalidates any digital signature the PDF already carried.

| Property | Behaviour |
|---|---|
| Token | 256 random bits; only its SHA-256 hash is stored. The link signs once |
| Content | The signer sees and signs exactly the bytes that were sent, pinned by SHA-256, even if the file changes afterwards |
| Access check | Every call re-validates expiry and status, the file, the scan gate and the creator's current permissions and sharing switches, and is refused while the audit kill switch is tripped |
| Audit | Every download of the document through the link is recorded (`file.previewed`, anonymous signer) before any byte is sent; if it cannot be recorded, nothing is sent |
| Password policy | A signing link has no password. While the sharing policy requires passwords on links, new signature requests are refused (`signing_not_allowed`). Requests already sent stay open until they expire or are canceled |
| Visibility | Requests (recipient, message, signer details, decline reason) are listed to the sender, administrators and the master of the project's client only |
| Stamp integrity | The original page content is isolated in a form XObject, so it cannot hide or move the signature. Annotations already on the page are kept and are drawn above it |
| Expiry | 14 days by default, at most 90 (or the sharing policy maximum if lower) |
| Limits | Rate limited per address; drawn images at most 512 KiB and 4000x2000 pixels; PDFs at most 40 MB and 48 MiB per decompressed stream or page; password-protected PDFs are refused; one PDF is processed at a time |
| Signed copy | A new file `name (signed).pdf` beside the original, through the normal ingest pipeline (quota, disk floor, virus scan) |

### Email Encrypted

A user with download and share rights on a file (up to 2 GiB) can send it to one address as ciphertext. The server encrypts the current content with a new random AES-256-GCM key, keeps only the ciphertext (`DATA_ROOT/encrypted/<id>`), and emails `https://<host>/enc/<id>#k=<key>`. The key is in the URL fragment, which browsers do not send to servers; the recipient's browser decrypts. A separate 8-character one-time code, shown once to the sender to pass on by phone or text, releases the ciphertext.

| Stored for a send | Not stored |
|---|---|
| Ciphertext (file name and type encrypted inside it), argon2id hash of the code, recipient address, message (in clear), sizes, SHA-256 of the plaintext, dates and counters | The AES key, the code. Neither is written to the database, the email outbox, logs or the audit log |

| Property | Behaviour |
|---|---|
| Key | 256 random bits, one per send, in memory only while the file is encrypted and the email is sent. The email is sent directly, not through the outbox, so the link is never queued on disk. The sender always gets the link and the code, once, in the response to the send |
| Code | 40 random bits, hashed with argon2id (the password parameters). 5 wrong codes lock the send for 15 minutes; also limited per address and server-wide. It is not the key and decrypts nothing |
| Chunks | 1 MiB, each authenticated with its position and the file size, so reordering and truncation are detected. Format: `internal/encshare/format.go` |
| Access check | Every call re-checks expiry, revocation, opens left, the file, the scan gate and the creator's current permissions and sharing switches, and is refused while the audit kill switch is tripped. Deleting the file closes the link; changing it does not change what was sent. Scan results are kept for current content only, so where unscanned files are held (hold-until-scanned), replacing the file's content also closes the link |
| Limits | 7 days by default, at most 30 (or the sharing policy maximum); 5 opens by default, at most 100. One sender holds at most 100 live sends and 20 GiB of ciphertext. A download counts as an open when it starts. The sharing policy's password requirement is met by the code |
| Removal | Revoking deletes the ciphertext at once; expired and used-up ones are deleted by an hourly worker job |
| Audit | `file.encrypted_share.requested`, `.opened` (recorded before any byte is sent), `.failed`, `.revoked` |

What this protects against, and what it does not:

- **Someone who gets only the email** (forwarded, or a mailbox read later) has the key but not the code, and cannot download. **Someone who overhears only the code** has no link. Emailing the code too (`email_code`) gives up this separation against anyone who reads that mailbox.
- **A copy of the database or of `encrypted/`** does not reveal the content of that ciphertext. It does not protect the file itself: the original stays unencrypted under `DATA_ROOT` (see [At rest](#at-rest)), so this is not protection from whoever controls the server.
- **The server is trusted.** It sees the plaintext, creates the key, sends the email and serves the page that decrypts. A compromised server could capture keys of new sends or serve a page that leaks them. This is not end-to-end encryption.
- **Someone who gets only the link** cannot download, but can lock the send by entering wrong codes (15 minutes each time). This is inherent in a public code prompt; revoke and send again.
- **The recipient's browser and computer** keep the link, and so the key, in the address bar and history. Anyone who can read them has the key and still needs the code.
- **The mail servers** carrying the message see the link, and so the key, but not the code.
- **HTTPS is required.** Browsers offer Web Crypto only on HTTPS (or localhost), and over plain HTTP the code and the page would be exposed anyway.

## File protocols

SFTP, FTPS and WebDAV are served by SFTPGo 2.7.6, but SFTPGo is not the authority: it calls back into EasyFTP.

- **External authentication.** SFTPGo is configured with an external auth hook (`:8081/auth`). EasyFTP verifies the password with the same argon2id hasher and the same throttle as the web, checks the user's status and allowed protocols, and returns a user definition computed from `internal/authz`: virtual folders for the granted projects with per-directory permissions. SFTPGo never stores a password hash for these users. The hook rejects every login while the audit kill switch is tripped.
- **Per-operation hooks.** `pre-upload`, `pre-download` and `pre-delete` re-evaluate permissions on each operation, so a stale user definition cannot widen access. Upload, download, delete, rename, mkdir, rmdir and copy are reported synchronously and recorded in the same audit chain as web actions. Uploads over protocols obey the same free-disk floor, extension rules and quotas as the web, and enter the same malware scan queue.
- **Hook authentication.** Hook calls carry a shared secret in `X-EasyFTP-Hook-Secret`, compared in constant time. The hook listener (`app:8081`) is on the internal network and is never routed by Caddy.
- **Per-user and per-client protocol switches.** Each user has an allowed-protocol set (`sftp`, `ftps`, `ftp`, `webdav`), bounded by the globally enabled protocols and by what the client has. Defaults: SFTP, explicit FTPS and WebDAV are enabled globally; plain FTP is off. Administrators and staff are not given protocol access unless it is enabled for them explicitly. Client masters can only grant members protocols their client already has.
- **Password authentication only.** SFTP uses password authentication; public-key and keyboard-interactive authentication are disabled. SFTP host keys (Ed25519 and ECDSA) are generated by `easyftp init`.
- **FTPS** is explicit FTPS with TLS required (port 21 plus a passive range), and optionally implicit FTPS. Plain FTP is not offered by the shipped configuration. The FTPS certificate is a self-signed ECDSA P-256 certificate generated by `init` (valid 10 years); it is not issued by Let's Encrypt, so FTP clients show a certificate prompt unless you replace the files in `config/tls/`.
- **WebDAV** is reached only through Caddy at `/dav` (so it uses the portal's TLS), and SFTPGo's WebDAV listener on port 8090 is never published. The client IP is passed from Caddy in `X-Real-IP` and trusted only from the backend network. See [troubleshooting.md](troubleshooting.md#windows-network-drive) for the Windows cleartext-WebDAV restriction.
- SFTPGo's own web admin, web client and REST API are not exposed: the web UIs are disabled, and the REST API (used only by EasyFTP, with a key from `config/secrets`) is on the internal network.
- Symlinks are refused (the web) or disabled (SFTPGo), and an idle protocol connection is closed after 15 minutes.

## Audit log

### What is recorded

Every file operation on every channel (web, SFTP, FTPS, FTP, WebDAV, share links), sign-ins and failures, permission and grant changes, settings changes, share activity, malware findings, quarantine actions, and system events are recorded with actor, IP address, user agent, channel, object and outcome. Secrets and passwords are redacted before they are stored. Large downloads write a `started` event before the first byte is sent and a terminal event afterwards.

### Tamper evidence

- **Append-only in the database.** The `easyftp_app` and `easyftp_worker` roles can read `audit.*` tables and insert only specific columns of `audit.events` (and `audit.attachments`). They have no `UPDATE`, `DELETE` or `TRUNCATE`. Triggers also reject updates and deletes, allowing only the sealing function to fill in chain columns once.
- **Hash chain.** Each event has a content hash (SHA-256 of its canonical JSON, RFC 8785) and a chain hash: `SHA-256(previous chain hash || content hash || sequence || timestamp || id)`, starting from a genesis value derived from the installation ID. A single sealer in the worker (a database function, run every 250 ms) extends the chain after commit, so rolled-back events never enter it. Editing a field, deleting a row, inserting a row or reordering breaks the chain.
- **Signed checkpoints.** The worker signs `(sequence, chain hash, time)` with an Ed25519 key (`audit_signing_key`, mounted only into the worker), by default every 1,000 events or every 60 seconds, whichever comes first. A database-only attacker cannot recompute a valid chain with valid signatures.
- **Anchoring.** Each checkpoint is also appended, fsynced, to `anchors.jsonl` in the audit archive directory and optionally POSTed to a SIEM webhook (`EASYFTP_AUDIT_ANCHOR_SINKS`, `EASYFTP_AUDIT_WEBHOOK_URL`). The default file sink lives on the same host as the database, so it only protects you if you ship that file (and the backups that include it) off the host. For stronger assurance, use the webhook sink or copy `anchors.jsonl` somewhere the host's administrators cannot write.
- **Archival.** Monthly partitions older than the online window (default 24 months) are exported as verified bundles. A partition is dropped only after the bundle was re-read and verified offline, and the database function refuses unless a verified archive row exists and the total retention period (default 7 years) has passed.

### Verification

The worker verifies the chain on a schedule (default every 24 hours) and an administrator can start a run from the admin area. `easyftp audit verify` checks content hashes, chain links and sequence gaps, checkpoint signatures, anchored checkpoints in the anchor file, and archive files; it exits non-zero on any failure. Bundles exported with `easyftp audit export` (or the admin area) can be verified offline with `easyftp audit verify --bundle FILE --pubkey PEM`, for example by an auditor without server access. `easyftp audit key show` prints the verification (public) key and its fingerprint; record it somewhere other than the server.

A run ends as `ok`, `mismatch` or `error`. A mismatch notifies every active portal administrator in-app and by email (the worker sends one email per run, within 24 hours) and trips the kill switch.

### Fail-closed behaviour: the kill switch

The audit store is treated as a precondition for working, not a best effort. A monitor evaluates the audit health every 5 seconds and trips (fails closed) when:

- the audit database cannot be reached or written;
- the oldest unsealed event is older than 60 seconds (default; configurable);
- the latest verification run reported a mismatch; or
- the monitor itself stops reporting.

While tripped:

| Channel | Effect |
|---|---|
| Web and API | Uploads, file changes, trash, versions, quarantine actions, file downloads, previews and zip downloads answer 503 `audit_unavailable`. Listing and browsing metadata keep working. Any operation whose audit event cannot be written in its transaction also fails with 503, because audit events are written in the same database transaction as the change they describe |
| SFTP, FTPS, WebDAV | New logins are refused, pre-upload, pre-download and pre-delete are denied, and the worker closes all live protocol sessions |
| Administration | Admins are notified; `security.kill_switch.activated` is recorded |

Reaching the "degraded" state earlier (half the lag threshold, or no checkpoint for over two hours) shows a warning without stopping anything. The switch clears once the monitor sees the condition resolved; an administrator then records the all-clear with step-up (`POST /admin/audit/kill-switch/deactivate`, which is refused with 409 `audit_unhealthy` while the condition persists). See [troubleshooting.md](troubleshooting.md#audit-log) for the operational steps.

### Separation of database roles

| Role | Used by | Audit privileges |
|---|---|---|
| `easyftp_owner` | `migrate` service only (password mounted only there) | Owns the schema; runs migrations |
| `easyftp_app` | `app` | Read; insert event content columns and attachments |
| `easyftp_worker` | `worker` | Read; insert events and attachments; run the sealing, partition and drop functions; write checkpoints and verification results |
| `easyftp_readonly` | Reporting | Read-only |
| `sftpgo` | SFTPGo | Own database only |

No role is a superuser. `CONNECT` is revoked from `PUBLIC`, so each role reaches only its own database, and Postgres uses `scram-sha-256`. The audit signing key exists only on the worker.

Limits of the design: someone with root on the host (or the Docker socket) can read every secret, including the owner password and the signing key, and could rewrite the chain and re-sign it. Off-host anchoring, off-host backups and a recorded public-key fingerprint are what make that detectable.

## Malware scanning

Scanning is optional (enable with `easyftp init --clamav`, see [install.md](install.md)). ClamAV runs as a separate service on the backend network and the worker streams each file to it (clamd `INSTREAM`).

- **Hold until scanned (default when ClamAV is on).** A new or changed file is `pending` and cannot be downloaded, previewed or shared until it is `clean`. An administrator can choose `async` mode, where files are available while queued; that choice is a setting change and is audited.
- **Quarantine.** A file with a detection is moved out of the project tree into quarantine, hidden from clients, and recorded as `security.malware.detected` and `security.file.quarantined`. Administrators are notified. Releasing or deleting a quarantined file needs the `files.access_all` capability and step-up.
- **Failures.** If clamd is unreachable the scan is retried with exponential backoff (30 seconds, doubling, capped) and the file becomes `error` after 5 attempts. An errored file stays held.
- **Size limit.** Files larger than `max_scan_bytes` (default 25 MiB) are not sent to ClamAV. With the default `oversize_policy: skip` they are marked `skipped` (never `clean`) and, in hold mode, are **not** held. Set the policy to `hold` if large unscanned files are unacceptable.
- **Scope.** Scanning is best effort: it will not catch zero-day malware or content inside encrypted archives. Signature updates are covered in [operations.md](operations.md).

With ClamAV disabled, files are marked as not scanned and nothing is held.

## Data at rest and in transit

### In transit

| TLS mode | Web | SFTP | FTPS | WebDAV |
|---|---|---|---|---|
| `acme` | HTTPS, Let's Encrypt via Caddy, HSTS (1 year) | SSH | TLS (self-signed cert) | HTTPS |
| `selfsigned` | HTTPS with Caddy's internal CA, HSTS; HTTP redirects to HTTPS | SSH | TLS (self-signed cert) | HTTPS |
| `external` | Plain HTTP from your proxy to Caddy; the proxy provides TLS | SSH | TLS (self-signed cert) | Via your proxy |
| `http` | **Cleartext HTTP** | SSH | TLS (self-signed cert) | **Cleartext** |

`external` mode relies on your proxy for HTTPS and HSTS; Caddy adds neither in that mode. Set `EASYFTP_TRUSTED_PROXIES` to the proxy's address and keep the port bound to a trusted interface.

**Risks of `http` mode.** Passwords, session cookies, CSRF tokens, share links and file contents cross the network unencrypted; anyone on the path can read them, steal sessions, or alter pages (including the Windows app's pinned portal pages). Cookies are not `Secure` and have no `__Host-` prefix. It requires `--allow-insecure-http`, which `init` makes explicit, and the portal logs a `security.insecure_transport` audit event at start and daily and shows a warning banner to admins. SFTP stays encrypted. Use it only on a trusted LAN or VPN, never across the internet, and prefer `selfsigned` with the CA installed on client machines.

The app-to-database connection on the internal Docker network uses `EASYFTP_DB_SSLMODE`, which defaults to `disable`: the `db` network is marked internal and only the app, worker, SFTPGo and migrate services are attached.

### At rest

| Data | Protection |
|---|---|
| Passwords, share-link passwords | argon2id hashes |
| Session tokens, share tokens, invitation and reset tokens | Only SHA-256 hashes stored |
| SMTP password | AES-256-GCM in the settings table, with a key derived from `session_key` (so rotating `session_key` requires re-entering it) |
| Files, previews, versions, trash, quarantine | **Not encrypted by EasyFTP.** Plain files under `EASYFTP_DATA_ROOT` |
| Email Encrypted copies (`encrypted/`) | AES-256-GCM; the server does not keep the key |
| PostgreSQL data, backups, audit archives | **Not encrypted by EasyFTP**; `easyftp backup` output contains secrets and plain database dumps |

If you need encryption at rest, use full-disk or volume encryption (LUKS, BitLocker on the host, encrypted cloud volumes) for the data directory, the Postgres directory and the backup destination. Protect backups as you would the live secrets.

## Secrets handling

`easyftp init` generates secrets as 256-bit random values (plus an Ed25519 key for audit checkpoints) and writes them as files in `config/secrets/`, mode 0440, owned by root with the runtime group. They are never put in environment variables, `.env`, images or the compose file, and they are not logged.

| Secret file | Mounted into |
|---|---|
| `db_app_password`, `session_key`, `csrf_key`, `hook_shared_secret`, `sftpgo_api_key` | `app` (read-only) |
| `db_worker_password`, `audit_signing_key`, `sftpgo_api_key`, `session_key` | `worker` (read-only) |
| `office_jwt_secret` | `app`, `worker`, `documentserver` (read-only) |
| `db_owner_password` | `migrate` only |
| `db_postgres_password`, `db_owner_password`, `db_app_password`, `db_worker_password`, `db_readonly_password`, `db_sftpgo_password` | `postgres`, as Compose secrets copied to a tmpfs |
| Database password and hook secret for SFTPGo | In the rendered `config/sftpgo/sftpgo.json` (mode 0440), mounted read-only into SFTPGo; the SFTPGo service key is stored there only as a bcrypt hash |

Each container receives only the secrets it needs. The first portal administrator's password is entered at the command line (or generated and shown once); it is not stored in `.env`. The optional unattended bootstrap reads it from a secret file that you should delete afterwards. Do not run `easyftp init --force` on a live install: it replaces secrets and breaks the database connection ([configuration.md](configuration.md)). Back up `config/` securely: losing `audit_signing_key` means old checkpoints can no longer be verified.

## Container hardening

From `deploy/docker-compose.yml`:

| Service | Runs as | Filesystem | Capabilities | Network | Notes |
|---|---|---|---|---|---|
| `app` | 1000:1000 (configurable) | read-only root; tmpfs `/tmp`; `/data` writable | all dropped | `backend`, `db` | `no-new-privileges`, 512 MB limit |
| `worker` | 1000:1000 | read-only root; `/data`, audit archive and backup dirs writable | all dropped | `backend`, `db` | `no-new-privileges`, 512 MB |
| `migrate` | 1000:1000 | read-only | all dropped | `db` | Runs once, then exits |
| `sftpgo` | 1000:1000 | read-only; config mounted read-only | all dropped | `edge`, `backend`, `db` | Publishes the SFTP (and optional FTPS) ports only |
| `web` (Caddy) | 10001:10001 | read-only; named volumes for Caddy state | all dropped except `NET_BIND_SERVICE` | `edge`, `backend` | Publishes 80 (and 443 in `acme` and `selfsigned`) |
| `postgres` | root entrypoint, then the `postgres` user | read-only; tmpfs for run dirs and secrets | all dropped except `CHOWN`, `FOWNER`, `DAC_OVERRIDE`, `SETUID`, `SETGID` | `db` only | `no-new-privileges`, 1 GB limit, data checksums, `scram-sha-256` |
| `clamav` (optional) | image default | **writable** | **not dropped** | `backend` | `no-new-privileges`, 3 GB limit |

Networks: `db` is an internal Docker network (no route out); `backend` carries service-to-service traffic; `edge` is the network of the published services. PostgreSQL is attached only to `db`. Ports for Postgres, the app (8080 and the hook listener 8081), SFTPGo's REST API (8080) and its WebDAV listener (8090) are never published. All published ports bind to `EASYFTP_BIND_ADDR`, which you can restrict to one interface. The `backend` network is not marked internal, so the app and worker can reach an SMTP server and the optional SIEM webhook.

Docker group membership or access to the Docker socket on the host is equivalent to root; restrict it.

## Web security headers

Caddy (`deploy/caddy/common.caddy`) and the app set:

| Header | Value |
|---|---|
| `Content-Security-Policy` | `default-src 'self'; img-src 'self' data: blob:; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'`. API responses carry a stricter `default-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'`; user file content is served with a sandboxing CSP |
| `X-Content-Type-Options` | `nosniff` |
| `X-Frame-Options` | `DENY` (inline PDF previews allow same-origin framing for the preview frame) |
| `Referrer-Policy` | `strict-origin-when-cross-origin` |
| `Permissions-Policy` | `camera=(), microphone=(), geolocation=()` |
| `Cross-Origin-Opener-Policy` | `same-origin` |
| `Strict-Transport-Security` | `max-age=31536000`, in `acme` and `selfsigned` modes only; not set in `http` or `external` mode |
| `Server` | removed |
| `Cache-Control` | `no-store` on authenticated API responses; `private, no-store` for file content; the web app shell is `no-cache` and hashed assets are immutable |

Scripts are only allowed from the portal's own origin (`script-src` falls back to `default-src 'self'`); inline scripts are not allowed. Inline styles are (`style-src 'unsafe-inline'`). Caddy limits API request bodies to 10 MB; uploads and WebDAV are streamed without a body limit.

## The Windows app

The Windows app (Tauri 2) is a shell around the portal's own web app. It is unsigned in 1.0.0. See [windows-app.md](windows-app.md) for use. Its security design:

- **The window loads the portal, nothing else.** The page origin is the portal, so cookies, CSRF and Origin checks behave exactly as in a browser. Navigation is pinned to the stored portal origin; other sites open in the default browser, and new-window requests follow the same rule.
- **Origin-pinned native commands.** The bridge exposes nine commands (desktop info, open-in-app, edit sessions, stop, retry, save copy, and download-folder commands, plus change-portal) to web content, through a capability built at runtime for exactly the stored origin, never a wildcard. The bundled first-run and offline pages have their own small command set and are not reachable from the portal. No generic filesystem or shell access is exposed. (The bundled local pages are loaded without a Content Security Policy; they contain no remote content.)
- **Open in desktop app.** The file is fetched by the Rust side from the portal origin only, with the user's own session, into the app's edit cache; the app chooses the path. Only a type allowlist is opened: PDF, DWG, DXF, DWF, RVT, IFC, DOC and DOCX, XLS and XLSX, PPT and PPTX, RTF, ODT, ODS, TXT, CSV, JPG, PNG, TIFF and HEIC. Executables, installers, scripts, shortcuts, macro-enabled Office files (`docm`, `xlsm`, `pptm` and relatives), AutoLISP and disk images are refused, as are files with no extension.
- **Mark of the Web.** Files in the edit cache receive a `Zone.Identifier` stream (zone 3, Internet), exactly like a browser download, so Office opens them in Protected View and blocks internet macros.
- **Confirmation on HTTP portals.** When the portal is plain HTTP, opening a file in a local program asks for native confirmation, naming the file and the portal, because a network attacker could otherwise tamper with the page that invokes the command.
- **Saves** are uploaded as new versions through the portal's tus endpoint, with the portal `Origin` and CSRF token; if the server version changed meanwhile, the user chooses between saving a copy and replacing it.
- **Unsigned installer.** The 1.0.0 installer is not code-signed, so Windows SmartScreen shows "Windows protected your PC" and some antivirus products may flag it. Users must choose More info, then Run anyway. Download the installer only from your own portal, and distribute its SHA-256 (published in `downloads/desktop.json`) through a second channel if you can. There is no automatic updater in 1.0; the app only compares its version against the portal's manifest.

## Untrusted CAD files

DWG and DGN drawings are converted to DXF by C libraries (GNU LibreDWG, GDAL) that have had memory safety bugs, so the conversion is assumed to be exploitable and runs in its own container, `cadconvert`:

- no network (`network_mode: none`); the worker reaches it over a Unix socket on a 1 MB tmpfs volume, mounted read-only in the worker;
- no data volume, database or secrets: it receives one file and returns one file;
- non-root (uid 10001), read-only root filesystem, all capabilities dropped, `no-new-privileges`, 1.5 GB memory, 2 CPUs, 64 processes, a `noexec` scratch tmpfs;
- per conversion: 120 s wall clock and CPU time, 2 GB address space, 100 MB input, 200 MB output;
- after each job every other process in the container is killed, and the server cannot be traced by the converter (not dumpable).

What remains: a converter taken over within one job controls that job's output and could try to fail or spoof others until it is killed. The worker treats the result as untrusted: it is size limited, stored only in the preview cache and served as an opaque download to the sandboxed viewer. Keep the image current (rebuild for new LibreDWG and Alpine releases) and check the lock-down with `scripts/check-cadconvert.sh`.

Revit files are not converted. The portal reads two streams of their compound-file container in Go, with a limit on how much it reads, and re-encodes the preview image.

## Dependencies and supply chain

- **Pinned images.** Every third-party image in `deploy/docker-compose.yml`, the `Dockerfile` and `deploy/web/Dockerfile` is pinned by tag and digest (PostgreSQL 18, SFTPGo 2.7.6, Caddy 2.11, ClamAV 1.5, Go, Node and Alpine base images). Updating a digest is a reviewed change ([deploy/README.md](../deploy/README.md)). The EasyFTP images themselves are built locally (`easyftp:dev`, `easyftp-web:dev`, `easyftp-cadconvert:dev`); the GNU LibreDWG tarball built into the last one is pinned by version and SHA-256.
- **SBOM.** `scripts/sbom.sh [OUTDIR]` writes CycloneDX JSON SBOMs for both EasyFTP images using the `anchore/syft` container. It needs Docker.
- **CI checks.** On each change CI runs `gofmt`, `go vet`, `govulncheck ./...`, `go test -race ./...`, `npm audit --audit-level=high`, TypeScript and ESLint checks, generated-code drift checks, a migration up/down/up test on PostgreSQL 18, image builds and a Compose and Caddy configuration validation.
- **Licences.** See `THIRD_PARTY_NOTICES.md` and `NOTICE`.

There is no independent third-party penetration test of 1.0.0 behind this document. Both CI tools are fetched unpinned (`govulncheck@latest`, `anchore/syft:latest`) and results depend on the vulnerability databases at the time.

## Hardening checklist

Before you put real client data on it:

- [ ] Use `acme` (public name) or `selfsigned` with the CA installed on client machines. Avoid `http` outside a lab. If you must use `http`, bind to a LAN address (`--bind-addr`) and keep it off the internet.
- [ ] In `external` mode, set `EASYFTP_TRUSTED_PROXIES` to your proxy's address only (not a wide network), make the proxy send HSTS, and do not expose the EasyFTP HTTP port directly.
- [ ] Put the host behind a firewall that exposes only 80/443 and the SFTP (and, if used, FTPS) ports. Never publish 5432, 8080, 8081 or 8090.
- [ ] Encrypt the volumes that hold `data/`, `postgres/`, `config/` and `backups/`, and keep backups off the host. Treat backups as secrets.
- [ ] Choose a strong portal administrator password; do not use the LAN-only weak-password bootstrap on anything reachable by others.
- [ ] Enable email (SMTP) so users get invitations and reset links instead of initial passwords, and so notification and new-address alerts work.
- [ ] Review Settings, **Security and sessions**: lockout, session lengths, admin-area and protocol IP allow-lists. Consider limiting the admin area to your office or VPN addresses.
- [ ] Keep plain FTP off. Enable FTPS and WebDAV only if people need them; switch off protocols per client.
- [ ] Give staff only the capabilities they need; keep `files.access_all` and protocol access for staff rare.
- [ ] Enable ClamAV if clients upload files that others will open; consider the `hold` oversize policy.
- [ ] Ship `anchors.jsonl` (or use the webhook sink) and `easyftp audit key show` output off the host, and run `easyftp audit verify` after restores and on a schedule you review.
- [ ] Restrict who has root and Docker access on the host; they can read every secret.
- [ ] Back up `config/` securely, and rehearse a restore ([operations.md](operations.md)).
- [ ] Apply updates: re-pull pinned images deliberately, rebuild, and re-run the CI checks for your fork; subscribe to the SFTPGo and Caddy security announcements.
- [ ] Distribute the Windows installer from your portal, and tell users what the SmartScreen prompt looks like.

## Limitations

- No MFA, SSO or API tokens in 1.0. One password protects web, SFTP, FTPS and WebDAV.
- Files, database and backups are not encrypted by the application; use disk encryption.
- A user with root on the host can read all secrets and could rewrite and re-sign the audit chain; off-host anchoring is optional and the default anchor sink is a file on the same host.
- The audit kill switch stops file activity while the audit store is unhealthy; this favours integrity over availability by design.
- ClamAV scanning is optional, best effort, skips files over 25 MiB by default, and does not inspect encrypted archives.
- In `http` mode, and in `external` mode behind an insecure hop, credentials and files are visible on the network.
- FTPS uses a self-signed certificate unless you replace it, and does not renew automatically.
- Throttling for public endpoints is in memory and per process (adequate for the single-instance deployment); the login throttle is durable.
- The step-up window is held in memory and is lost on `app` restart.
- The ClamAV container is not read-only and keeps its default capabilities.
- The Windows installer is unsigned, and the Windows app has no automatic updater.
- Single instance only: there is no high-availability or multi-node mode.

## Reporting vulnerabilities

Do not open a public issue. Report privately through GitHub (Security, then Report a vulnerability) as described in [SECURITY.md](../SECURITY.md). Vulnerabilities in SFTPGo itself should also go to the SFTPGo project.

## Office editing and conversion

The app and the OnlyOffice Document Server authenticate each other with `office_jwt_secret`: every request between them and every editor configuration is signed. The Document Server has no session. It downloads files through links that are short lived, work once and are bound to one file content, and it saves through a callback link bound to one edit session; both also require its signature, and the links are signed with a key only the app holds (`session_key`), so the Document Server cannot make its own. A save is stored as a new version only if a user the Document Server names as having made the changes was given an edit session and may still replace that file; if it names nobody, every user of the session must still be allowed. Otherwise the content is discarded and audited as denied. The Document Server is isolated on its own networks, and Caddy exposes only the editor's paths, not its conversion or command APIs. Users without upload and overwrite permission get a view-only editor that takes no part in any edit session. An open editor marks the file as being edited but does not block other uploads; content replaced that way stays available as a version.
