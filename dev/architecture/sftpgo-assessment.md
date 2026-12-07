# SFTPGo Assessment

Status: **Phase 1 research record**. Researched 2026-12-06 against SFTPGo OSS docs (`docs.sftpgo.com/latest`), the GitHub repository and releases, sftpgo.com, and an **empirical spike** against a real v2.7.6 container ([dev/research/sftpgo-spike](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)).
Related: [licensing](licensing.md) · [file-transfer](file-transfer.md) · [audit-system](audit-system.md)

## 1. Verdict

SFTPGo **open-source** 2.7.6 can serve as EasyFTP's protocol engine **without Enterprise features**, provided:

1. EasyFTP stays the single authority, through the **external-auth hook** (authentication plus compiled authorisation) and **synchronous action hooks** (audit, trash, versioning, per-operation authz re-checks);
2. we accept, mitigate and document the gaps in §5. The most important: there is **no pre-hook for rename, mkdir, rmdir or copy**, and **no hook for directory listing**;
3. the **licensing question (D1)** is resolved: EasyFTP is licensed **AGPL-3.0-only**, which satisfies the SFTPGo authors' derivative-work position (they consider a product that is "essentially only an interface around SFTPGo" a derivative work and attach AGPL §7 additional terms). The §7 attribution and source-link obligations remain ([licensing](licensing.md)); the risk is now Low.

The spike (§4) confirmed most of the assumed integration. It also **disproved three assumptions** and changed the design:

- **Hardlink versioning doesn't work.** Versions are now made with a reflink or copy in pre-upload.
- **A protocol overwrite destroys the original at upload start.** That version copy is therefore mandatory, and the reconciler restores the original automatically if the overwrite fails.
- **FTP commits interrupted uploads as complete.** Those completions are flagged as unverifiable.

It also found one security trap in the external-auth contract (§5 L19).

None of the gaps silently weakens a requirement. Each has a concrete mitigation, and the remaining residual risk is stated explicitly.

## 2. Release and support status

| Item | Finding | Source |
|---|---|---|
| Latest stable | **v2.7.6, 2026-09-19.** Fixes: share links not revoked when owner disabled (GHSA-5jhj-cjcp-jr8r), SCP unbounded allocation, WebClient stored XSS, WebDAV ETag | GitHub releases |
| 2026 line | v2.7.5 (07-17, SSH malformed channel request GHSA-q7pc-356p-hggc), v2.7.4 (06-27, new `symlink_mode`, off by default), v2.7.3 (05-30, CVE-2026-49244/49245), v2.7.1 (03-13, CVE-2026-30914/30915; **backslash is now always a path separator**) | GitHub releases |
| v2.7.0 | Removed Git, rsync and startsubsys support, and the legacy data-retention REST API (use Event Manager instead). No features were moved to Enterprise. | GitHub releases |
| License | AGPL-3.0-only **with additional terms** (NOTICE); WebAdmin/WebClient theme is proprietary | README, NOTICE, sftpgo.com/licensing |
| OSS support | "Community Edition: Remains maintained, receiving bug fixes, security updates, and updates to core features." No written branch-support policy; fixes land on 2.7.x. | README |
| Images | `ghcr.io/drakkan/sftpgo` and `drakkan/sftpgo`: `v2.7.6`, `v2.7`, `-alpine`, `-slim`, `-distroless-slim`, `-plugins`. Runs as UID 1000. | docs/latest/docker |

**Implications.** Security fixes are frequent: six advisories in 2026. EasyFTP pins an exact image digest, watches releases, and runs **hook-contract tests** in CI against the pinned image, so an upgrade that changes hook semantics fails the build ([implementation plan](implementation-plan.md)).

## 3. Capability matrix against our requirements

