# File Transfer: SFTPGo Integration and Web Transfer Design

Status: **Phase 1 proposal**, awaiting review.
Related: [overview](overview.md) · [permissions](permissions.md) · [audit-system](audit-system.md) · [storage](storage.md) · [sftpgo-assessment](sftpgo-assessment.md) · [security](security.md)

Behaviour cited as "spike Qn" was verified empirically; evidence is in [dev/research/sftpgo-spike/FINDINGS.md](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md). Items marked **(verify … in Phase 3)** or "NOT TESTED" remain unverified. SFTPGo config keys marked **(verify key name in Phase 3)** are written from memory of the SFTPGo 2.7 configuration reference and must be checked against the pinned release.

## 1. Two data paths

```mermaid
flowchart LR
  subgraph web_path[Web / API path]
    B[Browser SPA] -->|HTTPS| CD[Caddy]
    CD -->|/api, /uploads| APP[app :8080]
  end
  subgraph proto_path[Protocol path]
    PC[SFTP / FTPS / WebDAV clients] -->|2222 / 21 / 443 /dav| SG[SFTPGo]
  end
  APP -->|os.Root| FS[("/data/projects/‹key›/files<br/>one filesystem")]
  SG -->|virtual folders| FS
  SG -.->|sync hooks :8081| HK[app internal listener]
  HK --> AUD[(audit.events + transfers + index + trash)]
  APP --> AUD
  SG -.->|JSON logs| W[worker ingester / reconciler] --> AUD
```