| Requirement | SFTPGo feature | In OSS? | How EasyFTP uses it |
|---|---|---|---|
| SFTP | `sftpd` | ✓ | Port 2022 → host 2222. SSH commands (including SCP) disabled. |
| FTP / FTPS (explicit, implicit) | `ftpd` bindings, `tls_mode` 0/1/2, passive range, `force_passive_ip`, `passive_ip_overrides` | ✓ | Explicit FTPS required (`tls_mode=1`). Implicit FTPS optional. Plain FTP off by default. |
| WebDAV | `webdavd`, `prefix`, proxy headers, per-request auth with user cache | ✓ | Behind Caddy at `/dav` on 443. |
| Single credential authority | `external_auth_hook` (HTTP), scope bitmask; returns a full user object; `external_auth_cache_time` | ✓ | **Core integration.** All password logins are verified by EasyFTP. |
| Alternative auth hooks | `pre_login_hook`, `check_password_hook` | ✓ | Not used. Mutually exclusive with external auth, except for FTP/OIDC. |
| Per-operation audit + veto | `common.actions` (13 events), `execute_sync`; pre-* hooks always sync and can deny | ✓ | **Core integration.** All events sync. |
| Connection lifecycle | `post_connect_hook` (can deny), `post_disconnect_hook` (SSH/FTP, duration) | ✓ | IP policy and session-end events. |
| Config drift detection | `data_provider.actions` (add/update/delete on users, folders, admins, API keys, …) | ✓ | Alerts on changes not made by the service admin. Not fired for external-auth updates. |
| Project isolation | Virtual folders (global objects shared by users, per-user quota limits) + per-directory permissions | ✓ | One folder object per project; user view compiled from grants. |
| Groups | primary/secondary/membership groups | ✓ | **Not used.** The compiled user from external auth is simpler and avoids a second source of truth. |
| Quotas | User and folder quotas, `track_quota`, quota scans | ✓ (feature list and docs) | Optional in-transfer hard limit; EasyFTP is the quota authority (§5 L8). |
| Brute-force protection | Defender (score/ban, memory or provider driver) + Event Manager "IP Blocked" trigger | ✓ | Enabled. Bans are reported to EasyFTP. |
| Session control | REST: active connections, close connection; `PUT /users/{u}?disconnect=1` | ✓ | Revocation pipeline and kill switch. |
| Witness log | JSON logs: `Upload`/`Download` transfer lines, `Rename`/`Remove`/`Mkdir`/`Rmdir`/`Copy` command lines, `login` (info), `connection_failed` (debug) | ✓ | Witness reconciliation. |
| Atomic uploads | `upload_mode=1` (temp + rename; temp removed on error), `temp_path` on the same filesystem | ✓, with caveats (§4 Q8) | No partial *new* files over SFTP or WebDAV. It does **not** protect an overwritten original, so versions are taken by copy in pre-upload (§5 L16). |
| Event Manager | Triggers: FS, provider, schedule, IP blocked, certificate, on-demand, IdP login. Actions: HTTP, email, FS ops, quota/retention checks, … | ✓ (basic); "advanced logic" is Enterprise | Used only for the "IP blocked → HTTP" rule. |
| Plugins | auth (LDAP), notifier, kms, ipfilter; separate eventstore/eventsearch repos | ✓, "experimental" | **Not used** in v1. eventstore is a possible alternative witness. |
| 2FA | TOTP for SSH keyboard-interactive, FTP (code appended), HTTP | ✓ | Not used. MFA is deferred in v1 (D3); external-auth users would bypass SFTPGo's 2FA anyway. |
| Shares, WebClient, WebAdmin | Built-in | ✓ | **Disabled / not used** (security, single UI, proprietary theme). |
| Antivirus / DLP | ICAP | **Enterprise only** | Not needed: worker scans with ClamAV after upload. |
| PGP, WOPI editing, IMAP ingest, Execute Before File Publish, advanced HA/SSO | – | **Enterprise only** | Not required. |

## 4. Integration hooks: verified behaviour

**Spike setup:** a real `ghcr.io/drakkan/sftpgo:v2.7.6` container with a hook receiver, real SFTP, FTP/FTPS and WebDAV clients, 13 questions, each run twice. Full evidence: [FINDINGS.md](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md).

| Q | What we relied on | Observed on 2.7.6 | Design consequence |
|---|---|---|---|
| Q1 | External auth returns a full user with virtual folders | ✓ works, **but folder objects must already exist** (no auto-create; login fails); a hook-supplied `mapped_path` is ignored for existing folders | Create the SFTPGo folder at project creation; ensure-exists in the resync job |
| Q1 | Hook can deny | 403, 500 and an empty username deny on every protocol; the auth hook is never retried. **200 with an empty body logs in an existing user with any password** | Contract: always 200 + full user, or 403. CI contract test (L19) |
| Q1 | Credentials stay in EasyFTP | SFTPGo **persists a bcrypt hash** of the last accepted password and validates locally within the cache window | DELETE the SFTPGo user on every credential or status change; isolate the `sftpgo` DB (L13) |
| Q1 | Auth cache | No cache time: hook called on **every** WebDAV request. With a cache time: one call per window, not extended by activity | `external_auth_cache_time=300`; immediate revocation via DELETE user |
| Q1 | FTP vs FTPS | Indistinguishable in payloads (both `FTP`); the `login` log line has `encrypted` | Plain FTP off ⇒ `ftps`; otherwise TLS resolved from the witness log |
| Q2 | Action payload | Has: `action, username, path, virtual_path, target_path, file_size, elapsed, status, protocol, ip, session_id, timestamp(ns), open_flags`. **No error text.** `session_id` is stable per SFTP/FTP session and new per WebDAV request | Mapping as designed; error detail comes from the witness log |
| Q3 | Download outcome | `file_size` = bytes **sent by the server**; no total size; **aborted WebDAV downloads report status=1** | Completed only if status=1 and bytes ≥ file size; else `interrupted`/partial (L18) |
| Q4 | Sync hooks fail closed | Only pre-* hooks can deny. A failing `upload` hook makes SFTPGo **delete the target, including on overwrite**. Other post-hook failures are ignored. 5xx is retried 3× (~14 s); 4xx is not | Denies use 403; transient errors 503; idempotent handlers; version copy before any overwrite (L16, L21) |
| Q5 | pre-delete can implement trash | ✓ The hook **moves** the file and returns 200; SFTPGo logs "file deleted from the hook", reports success, and still fires `delete` | Trash = move in pre-delete (hardlink unnecessary) |
| Q6 | WebDAV recursive DELETE | Per file pre-delete + delete, rmdir per directory deepest-first; trash works per file; not atomic when denied midway | Per-item trash + audit, correlated by DAV session id |
| Q7 | WebDAV COPY/MOVE | MOVE → `rename`. **COPY never fires `copy`**: it fires pre-upload(dst), pre-download(src), upload, download in one session | Classify such sessions as copies (L22) |
| Q8 | Interrupted uploads | SFTP/WebDAV: status=2, temp cleaned, nothing at target. **FTP: partial file committed, status=1.** **Overwrite: the original is moved away at upload start, so an interrupted overwrite loses it.** Temp files visible in the target dir when `temp_path` is unset | Version copy + auto-restore (L16); FTP completeness flag (L17); `temp_path` outside the tree (L24) |
| Q9 | Hardlink versioning | ✗ Same inode is truncated, so the "version" holds new content. A move in pre-upload breaks the upload. **A copy works** | Reflink (XFS/btrfs) or full copy in pre-upload |
| Q10 | Revocation APIs | ✓ `DELETE /connections/{id}`, `PUT /users/{u}?disconnect=1` and `DELETE /users/{u}` all drop live sessions immediately. Folder quota usage endpoint exists | Access-change pipeline and kill switch as designed |
| Q11 | Connect hooks | post-connect fires **per WebDAV request**, before auth; 403 rejects; 5xx retried. post-disconnect only for SFTP/FTP | O(1) in-memory IP-rule handler; never 5xx (L25) |
| Q12 | Witness log | Log `connection_id` equals hook `session_id` (120/120). **Failed logins are logged at debug only** | Witness joins on (connection_id, path, action); auth record comes from external auth |
| Q13 | Provider hook for drift | ✓ For REST/admin changes; **not** fired for external-auth user changes | User drift detected by periodic comparison |