| Path | Who touches bytes | Audit capture |
|---|---|---|
| Web / API | `app` via `os.Root` on `/data` | Atomic with the operation (Patterns B and C, [audit §4](audit-system.md#4-atomicity-and-failure-handling)) |
| Protocols | SFTPGo on the same `/data` (virtual folders) | Sync hooks plus witness log (Pattern D, [audit §4.4](audit-system.md#44-pattern-d-protocol-operations)) |

**Why the web path does not go through SFTPGo.**
- SFTPGo OSS has no file API that lets a trusted service act for a user. Its REST API manages users, folders and connections; the file API belongs to the WebClient UI and needs the user's own credentials (which EasyFTP does not hold). The WebClient is disabled by design.
- Going through SFTPGo would turn every web operation into an after-the-fact hook event, losing the write-ahead `fs_intents` and fail-closed behaviour ([audit §4.2](audit-system.md#42-pattern-b-filesystem-mutation-through-a-write-ahead-intent)).
- Resumable uploads need tus semantics on a staging file and a same-filesystem atomic rename, which only the app can control ([storage §5.1](storage.md#51-web-uploads-tus)).
- The cost is two implementations of the rules. `internal/authz` ([permissions §3.4](permissions.md#34-effective-permission-algorithm)) is the single source for both, and the SFTPGo user is compiled from it.

## 2. SFTPGo configuration

EasyFTP **renders** `sftpgo.json` (and the env overrides) from its own settings at `easyftp init` and on settings change; operators edit EasyFTP settings, never the file. `easyftp doctor` compares the rendered file to the running config, and the drift detector (§4.4) re-checks it.

| Setting | Value | Reason |
|---|---|---|
| `data_provider.driver` | `postgresql` | SFTPGo state is derived and disposable; shares the Postgres container |
| `data_provider.name` / role | database `sftpgo`, own role with no access to `easyftp` | Separation of authoritative and derived data ([database](database.md)) |
| `data_provider.create_default_admin` | `false` always | No default admin ever exists; the service identity is loaded from `bootstrap.json`, see §3 |
| `data_provider.external_auth_hook` | `http://app:8081/internal/sftpgo/auth` | EasyFTP is the only credential store |
| `data_provider.external_auth_scope` | `1` (password only) | Public key and keyboard-interactive are disabled in v1 |
| `data_provider.external_auth_cache_time` | `300` (s; also returned in the user JSON) | Without it the auth hook runs on every WebDAV request (each an argon2id verify). Window is not extended by activity; a wrong password inside it is rejected locally. Revocation is immediate via `DELETE` user; 300 s is only the fallback bound if the SFTPGo API is unreachable ([spike Q1](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md), [Q10](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)). The app also keeps a 60 s in-memory verified-credential cache keyed by `(username, HMAC(password), security_stamp)` to absorb bursts |
| `data_provider.actions.execute_on` / `execute_for` / `hook` | `add`, `update`, `delete`; objects `user, folder, group, admin, api_key, role` (empty `execute_for` fires nothing); hook `http://app:8081/internal/sftpgo/provider` | Drift: any change not made by `easyftp-svc` raises an alert |
| `common.actions.execute_on` | all 13: `pre-download`, `download`, `first-download`, `pre-upload`, `upload`, `first-upload`, `pre-delete`, `delete`, `rename`, `mkdir`, `rmdir`, `ssh_cmd`, `copy` (verify list against 2.7.6 in Phase 3) | Complete operation capture |
| `common.actions.execute_sync` | all of the above except `pre-*` are listed so they block; `pre-*` are always synchronous | Only a failed sync `upload` hook has an effect: SFTPGo deletes the target (fail closed). Failures of `download`, `rename`, `mkdir`, `rmdir`, `delete`, `copy` hooks change nothing ([spike Q4](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md); [audit §4.4](audit-system.md#44-pattern-d-protocol-operations)) |
| `common.actions.hook` | `http://app:8081/internal/sftpgo/action` | |
| `common.post_connect_hook` | `http://app:8081/internal/sftpgo/connect` | Deny by IP rule / protocol before auth |
| `common.post_disconnect_hook` | `http://app:8081/internal/sftpgo/disconnect` | Session end and duration (SSH/FTP only) |
| `common.upload_mode` | `1` (atomic) | Never exposes partial files at the target. SFTPGo moves the existing file to the temp path at upload start (same inode) and truncates it, so hardlink versioning does not work; versions are a pre-upload copy/reflink (§6, [spike Q8/Q9](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)) |
| `common.temp_path` | `/data/staging/sftpgo-tmp` | Same filesystem as `projects/` so the final rename is atomic. With it unset, `.sftpgo-upload.<id>.<name>` temp files appear in the target directory and in SFTP/WebDAV listings ([spike Q8](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)). Whether it is honoured for virtual-folder overwrites is NOT TESTED (Phase 3 contract test); the index and web listing ignore `.sftpgo-upload.*` names regardless |
| `common.setstat_mode` | `1` | Ignore chmod/chtimes silently; WinSCP does not error |
| `common.idle_timeout` | 15 min (minutes) | Reaps abandoned sessions and WebDAV/FTP connections |
| `common.max_total_connections` | 200 (tune) | Resource bound |
| `common.max_per_host_connections` | 20 (tune) | Limits one host; also bounds parallel FTP passive use |
| `common.defender.enabled` / `driver` | `true` / `provider` | Built-in brute-force bans, persisted in the `sftpgo` DB |
| `sftpd.bindings[0]` | port `2022` (published as host `2222`) | Host `22` stays for the OS SSH daemon |
| `sftpd.host_keys` | persisted under `/var/lib/sftpgo` (bind mount) | Stable fingerprint across upgrades |
| `sftpd.enabled_ssh_commands` | `[]` | Disables SCP, `md5sum`/`sha*sum`, `git-*`, `rsync` handlers; `ssh_cmd` should never fire (§6) |
| `ftpd.bindings[0]` | port `21`, `tls_mode: 1` (explicit FTPS **required**) | Plain FTP never accepted on this binding. FTPS and FTP are indistinguishable in hook payloads (both "FTP"); with plain FTP disabled, FTP implies source `ftps` ([spike Q1](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)) |
| `ftpd.bindings[1]` (optional) | port `990`, `tls_mode: 2` (implicit FTPS) | For legacy clients; off unless enabled |
| `ftpd.bindings[2]` (optional) | `tls_mode: 0` (plain FTP) | Only if an admin enables it; global default off; the auth hook refuses it for admins. When enabled, users not allowed plain FTP get `filters.ftp_security=1` (TLS required; field name to verify in Phase 3) and per-session TLS status comes from the witness `login` line (`encrypted`) ([spike Q1](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)) |
| `ftpd.passive_port_range` | `50000-50049` | Must match the published compose range (§11) |
| `ftpd.bindings[].force_passive_ip` | public IP or DNS name | Passive replies work behind NAT |
| `ftpd.bindings[].passive_ip_overrides` | LAN CIDR to LAN IP | Hairpin/LAN clients get the internal address (verify key name in Phase 3) |
| `webdavd.bindings[0]` | port `8090`, internal only, `prefix: /dav` | Caddy proxies `/dav` so WebDAV shares 443 and the certificate |
| `webdavd.bindings[0].proxy_allowed` | backend subnet, via `SFTPGO_WEBDAVD__BINDINGS__0__PROXY_ALLOWED` in compose (tracks `EASYFTP_BACKEND_SUBNET`) | Trust the forwarded client IP only from Caddy |
| `webdavd.bindings[0].client_ip_proxy_header` | `X-Real-IP`, depth 0; Caddy sets it from `{client_ip}` (honours its `trusted_proxies`) and overwrites any client-sent value | Real client IP in hooks, audit and the defender |
| `webdavd.cache.users.expiration_time` | `5` (minutes) | **SFTPGo default 0 = cached forever**, which would defeat revocation; WebDAV authenticates from cache without the auth hook ([spike Q1](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)) |
| `webdavd.cache.users.max_size` | 500 | Bound memory |
| `httpd.bindings[0]` | port `8080`, internal only, `enable_rest_api: true`, `enable_web_admin: false`, `enable_web_client: false` | Only the API is reachable, and only from `backend` network |
| Event Manager rule | trigger "IP blocked" (defender), action HTTP to `http://app:8081/internal/sftpgo/event` | Brings defender bans into audit |
| `http.*` (client section) | `timeout: 60`s (must cover the pre-upload version copy; the app still answers other hooks in ms), `retry_max: 3` set explicitly, `headers: [{key: X-EasyFTP-Hook, value: <secret from file>}]` | SFTPGo retries 5xx 3 times (+2, +6, +14 s; 4 deliveries) for pre-hooks, sync actions and post-connect; 4xx and external auth are never retried (undocumented; [spike Q1/Q4/Q11](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)). All handlers are idempotent (§5); deliberate denies are `403`, transient failures `503`. SFTPGo sends **no** auth header by default; the shared-secret `headers` entry is NOT TESTED (Phase 3), so rely also on network isolation (internal listener, source-network check) |
| `log_file_path`, `log_level`, `log_max_size`, `log_max_backups`, `log_max_age`, `log_compress`, `log_utc_time` | `/logs/sftpgo.log`, `info`, rotation via these flags, UTC | JSON log is the witness stream ingested by the worker. SFTPGo logs failed logins only at debug level; EasyFTP's external auth is the record of every credential attempt, so the level stays `info` ([spike Q12](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)). Log `connection_id` equals the hook `session_id` (120/120); WebDAV `login` lines have no `connection_id` |
| `mfa` | not configured | MFA deferred in v1 (D3); see [security](security.md#44-mfa-and-protocol-credentials) |
| `sftpd.*` symlink handling (`setstat_mode` aside) | symlinks never created; `create_symlinks` never granted; any global symlink follow option off (verify key name in Phase 3) | Isolation invariant I2 ([permissions §4](permissions.md#4-isolation-invariants)). `sftpgo-copy` is disabled together with SSH commands; SFTP has no copy (copy-data extension unsupported) and FTP has no copy verb ([spike Q7](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)) |

## 3. Bootstrap and service identity

**Verified against SFTPGo v2.7.6 (integration test `internal/sftpgo/integration/bootstrap_test.go`, full-stack smoke).** The originally planned sequence (default admin from a random password, create `easyftp-svc`, create a key, rotate and disable the default admin) does not work as written, for two reasons found on the real image:

- SFTPGo reads the default admin password only from the environment (`SFTPGO_DEFAULT_ADMIN_USERNAME` / `SFTPGO_DEFAULT_ADMIN_PASSWORD`); there is no file variant, and the config file has no initial-data option. That would leave a super-admin password in `docker inspect`.
- An admin cannot disable itself (`you cannot disable yourself`, HTTP 400), and the only permission set that manages admins and API keys is `*`. Disabling the bootstrap admin would need a second super-admin, and so on without end. `easyftp-svc` (minimal permissions) cannot do it.

**What is built instead: the final state is loaded, so a bootstrap admin never exists.** SFTPGo's data-provider load (`sftpgo serve --loaddata-from FILE --loaddata-mode 1`) accepts admins and API keys that are already hashed: an admin `password` that starts with `$2a$` is stored as is, and an API key's `key` field is the bcrypt hash of the secret part of `<id>.<secret>` (anything else is re-hashed or rejected; tested). So:

1. `easyftp init` generates the API key (`<22 chars>.<30 chars>`, from `crypto/rand`) into the `sftpgo_api_key` secret file (0440, root:`GID`), and renders `config/sftpgo/bootstrap.json` (0440): the `easyftp-svc` admin with `allow_api_key_auth`, a random password nobody ever sees (stored nowhere), and the key's bcrypt hash. The file contains no secret. `create_default_admin` is `false`, always.
2. `easyftp-svc` has only `add_users`, `edit_users`, `del_users`, `view_users`, `view_conns`, `close_conns`, `manage_folders`, `quota_scans`, `manage_defender`, `view_defender`. Tested: with the key, `GET /admins`, `/apikeys`, `/status`, `/events/fs` and `POST /admins` all return 403.
3. The compose `sftpgo` service starts with `--loaddata-from /config/sftpgo/bootstrap.json --loaddata-mode 1`. Mode 1 adds what is missing and never modifies an existing admin or key, so restarts and restores are no-ops (tested: restart leaves `admins` and `api_keys` rows byte-identical). SFTPGo's own startup load is reported to the provider hook as actor `__system__`; the handler accepts exactly that (add of `easyftp-svc`, add of an API key) and nothing else from `__system__`.
4. `easyftp sftpgo bootstrap` (inside the app container) waits for SFTPGo and checks that the key works. It never changes anything: exit 0 when the key is valid (the idempotent case), non-zero with a pointer to the reset when SFTPGo answers 401 or 400 ("the provided api key is not valid"). There is no one-shot compose service: nothing needs to run between SFTPGo's start and the app's, and a gate would make `sftpgo` (which waits for `app` for its hooks) and `app` wait for each other.
5. There are no human SFTPGo admins and no admin UI (the web admin and web client listeners are off; the REST API is on `backend` only). Any provider event not made by `easyftp-svc` (or the expected startup load above) records `security.sftpgo.drift_detected` (§4.4); the catalogue name is `security.sftpgo.drift_detected`, not `security.config.drift`. Provider actions fire only for the object types listed in `data_provider.actions.execute_for`; **an empty `execute_for` means no events** (verified), so it is rendered explicitly (`user, folder, group, admin, api_key, role`).
6. **Recovery** from a lost or invalid key, or after tampering: `sudo easyftp admin sftpgo-reset --dir /srv/easyftp --deploy-dir deploy` (host, audited, asks to confirm; `--yes` to skip). It stops SFTPGo, deletes **every** SFTPGo admin and API key from its database (`DELETE FROM api_keys; DELETE FROM admins;` through the postgres container's local socket), writes a new key and `bootstrap.json` (temp file and rename, 0440, same group), starts SFTPGo (which loads the new identity), restarts app and worker, verifies the key with `easyftp sftpgo bootstrap`, and records `security.sftpgo.drift_detected` (source `cli`, detail `sftpgo-reset: ...`) in the audit log. SFTPGo users, folders and quotas are derived state and are not touched.

The key is written once by `init` (or by the reset), as a whole file; the compose mounts it read-only into app and worker only. The app and worker read it at start, so a reset restarts them. `easyftp init` keeps an existing well-formed key; it replaces a key that is not in SFTPGo's format (what earlier builds wrote, which SFTPGo never accepted) and re-renders `bootstrap.json` with it. `easyftp backup` and `restore` carry the SFTPGo database (the admin and key hash) and `config/` (the key file and `bootstrap.json`) together, so they stay consistent; after a restore the key still works with no step.

## 4. Provisioning model

SFTPGo's database is a cache of what EasyFTP computes. Three mechanisms keep it correct.

| Mechanism | When | Role |
|---|---|---|
| **Lazy** | Every login (external auth) | Returns the full user JSON; authoritative for that session. `external_auth_cache_time` is 300 s (§2) |
| **Proactive** | Access-change pipeline ([permissions §5](permissions.md#5-lifecycle-propagation)) | `PUT /api/v2/users/{u}?disconnect=1` or `DELETE`, plus close connections, with a durable `sftpgo.resync(user)` job enqueued in the same tx. Every password change, suspension or deactivation **DELETEs** the SFTPGo user (wipes the stored password hash; drops sessions immediately, [spike Q10](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)) |
| **Drift detector** | Worker job (hourly) and on provider events | Lists SFTPGo users/folders, recompiles each from `authz`, diffs, repairs, and audits differences as `security.sftpgo.drift_detected`. Periodic comparison is the only detector for EasyFTP-made user changes: provider actions are not fired for external-auth user create/update or default-admin creation, so provider hook alerts cover only REST/admin-made changes ([spike Q13](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)) |

**Password hash in the SFTPGo DB.** SFTPGo stores a bcrypt hash of the last password accepted via external auth and validates locally within the cache window ([spike Q1](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)). This is a derived credential copy. Mitigations: the `sftpgo` DB has its own role, sits on the internal `db` network and is never exposed; credential changes and suspensions DELETE the user (above); the cache window bounds local validation. Phase 3 test: whether returning a random `password` in the user JSON prevents storing the client's password.

### 4.1 External-auth response (client user, two projects, one folder rule)

```json
{
  "status": 1,
  "username": "u-3f9c1a",
  "home_dir": "/data/homes/empty",
  "uid": 1000, "gid": 1000,
  "permissions": { "/": ["list"] },
  "virtual_folders": [
    {
      "name": "prj-7b1e0c52-...",
      "mapped_path": "/data/projects/7b1e0c52-.../files",
      "virtual_path": "/Riverside Tower",
      "quota_size": 107374182400,
      "quota_files": 0
    },
    {
      "name": "prj-a44d9e10-...",
      "mapped_path": "/data/projects/a44d9e10-.../files",
      "virtual_path": "/Harbour Bridge (HB)",
      "quota_size": 0,
      "quota_files": 0
    }
  ],
  "filters": {
    "denied_login_methods": ["publickey", "keyboard-interactive", "publickey+password", "publickey+keyboard-interactive", "TLSCertificate", "TLSCertificate+password"],
    "denied_protocols": ["FTP"],
    "max_upload_file_size": 10737418240,
    "allowed_ip": ["203.0.113.0/24"],
    "file_patterns": []
  },
  "external_auth_cache_time": 300,
  "description": "easyftp:user:3f9c1a2e-...",
  "additional_info": "{\"easyftp_user_id\":\"3f9c1a2e-...\",\"client_id\":\"c0d1...\",\"policy_rev\":42}"
}
```

Notes on the example:
- Per-directory permissions are expressed on the virtual path, e.g. `"/Riverside Tower": ["list","download","upload","overwrite","create_dirs","rename_files","rename_dirs","delete_files","delete_dirs","copy"]` and a narrowing entry `"/Riverside Tower/Contract Documents": ["list","download"]` from a folder rule ([permissions §3.3](permissions.md#33-folder-rules-optional-narrowing)). The `permissions` map holds these in the real payload; the example elides them for brevity. Permission names map per [permissions §3.1](permissions.md#31-atomic-file-permissions).
- `quota_size`/`quota_files` are per-virtual-folder; `0` means unlimited (project quota semantics in [storage §9](storage.md#9-quotas-and-usage)). EasyFTP remains the quota authority; the pre-upload hook enforces it (§6).
- `denied_login_methods` lists every method except `password`; `denied_protocols` is the complement of the user's `allowed_protocols` ([permissions §6](permissions.md#6-protocol-access-policy)). The hook also rejects based on the actual protocol (SSH/FTP/DAV; FTPS vs FTP is not distinguishable in the payload, see §2) in its own logic, not only via the returned user.
- `allowed_ip` is compiled from `ip_rules`. Never present: `create_symlinks`, `chmod`, `chown`, `chtimes`.
- `home_dir=/data/homes/empty` is read-only and empty, so a user with no grants sees an empty root.
- Failure: answer **403** (deny). **Never answer 200 with an empty body**: that logs in an existing user with ANY password ([spike Q1](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)). The response is always 200 plus full user JSON, or 403; enforced by a CI contract test. The app records `auth.login.failed` first (fail closed: no audit commit, no success).
- The SFTPGo folder objects (§4.3) must pre-exist: virtual folders are not auto-created, login fails if one is missing, and a hook-supplied `mapped_path` for an existing folder is ignored ([spike Q1](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)). They are created synchronously at project creation, ensured in the resync job and checked by the drift detector.

### 4.2 Virtual path naming

| Rule | Detail |
|---|---|
| Sanitisation | Display name is mapped to a cross-OS-safe segment: NFC; replace `/ \ : * ? " < > \|` and control characters with `-`; trim trailing dots/spaces; avoid Windows reserved names (append `_`); max 120 bytes. Same validator family as [storage §3.2](storage.md#32-name-validation) |
| Collisions | Case-insensitive collision between two granted projects appends the project code: `Name (CODE)`; if still colliding, the short id |
| Client users | `/<Project name>` for each granted project |
| Admins and privileged staff | `/<Client name>/<Project name>`; projects with no client under `/_Internal` |
| Known limitation | The client segment is a purely virtual directory (the empty home is read-only and has no such folder). SFTPGo 2.7.6 lists it in `/` and resolves every path below it, but a `readdir` of the segment itself (`ls "/<Client name>"`) answers "No such file". Use the full path (`ls "/<Client name>/<Project name>"`, `cd` straight to it, or a bookmark); this is SFTPGo behavior, not a permission problem (verified against 2.7.6, loopback stack, 2026-12-07). Unquoted names with spaces also need quoting in `sftp` itself. |
| Project rename | Only `virtual_path` changes (`mapped_path` is keyed by the immutable storage key). Affected users are resynced via the pipeline; live sessions on the old name are closed |
| Compilation | One function builds the "protocol view" (sorted, collision-resolved). Both login and every hook use that same compiled view (§5) |

### 4.3 SFTPGo folder object lifecycle

| Event | Action |
|---|---|
| Project created | `POST /api/v2/folders` `{name: "prj-<uuid>", mapped_path: "/data/projects/<uuid>/files"}` synchronously in project creation (a missing object breaks login); retried until success; ensure-exists again in the resync job |
| `mapped_path` | **Never updated.** The storage key is immutable ([storage §11](storage.md#11-project-lifecycle-on-disk)) |
| Project archived | Folder kept; permissions narrowed by `authz` at next compile |
| Project deleted | After the retention window and disk purge, `DELETE /api/v2/folders/prj-<uuid>` |
| Users | `username` is immutable; renaming a user creates a new SFTPGo user and deletes the old one (sessions closed). Usernames are generated or validated to the SFTPGo-safe charset |

### 4.4 Drift

The `provider` hook receives `add|update|delete` on `user|folder|admin|api_key...`. When `username` of the acting admin is not `easyftp-svc` (or the object is not in the expected set), the handler records `security.sftpgo.drift_detected` and the worker repairs from `authz`. The periodic job catches missed events and verifies the rendered `upload_mode=1`.

## 5. Hook endpoints

Served only by the **internal listener `:8081`**; Caddy has no route to it and the port is not published.

| Route | Caller | Sync? | Validates | Writes | Returns | On failure |
|---|---|---|---|---|---|---|
| `POST /internal/sftpgo/auth` | SFTPGo external auth | Yes | Credentials (argon2id account password), user + client status, lockout/throttle, protocol vs allowed, IP rules, admin protocol flag, audit store health | `auth.login.*` audit (same tx as session/throttle state); `protocol_sessions` row | User JSON (§4.1) | Deny with `403` (never 200-empty). Audit store down: deny (`403`; external auth is never retried) |
| `POST /internal/sftpgo/action` | `common.actions` | Yes (all) | Hook auth, idempotency, path mapping, authz re-check for `pre-*` | Per §6: audit events, `transfers`, `file_nodes` index, `trash_items`, `file_versions` | `200` empty; `403` on `pre-*` = deliberate deny; `503` = transient store failure | `pre-*`: deny (never 5xx for a policy decision). `upload`: `503` is retried 3x over ~14 s, then SFTPGo deletes the file (§6). Others: operation already applied, `503` only delays; witness log backfills |
| `GET /internal/sftpgo/connect` | `post_connect_hook` | Yes | Source IP vs global and per-user IP rules, protocol enabled, ban list. Fires per WebDAV request, before auth, with no username ([spike Q11](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)) | `security.connection.rejected` on denial (aggregated per [audit §8](audit-system.md#8-noise-control-without-losing-events)) | `200` / `403`; never `5xx` (retried, 14 s) | `403` when the decision is "deny"; in-memory O(1) lookup (IP rules) so it cannot fail on the store |
| `GET /internal/sftpgo/disconnect` | `post_disconnect_hook` | Async-tolerant | Hook auth | Closes `protocol_sessions` row with duration; `auth.session.ended` | `200` | Logged; worker sweeper closes orphans via `GET /api/v2/connections` |
| `POST /internal/sftpgo/provider` | `data_provider.actions` | No | Hook auth | `security.sftpgo.drift_detected` when the actor is not `easyftp-svc` (startup load by `__system__` excepted, §3) | `200` | Retry by drift job |
| `POST /internal/sftpgo/event` | Event Manager rules | No | Hook auth | `security.ip.blocked` (defender), others as added | `200` | Witness log still shows the ban; drift job lists bans via REST |

**Hook authentication.** Every request carries `X-EasyFTP-Hook: <secret>`, compared in constant time. The source address must be inside the sftpgo container's network (`backend`). A failure returns `403` and records `security.hook.rejected` (aggregated); the secret itself is never logged.

**Latency budget.** p99 < 50 ms per hook call. Hot lookups (user, compiled view, grant set) come from a small in-memory cache keyed by `security_stamp`/`policy_rev` and invalidated by the pipeline; the audit insert is the only mandatory DB round trip. Hook timeouts are in §11.

**Status code policy.** `200` = allow/recorded; `403` = deliberate deny (4xx is never retried); `503` = transient failure (audit store unavailable), which SFTPGo retries 3 times (+2, +6, +14 s, 4 deliveries) for pre-hooks, sync actions and post-connect ([spike Q1/Q4/Q11](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)). Never `5xx` for a policy decision; external auth is never retried.

**Idempotency.** Because of those retries every handler is idempotent. Each call is keyed by `(session_id, action, path, timestamp)` in a short-lived table; a repeat returns the stored response without a second event, version copy or trash move.

**Path mapping.** `virtual_path` is resolved to `(project, project-relative path)` by longest prefix over the **same compiled view** used at login (§4.2), then the app asserts the absolute `path` is under `/data/projects/<storage_key>/files` for that project. Any mismatch (no matching prefix, `..` after cleaning, path in another project, path outside the tree) returns deny and records `security.path.invalid`. For `rename`/`copy`, both `virtual_path` and `virtual_target_path` are mapped; cross-project rename is evaluated like §9 (how SFTPGo handles a rename across folder objects, copy+delete or refusal, is not covered by the spike: verify in Phase 3).

## 6. Per-action handlers

Common first step for every call: hook auth, idempotency, load user, map path. Protocol maps to `source` per [audit §7](audit-system.md#7-protocol-by-protocol-capture-plan). `status` 1 = ok, 2 = error, 3 = quota.

| Action | Checks | Writes | Response |
|---|---|---|---|
| `pre-upload` | Authz re-check (`upload`, or `overwrite` if target exists); project status; filename policy ([storage §3.2](storage.md#32-name-validation)) and case-collision check ([§3.3](storage.md#33-case-collision-policy)); project quota and disk-free threshold; max size; overwrite detection (target exists / truncate `open_flags`: 577 SFTP/FTP, 512 WebDAV): make a **reflink clone (FICLONE) when the filesystem supports it, else a full copy**, into `versions/<key>/<uuid>` BEFORE returning 200 (see below) | `transfers` `started`, audit `file.upload.started`, pending `file_versions` row | `200`, else `403` (`security.access.denied` for authz, otherwise a reason code); never 5xx for policy |
| `upload` | Maps status; reconciles with the `pre-upload` row | `transfers` terminal state, index upsert (path, size, mtime), audit `file.upload.completed`/`failed` (`interrupted` for status 2 with partial size), confirm `file_versions`, enqueue checksum/AV/preview jobs. FTP completions get `metadata.completeness="unverifiable"` | `200` only after the completion event is durably committed. Audit-store failure: `503` (3 retries over ~14 s absorb blips), then SFTPGo **deletes the target**, even on an overwrite, and the client gets an error (fail closed; the new file is visible at the target during the retries) ([spike Q4](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)). Never non-200 for any other reason: all validation is in `pre-upload` |
| `first-upload` | None (informational) | None (the first bytes are already implied by `started`); may set `in_progress` | `200` |
| `pre-download` | Authz (`download`); project status; AV quarantine flag (infected files denied) | `transfers` `started`, audit `file.download.started` | `200` / deny |
| `download` | Reconcile | `transfers` terminal state with `bytes_sent` from `file_size` (SFTPGo reports bytes read/sent, not delivered, and no total-size field; [spike Q3](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)). `file.download.completed` iff status=1 AND bytes_sent >= indexed file size; otherwise `file.download.interrupted` (outcome `partial`) with bytes_sent; `failed` for errors. Aborted WebDAV downloads report status=1, SFTP/FTP aborts status=2. Wording: "bytes sent by server", never "received by client" | `200` (failure has no effect) |
| `first-download` | None | None (optional `in_progress`) | `200` |
| `pre-delete` | Authz (`delete`); then **move** (rename, same filesystem) the target into `trash/<key>/<uuid>` | Pending `trash_items` (`deleted_via`), audit `file.deleted` attempt per [storage §6.2](storage.md#62-protocol-deletes) | `200`: SFTPGo logs "file deleted from the hook", skips its own removal, reports success and still fires `delete`. Move failure returns **403** (deny; never 5xx) ([spike Q5](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)) |
| `delete` | Reconcile; status | Remove node from index, finalize the trash item, audit `file.deleted` | `200` |
| `rename` | Already applied; verify both endpoints map into granted projects | Index move, audit `file.renamed`/`file.moved` (both projects if cross-project). WebDAV MOVE fires `rename`; MOVE with overwrite first fires `pre-delete`/`delete` of the target, so the overwritten target goes to trash ([spike Q7](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)) | `200` (cannot prevent) |
| `mkdir` | Already applied; name validity (violations audited `security.path.invalid`, flagged in the index) | Index insert, audit `folder.created` | `200` |
| `rmdir` | Already applied (empty directory) | Index delete, audit `folder.deleted` | `200` |
| `copy` | Already applied; both paths mapped | Index insert, audit `file.copied`. Only fires for SFTPGo-native copy; WebDAV COPY never fires it (see below) | `200` |
| `ssh_cmd` | Always deny; should never fire because `enabled_ssh_commands` is empty | `security.access.denied` severity `high` | non-200 |

Except for the failed-`upload` deletion, no post-hook failure (`download`, `rename`, `mkdir`, `rmdir`, `delete`, `copy`) changes the outcome: the change persists, the client sees success, and only retries delay it ([spike Q4](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)). They stay synchronous so the event is recorded before the client's reply when healthy; on audit-store failure return `503` and let the witness log backfill. "Fail closed" for these is only achievable via the kill switch.

**Overwrite versioning (pre-upload).** Hardlink versioning does not work: with `upload_mode=1` SFTPGo moves the existing file to the temp path at upload start (same inode) and truncates it, and a pre-upload **move** makes the upload fail ([spike Q8/Q9](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)). A pre-upload **copy** works, so the version is a reflink clone (XFS, btrfs) or a full copy before `200`. This copy is also the only protection of the original: an interrupted SFTP/WebDAV overwrite leaves the original gone, so the transfer reconciler **auto-restores the latest version** to the path when an overwrite ends with status=2 and nothing at the target (audit `file.version.restored`, source reconciler, `metadata.recovered=true`).
- XFS (reflink on by default in current `mkfs.xfs`) or btrfs is strongly recommended for the data root; `easyftp doctor` reports reflink support.
- On ext4 a full copy is made, bounded by `versioning.protocol_copy_max_bytes` (default 5 GiB). Above it the protocol overwrite is denied (`403`) with a message; policy option `allow_unversioned` permits it with audit `file.version.skipped`.
- The `http.timeout` of 60 s (§2) must cover the copy. Web overwrites keep rename-based versioning (no copy).

**Protocol-specific semantics.**
- **WebDAV COPY** never fires `copy`. It fires `pre-upload`(dst), `pre-download`(src), `upload`(dst), `download`(src), plus `mkdir` for collections and `pre-delete`/`delete` of the target on overwrite, all within ONE DAV session id. A DAV session containing both `pre-upload` and `pre-download` is classified as a COPY and recorded as `file.copied`/`folder.copied`, not a download plus upload ([spike Q2/Q7](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)).
- **WebDAV recursive DELETE:** per-file `pre-delete`+`delete` (trash move per file), `rmdir` per directory deepest-first, no collection-level event; the DAV session id is the `correlation_id`. Not atomic: a deny mid-way returns 403 but earlier items stay deleted (each audited). Folder restore = restore all trash items sharing that correlation id and path prefix ([spike Q6](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)).
- **FTP uploads:** an interrupted upload is committed at the target as complete (status=1), a stream-mode limitation that cannot be detected; completions carry `metadata.completeness="unverifiable"` and overwrites are protected by the version copy ([spike Q8](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)).
- **FTPS vs FTP:** indistinguishable in hook payloads (§2); source is `ftps` while plain FTP is disabled.
- **WebDAV denied GET:** a `pre-download` deny returns HTTP 200 with headers and 0 body bytes (no data leaked, audited); clients may show an empty/truncated-file error ([spike Q4](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)).

Where an action can be seen both from a hook and from the witness log, the log ingester reconciles on `(connection_id, virtual_path, action, time window)` (log `connection_id` equals hook `session_id`, [spike Q12](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)) and writes `source=reconciler` events only for unmatched entries ([audit §3](audit-system.md#3-capture-architecture)).

## 7. Web uploads

### 7.1 Server: tusd v2 embedded at `/uploads/`

Flow, state machine and staging layout are defined in [storage §5.1](storage.md#51-web-uploads-tus) and [audit §4.3](audit-system.md#43-pattern-c-reads-and-transfers-state-machine); this section adds the tus-specific details.

**tus metadata** (all validated, all untrusted):

| Key | Meaning |
|---|---|
| `project_id` | Target project |
| `parent_node_id` | Destination folder node (never a free-form path) |
| `filename` | Display name; validated per [storage §3.2](storage.md#32-name-validation) |
| `relative_path` | Folder uploads only: relative sub-path under the parent; every segment validated; no `..`, no absolute, no empty segments; intermediate folders created via `fs_intents` |
| `conflict` | `replace`, `keep_both`, `skip` ([storage §5.2](storage.md#52-conflict-policy)) |
| `client_mtime` | Optional last-modified, stored as metadata only |

**Pre-create hook (fail closed):** session and CSRF; authz (`upload`, plus `overwrite` for replace) on `(project, parent)`; declared `Upload-Length` against project quota, disk-free threshold and `max_upload_size`; name and extension policy; AV policy (if ClamAV is enabled and uploads must be scanned, the file is quarantined on finalize until clean per [storage §8](storage.md#8-quarantine-and-antivirus)); insert `transfers` row and `file.upload.started` in one tx. The upload ID is bound to the creating session and principal; possessing it grants nothing (I3).

**Chunking:** the client sends 32 MiB chunks by default (range 32-64 MiB, setting `uploads.chunk_mib`); Caddy and the app accept `PATCH` bodies up to the chunk size plus overhead. Chunk size trades request overhead against retry cost on a bad link.

**Finalize** (`post-finish`): `fs_intent finalize_upload` pending, rename from `staging/tus` to the final path (`NOREPLACE`, or versioned replace) through `os.Root`, then one tx updates index, writes `file.upload.completed`, marks the intent applied and enqueues checksum/AV/preview jobs. The file is never visible partially. Crash recovery is the intent reconciler ([audit §4.2](audit-system.md#42-pattern-b-filesystem-mutation-through-a-write-ahead-intent)).

**Cancellation:** tus `DELETE` by the owner removes the staging file and sets `cancelled` (`file.upload.cancelled`). **Abandoned:** the purge job in [storage §5.3](storage.md#53-abandoned-uploads) (default 24 h).

**Integrity:** the tus `checksum` extension (SHA-256 per chunk where the client supports it) is enabled; the full SHA-256 is computed in the finalize job and stored in the index.

### 7.2 Frontend upload manager

A single global store (outside the router tree) owns the queue, so navigation does not interrupt uploads.

| Aspect | Design |
|---|---|
| Library | `tus-js-client`, `chunkSize` set from settings, `retryDelays: [0, 1000, 3000, 5000, 10000, 30000]`, `removeFingerprintOnSuccess: true` |
| Queue persistence | IndexedDB: destination (project, folder node), file name, size, `lastModified`, tus upload URL, state, last error, conflict choice |
| Concurrency | 3 files at once by default (setting); chunks within a file are sequential |
| Controls | Pause, resume, cancel (tus `DELETE`), retry; automatic exponential backoff with jitter on network errors; no auto-retry on `403/404/413` (permanent) |
| Speed and ETA | Bytes over a 10-15 s moving window, smoothed; ETA hidden until the window has data |
| In-app navigation | Uploads continue; a persistent panel shows state; a `beforeunload` guard warns while uploads are active |
| Page refresh / browser restart | Browsers do not persist `File` objects. Restored entries show **"needs file re-selection"**; when the user picks the same file, the tus fingerprint (name, type, size, lastModified, endpoint) matches the stored upload URL and the client resumes from the server's `Upload-Offset` |
| One-click resume (Chromium) | Progressive enhancement: store `FileSystemFileHandle` in IndexedDB (File System Access API), re-request permission on resume; falls back to re-selection elsewhere (Firefox, Safari) |
| Folder uploads | `<input webkitdirectory>` and drag and drop via `DataTransferItem.webkitGetAsEntry()`; each file gets a `relative_path` that the client pre-validates (reject `..`, absolute paths, control chars, over-length) mirroring the server rules; the server remains authoritative |
| Memory | Never reads whole files: tus-js-client slices with `Blob.slice`, which streams from disk; no `FileReader` of full content; checksums, if computed client-side, are chunk-wise |
| Conflicts | Prompt per file with "apply to all"; chosen policy stored in tus metadata |

## 8. Web downloads and previews

| Topic | Design |
|---|---|
| Single file | `GET /api/v1/files/{id}/content`: authz, then `file.download.started` committed **before** the first byte ([audit §4.3](audit-system.md#43-pattern-c-reads-and-transfers-state-machine)); `http.ServeContent` over an `os.Root`-opened file wrapped in a counting writer; terminal event `completed`/`interrupted`/`failed` |
| Range requests | Supported (resume, video, pdf.js). Each range is a sub-request folded under a **preview grant** (short-lived, bound to session + node): one `file.previewed` event per view; plain downloads with `Range` log one transfer with `byte_range` |
| Bulk download | `POST /api/v1/projects/{id}/downloads` with a node list returns a streaming zip: `archive/zip` writer straight to the response, per-entry authz re-check, `Store` method for already-compressed types (jpg, png, zip, pdf, mp4, ...) else `Deflate`, Zip64 enabled, entries not visible to the user omitted silently; no temp file, no size buffer; one `file.download.bulk.*` transfer plus per-file events in metadata (aggregated) |
| Headers | `Content-Disposition: attachment; filename="<ascii-fallback>"; filename*=UTF-8''<RFC 5987 percent-encoding>`; `X-Content-Type-Options: nosniff`; `Content-Security-Policy: sandbox; default-src 'none'` on user content; HTML/SVG never rendered inline (see [security](security.md)); `Cache-Control: private, no-store` |
| Inline preview | Allowlisted types only (pdf via pdf.js, raster images, text); everything else is attachment |
| Large downloads | Caddy `reverse_proxy` with `flush_interval -1` (no response buffering), no `request_body` limits for `/uploads`, and read/write timeouts set long enough (§11); the app uses `http.ResponseController` to extend the per-request write deadline |
| Throttling | Optional per-connection rate limit (`downloads.max_mbps`, default off) |

## 9. Web copy, move, rename, delete

- All run through `fs_intents` ([audit §4.2](audit-system.md#42-pattern-b-filesystem-mutation-through-a-write-ahead-intent)); delete moves to trash by atomic rename ([storage §6.1](storage.md#61-web-deletes)).
- **Large folder copy** is a background job with a progress row (`jobs` + SSE/polling), a single parent intent, per-file intents batched, cancellable, and resumable after a crash (skips already-copied entries via the intent log). Copies are real copies (new inodes), never hardlinks, so a later overwrite of one cannot alter the other. Quota and disk-free are checked up front and during the job.
- **Rename/move within a project:** one `rename(2)` through `os.Root` (O(1) even for large trees); index paths updated in the same tx; node IDs preserved.
- **Cross-project move/copy** is allowed only when the subject has the needed rights in **both** projects: admin (or `files.access_all`), or grants providing `delete`+`rename` (move) or `copy`/`download` source plus `upload`/`create_dirs` destination. Both projects are checked through `authz`; a failure on either returns 404 for the project the user cannot see. A cross-project move is copy plus delete (storage keys differ, the same filesystem allows `rename` but node IDs and versions change); audit events are written for **both** projects (`file.moved` source side, `file.moved` destination side, linked by `correlation_id`).
- Name conflicts follow [storage §5.2](storage.md#52-conflict-policy); no silent overwrite.

## 10. Protocol user guidance (summary)

Full user documents arrive in Phase 6: `docs/user/ftp-sftp.md` and `docs/user/windows-webdav.md`. The UI generates per-user instructions and URLs from `EASYFTP_PUBLIC_URL` (hostname or IP, scheme and port as configured) and the enabled protocols.

| Protocol | Connection | Notes |
|---|---|---|
| SFTP | `host`:`2222`, username, password | Fingerprint shown in the UI |
| FTPS (explicit) | `host`:`21`, encryption "Require explicit FTP over TLS", passive mode | Plain FTP is refused; implicit FTPS on 990 only if enabled |
| WebDAV | `https://<host>/dav/` (`http://<ip>:<port>/dav/` in `http` mode) | Same port and certificate as the web UI. In `http` mode Basic auth is cleartext: prefer SFTP or `selfsigned` |

In IP, `selfsigned` and `http` modes FTPS uses a self-signed certificate generated by `easyftp init`; clients prompt to accept it (verify the fingerprint shown in the UI).

Recommended clients: WinSCP, FileZilla, Cyberduck, macOS Finder (WebDAV). Protocol uploads are atomic and **not resumable mid-file**; large files should use the web uploader ([storage §5.4](storage.md#54-sftpgo-uploads)). Plain **FTP/FTPS cannot detect an interrupted upload** (the partial file is committed as complete), so prefer SFTP or the web uploader for large files ([spike Q8](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)). Interrupted SFTP/WebDAV overwrites are repaired from the previous version automatically.

**Windows WebDAV mapping**
- Command: `net use Z: https://files.example.com/dav/ /user:USERNAME *` (prompts for the password), or Explorer "Map network drive" with "Connect using different credentials".
- The **WebClient** service must be running (set to automatic).
- **File size limit:** WebClient defaults to **50 MB**. Raise `HKLM\SYSTEM\CurrentControlSet\Services\WebClient\Parameters\FileSizeLimitInBytes` (DWORD, maximum `4294967295`) and restart WebClient. Error `0x800700DF` means this limit was hit.
- `BasicAuthLevel` matters only for plain HTTP. With HTTPS (`acme`, `selfsigned`, `external`) no change is needed. In `http` mode (D6) Windows refuses Basic auth over HTTP until `HKLM\SYSTEM\CurrentControlSet\Services\WebClient\Parameters\BasicAuthLevel` is set to `2` (DWORD) and WebClient restarted. That sends the password in cleartext, so recommend SFTP or `selfsigned` instead and use this only on a trusted LAN or VPN.

**Troubleshooting**
- "The network path was not found" or error 67: WebClient service stopped.
- Certificate error: the certificate must chain to a trusted CA (self-signed needs installation in the Windows trust store).
- Slow first connection: Windows proxy auto-detection; disable "Automatically detect settings" or exclude the host.
- Error `0x800700DF`: file larger than the WebClient limit (above).
- Office "file is locked" prompts: depends on WebDAV `LOCK` support in SFTPGo's WebDAV server and the client's behaviour **(verify LOCK support level in Phase 3)**.
- Stale access after an admin change: revocation is normally immediate because the SFTPGo user is deleted and sessions drop ([spike Q10](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)); only if the SFTPGo API is unreachable can cached credentials stay valid up to `external_auth_cache_time` (300 s) or `cache.users.expiration_time` (5 min).
- Downloading a file you are not allowed to read over WebDAV shows an empty or truncated file: a denied GET returns HTTP 200 with no body ([spike Q4](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)). Nothing is leaked and the attempt is audited.
- Large FTP upload interrupted but the file looks complete: FTP cannot signal an incomplete transfer; re-upload with SFTP or the web uploader and compare the checksum.
- `.sftpgo-upload.*` files visible in a listing: in-flight temp files; they are ignored by the web index and vanish when the upload ends.

## 11. Limits and timeouts

| Item | Default | Where set | Notes |
|---|---|---|---|
| Max file size (web) | 10 GiB | `uploads.max_file_size` | Enforced at tus create and by project quota |
| Max file size (protocol) | 10 GiB | `filters.max_upload_file_size` | Per-user compiled value |
| tus chunk size | 32 MiB (32-64) | `uploads.chunk_mib` | Caddy/app accept up to chunk plus overhead |
| tus abandoned purge | 24 h | worker | [storage §5.3](storage.md#53-abandoned-uploads) |
| SFTPGo `idle_timeout` | 15 min | `common.idle_timeout` | |
| Sync hook timeout (SFTPGo to app) | 60 s | `http.timeout` | Must cover the `pre-upload` version copy; budget for other hooks is still p99 50 ms |
| Hook retries | 3 (5xx only; +2, +6, +14 s; about 14 s total) | `http.retry_max` | Undocumented SFTPGo behaviour ([spike Q1/Q4/Q11](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)); 4xx and external auth never retried; handlers idempotent (§5) |
| Protocol overwrite copy cap | 5 GiB | `versioning.protocol_copy_max_bytes` | Applies only when reflink is unavailable (§6) |
| External-auth timeout | 5 s | `external_auth_hook` client | Argon2id verification dominates |
| WebDAV user cache | 5 min, 500 entries | `webdavd.cache.users` | SFTPGo default is unlimited |
| `external_auth_cache_time` | 300 s | user JSON | Fallback bound only; revocation is immediate via `DELETE` user. App-side verified-credential cache 60 s |
| Caddy read/write timeouts | `read_body` 0 (no limit) on `/uploads`; response write timeout disabled for downloads and `/dav` | Caddyfile `servers { timeouts }` | Per-chunk app deadline instead |
| App server timeouts | header 10 s; per-request deadlines extended via `ResponseController` for transfers | `serve` | |
| FTP passive ports | 50 ports (50000-50049) | `ftpd.passive_port_range` + compose | One port per concurrent data connection; budget about 50 simultaneous FTP transfers; each client typically uses 1-4; enlarge the range (and published ports) for more |
| `max_total_connections` / per host | 200 / 20 | `common.*` | Tune per site |
| Audit-store kill switch | seconds | [audit §4.4](audit-system.md#44-pattern-d-protocol-operations) | Closes all SFTPGo connections |