Not tested in the spike, and scheduled as Phase 3 contract tests: `temp_path` outside the tree for overwrites; a shared-secret header on hooks (`http.headers`); returning a random `password` to stop hash persistence; the `ftp_security` filter; FTP ABOR.

## 5. Limitations and mitigations

| # | Limitation | Impact on requirements | Mitigation (concrete) | Residual |
|---|---|---|---|---|
| L1 | **No pre-hooks for rename, mkdir, rmdir, copy.** Their hooks fire after the operation. | They can't be *prevented* when the audit store is down ("fail closed where technically possible"). | All post-hooks sync, so they're recorded before the client gets a reply. The witness log backfills during outages. The **kill switch** closes all sessions and blocks logins when the audit store is unhealthy. Authorisation for them is enforced by SFTPGo per-directory permissions compiled from our grants. | Seconds-long window for already-open sessions during an audit-store failure. The event is still recorded, late, from the witness log. |
| L2 | **No hook for directory listing** (LIST, readdir, PROPFIND). | Listing isn't an audited operation in the brief, but it is a read of metadata. | Listing is confined by virtual folders and `list` permission. Content reads (downloads) are fully audited. | Listing not audited (documented). |
| L3 | No login success or failure *events* outside the auth hook. Failed logins and pre-authentication failures (TLS handshake, SSH algorithm negotiation, no auth attempted) appear **only at debug log level** (verified, Q12). | "Failed login" must be audited. | Every credential attempt passes through external auth, so EasyFTP records every success and failure itself. Pre-auth connection noise becomes metrics plus defender scoring, not audit events. | Pre-auth handshake failures are not individual audit events. |
| L4 | WebDAV authenticates **every request**. Without `external_auth_cache_time`, each request calls the auth hook (verified, Q1). With it, SFTPGo validates locally for the whole window (not extended by activity). There is also a separate `webdavd` user cache (default unlimited expiry). | Either argon2id cost on every request, or stale access after a credential or access change. | `external_auth_cache_time=300`, a bounded WebDAV cache (5 min), and a 60 s in-app verified-credential cache. Every access change **DELETEs** the SFTPGo user (verified to drop sessions and caches immediately, Q10), with a durable retry job. Pre-* hooks re-check our DB. | If SFTPGo's API is unreachable during a change, listing stays possible for up to 5 min. |
| L5 | `post_disconnect_hook` doesn't fire for WebDAV/HTTP (stateless). | WebDAV has no "logout". | Documented. WebDAV activity is still fully attributed per operation. | – |
| L6 | TOTP can't work with WebDAV Basic auth and is awkward over FTP. SFTPGo's own 2FA isn't used with external auth. | **Not a v1 gap**: MFA is deferred by owner decision (D3), so there is no MFA/protocol mismatch in v1. The same password works on web and all protocols. | Compensating controls: password policy and breached-list check, shared throttle plus SFTPGo defender, admins' protocol access off by default, optional IP allowlists, new-IP and password-change notifications. A later MFA migration would add app passwords for protocols. | Stolen password = access on every channel in v1. Explicit owner choice (D3). |
| L7 | Hook HTTP calls are **retried 3× on 5xx** (+2/+6/+14 s, 4 deliveries); 4xx is never retried; external auth is never retried (verified, Q4; undocumented). | Duplicate events; ~14 s client stalls on transient errors. | Idempotency key `(session_id, action, path, timestamp)` with a unique constraint; deliberate denies return **403**; only real transient failures return 503, so retries absorb short DB blips. | Clients wait up to ~14 s during an audit-store blip. |
| L8 | SFTPGo quota counters only see protocol traffic; web uploads bypass them. | Quota correctness. | EasyFTP is the quota authority: exact on the web, soft check at pre-upload over protocols. Optionally, folder usage is pushed to SFTPGo for an in-transfer hard limit. | A protocol upload that starts under quota can overshoot it once (unless the optional hard limit is on). |
| L9 | `upload_mode=1` (atomic) means protocol uploads can't resume mid-file after a disconnect. | "Resumable uploads" is a **web** requirement (tus). Protocol resume is a nice-to-have. | Integrity and versioning are prioritised. `upload_mode=2` would expose partial files under their real names. The web path resumes via tus. | Protocol re-upload restarts from zero. |
| L10 | Plugin system is "experimental". | – | Not used. | – |
| L11 | No high availability in OSS (advanced HA is Enterprise). | – | Single-host design by requirement. Restart policies and health checks. | Host failure = downtime. Backups cover data. |
| L12 | **Licensing**: AGPL-3.0 + §7 terms + the authors' derivative-work position. | Can block proprietary distribution. | **Resolved (D1)**: EasyFTP is AGPL-3.0-only, with the SFTPGo NOTICE §7 attribution and source-link terms implemented in Phase 8 and verified in Phase 9 ([licensing](licensing.md)). The architecture keeps a transfer-engine boundary (`internal/sftpgo`) so the engine could be replaced. | Low: AGPL derivative-work dispute. |
| L13 | SFTPGo persists the user object returned by external auth (our compiled permissions) **and a bcrypt hash of the last accepted password** in its own DB (verified, Q1). | "Avoid conflicting copies"; a second credential store. | Treated as a disposable, derived cache: rewritten at every login; **deleted** on any password, status or access change (which drops the hash); `sftpgo` DB isolated (own role, internal network); drift detector. Phase 3 tests whether returning a random `password` in the user JSON stops hash persistence. | A bcrypt hash of an active user's current password exists in the isolated `sftpgo` DB. |
| L14 | Frequent security fixes (six advisories in 2026). | Patch burden. | Digest pinning, release watch, CI contract tests, upgrade runbook. Exposed surface reduced: no UIs, no SSH commands, no public REST. | Zero-day exposure on protocol ports (inherent). |
| L15 | Backslash is always a path separator (since 2.7.1). | Filenames containing `\` can't exist via protocols. | Name rules reject `\` on the web too ([storage §3](storage.md)). | – |
| L16 | **A protocol overwrite destroys the original at upload start** (atomic mode moves it to the temp path and truncates it). An interrupted SFTP/WebDAV overwrite, or a failed `upload` hook, leaves **neither** version (verified, Q4/Q8/Q9). | Data loss on a normal network failure. | pre-upload makes a **reflink clone (XFS/btrfs) or full copy** of the existing file into `versions/` before allowing the overwrite. The transfer reconciler **auto-restores** it when the overwrite doesn't complete. On non-reflink filesystems, copies above `versioning.protocol_copy_max_bytes` (5 GiB) are denied by default. | Copy cost on ext4; very large protocol overwrites denied by default on ext4. |
| L17 | **FTP/FTPS commits interrupted uploads as complete** (status=1, partial file; stream-mode limitation, verified Q8). | "Do not claim a transfer completed merely because it was requested." | FTP completions are recorded with `metadata.completeness="unverifiable"`. Overwrites are protected by L16. User docs steer large files to SFTP or the web. | A truncated FTP upload can exist, flagged as unverifiable. |
| L18 | Download `file_size` = bytes **sent by the server**; **aborted WebDAV downloads report status=1** (verified, Q3). | Download completion accuracy. | `completed` only when status=1 *and* bytes ≥ indexed size; otherwise `interrupted` (partial) with byte count. | "Completed" means the server sent every byte, not that the client stored them. |
| L19 | External auth returning **200 with an empty body admits an existing user with any password** (verified, Q1). | Authentication bypass if the hook ever does this. | The handler's type allows only two outcomes: a full user, or 403. A CI contract test against the pinned image asserts that a wrong password is denied in every code path, including errors. | None if the contract test holds. |
| L20 | Hook requests carry **no authentication** by default (verified, Q2). | Spoofed events or auth answers from inside the network. | Separate internal listener, never proxied; source-network check; shared-secret header via SFTPGo `http.headers` (Phase 3 verification); constant-time compare; rejected calls become `security.hook.rejected`. | Relies on Docker network isolation until the header is verified. |
| L21 | Only `upload` among the sync post-hooks has an effect on failure (delete); rename, mkdir, rmdir, delete, copy and download failures are ignored (verified, Q4). | "Fail closed" isn't achievable per operation for those. | Kill switch (closes sessions, denies logins); witness-log backfill; L1. | As L1. |
| L22 | **WebDAV COPY doesn't fire `copy`**; it appears as an upload + download pair in one session. The SFTP copy-data extension is unsupported (verified, Q2/Q7). | Copy events would be mislabelled as downloads and uploads. | The hook handler classifies a DAV session containing both pre-upload and pre-download as a copy, and records `file.copied` / `folder.copied`. SFTP and FTP have no server-side copy. | Heuristic; contract-tested. |
| L23 | A WebDAV GET denied by pre-download returns **HTTP 200 with 0 bytes** (verified, Q4). | Confusing client behaviour (empty or truncated download). No data leaks. | Denial is audited; user troubleshooting docs; report upstream. | Client-side confusion. |
| L24 | With `temp_path` unset, **temp upload files appear inside the user's folder** (verified, Q8). | Clutter; users may download partial temp files. | `temp_path=/data/staging/sftpgo-tmp` (Phase 3 verifies it's honoured for overwrites); the index and web listing ignore `.sftpgo-upload.*`. | Pending verification. |
| L25 | `post_connect_hook` runs **per WebDAV request**, before auth (verified, Q11). | Hook load and latency. | O(1) in-memory IP-rule check; never 5xx (which would add 14 s of retries). | – |

## 6. Alternatives considered

| Option | Assessment |
|---|---|
| **SFTPGo Enterprise** | None of its extra features (ICAP, PGP, WOPI, Execute Before File Publish, advanced Event Manager) closes L1 or L2 as documented. Not pursued: licensing is resolved by D1 (AGPL). |
| **SFTPGo plugins (eventstore)** | An in-process durable event store would be a second witness alongside the log. Not needed for v1; the plugin system is experimental. |
| **In-house protocol gateway** (`pkg/sftp`, `fclairamb/ftpserverlib`, `golang.org/x/net/webdav`, the libraries SFTPGo itself builds on) | Closes L1, L2 and L12: true pre-operation authorisation and audit for every verb, and permissive licences. It costs roughly 6–10 extra engineering weeks, and we would own the protocol security that SFTPGo patched six times in 2026. It also departs from the brief's mandated engine, so it's kept only as a contingency should SFTPGo become technically unsuitable (formerly D1 option C). |

## 7. Sources

- Releases: https://github.com/drakkan/sftpgo/releases · README/LICENSE/NOTICE: https://github.com/drakkan/sftpgo
- Licensing: https://sftpgo.com/licensing · Editions: https://sftpgo.com/on-premises · Enterprise features: https://docs.sftpgo.com/enterprise/features/
- OSS docs: https://docs.sftpgo.com/latest/ — custom-actions, external-auth, dynamic-user-mod, check-password-hook, post-connect-hook, post-disconnect-hook, eventmanager, plugins, config-file, virtual-folders, groups, webdav, logs, rest-api, defender, docker, data-provider, password, env-vars, tutorials/two-factor-authentication
- OpenAPI: https://github.com/drakkan/sftpgo/blob/main/openapi/openapi.yaml (also served by the instance at `/openapi`)
- Plugins: https://github.com/sftpgo
