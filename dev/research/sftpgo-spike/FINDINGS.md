# SFTPGo v2.7.6 verification spike: findings

Date: 2026-12-06. Image `ghcr.io/drakkan/sftpgo:v2.7.6` (commit 62ae9ba3), sqlite provider, local filesystem. Every answer is marked **VERIFIED** (observed on the running instance, with an evidence pointer) or **NOT TESTED**.

> Repository note: cleartext *test* passwords that the auth hook received were redacted in `captures/`, `evidence/` and `logs/` before commit (in-line substitution, so line numbers are unchanged). Runtime state (`data/`, `state/`, `certs/`, `testfiles/`) is git-ignored. Reproduce with `docker compose up -d` and `scripts/q*.sh`.

## Setup (common)

- `docker-compose.yml`: SFTPGo plus a stdlib Python hook receiver (`hooks/receiver.py`, UID 1000, shares `./data` mounted at `/srv/data`). All ports are bound to 127.0.0.1: SFTP 32022, FTP/explicit FTPS 32021 (passive 32100-32110), WebDAV 32080, REST 32081, receiver 32090. WebAdmin and WebClient are off.
- Configured through env vars: `upload_mode=1`, `setstat_mode=1`, all 13 `execute_on` actions, every non-pre action in `execute_sync`, external auth scope 1, keyboard-interactive off, post-connect, post-disconnect and provider hooks on, `http.retry_max=3` (default), debug JSON log in `logs/sftpgo.log`. `evidence/00-config-loaded.json` is the configuration SFTPGo logged as loaded. **`temp_path` was not set**, so temp files were created next to the target.
- The auth hook returns `status:1`, home `/srv/data/homes/<user>`, permissions `/`:[list] and `/Project A`:[list, download, upload, overwrite, delete, rename, create_dirs, copy], and folder `proj-a` mapped to `/srv/data/projects/a/files` at `/Project A`.
- The receiver logs every request to `captures/hooks.jsonl`; **the line number (L) is the evidence pointer**. Step markers have `kind:"mark"`. `evidence/hooks-by-step.txt` shows the same data grouped by step. Responses are switched through `control/control.json` (`scripts/ctl.py`).
- Clients: host curl, OpenSSH `sftp`/`ssh` with `sshpass`, and paramiko and lftp in a throwaway container. The quick tests were run twice (`scripts/rerun_for_evidence.sh`, output in `evidence/*-client-output.txt`) with identical results.

## Blockers and documentation gaps

1. A failed sync `upload` hook deletes the target even on an overwrite, so the previous content is lost too (Q4).
2. With `upload_mode=1`, an overwrite moves the existing file into the temp path at upload start (same inode, truncated):
   - an interrupted SFTP or WebDAV overwrite destroys the original;
   - an interrupted FTP overwrite commits the partial file;
   - hard-link versioning does not work (Q8, Q9).
3. Interrupted FTP uploads are committed as complete, with status=1 (Q8).
4. An aborted WebDAV download reports status=1, and `file_size` means bytes sent (Q3).
5. `execute_sync` only has an effect for `upload`, and that effect is deleting the file. Other sync hook failures are ignored (Q4).
6. 5xx hook responses are retried 3 times (about 14 s, 4 deliveries) for pre-hooks, sync actions and post-connect; 4xx is not retried; external auth is not retried. This is undocumented (Q1, Q4, Q11).
7. External auth returning 200 with an empty body logs in an existing user with any password (Q1).
8. Missing virtual folder objects are not auto-created; the login fails (Q1).
9. A WebDAV GET denied by pre-download returns HTTP 200 with 0 body bytes (Q4).
10. Failed logins are logged at debug level only (Q12).

## Q1. External auth

**Payload: VERIFIED.** `POST` JSON `{ip, keyboard_interactive:"", password, protocol, public_key:"", tls_cert:"", username}`.
- The password is in cleartext.
- `protocol` is `SSH` for SFTP, `FTP` for both FTP and FTPS (indistinguishable), and `DAV` for WebDAV.
- Existing users also get `user`, the full stored user including a bcrypt hash of the last accepted password: SFTPGo persists the client's password.
- No authentication header is sent.
- Evidence: `evidence/hook-payload-examples.jsonl`; L10, L13, L26, L30, L34. The FTPS `login` log line shows `encrypted:true`.

**Folder object missing: VERIFIED.** The login is rejected with `connection_failed "NOT NULL constraint failed: users_folders_mapping.folder_id"` (debug level) and no folder is created (L1-5, `evidence/q1-log-auth.jsonl`). It works once the folder is created through `POST /api/v2/folders` (L6-19). A hook-supplied `mapped_path` for an existing folder name is ignored; the stored folder wins (L20).

**Deny: VERIFIED.** For a new user and an existing user, on SFTP, FTP and WebDAV:
- 403, 500 and an empty username all deny: SFTP auth failure, FTP 530, WebDAV 401.
- The auth hook is not retried: 1 call per attempt.
- 200 with an empty body denies a new user but **allows an existing user even with a wrong password** (L122-128).
- Evidence: `evidence/q1-deny-client-output.txt`; L33-127.

**Caching: VERIFIED** (`evidence/q1-cache-counts.txt`).
- Without `external_auth_cache_time`: one hook call per WebDAV request (5 of 5) and per SFTP login (3 of 3).
- With 60 s: 1 call for 5 WebDAV requests and 0 for the next 10; 1 call for 3 SFTP logins. A wrong password inside the window is rejected locally without a hook call (L210).
- When the hook starts denying:
  - Without a cache, the denial is immediate (L212).
  - With a 60 s cache, the user keeps working until 60 s after the last hook-approved login (`evidence/q1-cache-expiry-wd2.txt`).
  - Activity does not extend the window: with 900 s, logins were allowed through +14 min and denied from +15 min (`evidence/q1-cache-long-ext.txt`).
- post-connect fires per WebDAV request.

**Implication.**
- Never return 200 with an empty body.
- Pre-create folders through REST.
- Protect the hook endpoint.
- The cache time is the revocation delay; otherwise call DELETE user or connection.

## Q2. Action payloads (VERIFIED, `evidence/q2-action-examples.jsonl`)

`POST` JSON fields:
- Always present: `action, username, path` (real filesystem path)`, virtual_path, fs_provider, status, protocol, ip, session_id, timestamp` (ns).
- Optional: `target_path`/`virtual_target_path` (rename, copy), `file_size` (omitted when 0), `elapsed` (ms, omitted when 0), `open_flags` (pre-upload only).
- No error text and no `role` or `metadata`.
- `open_flags`: 577 for an SFTP or FTP overwrite, 512 for a WebDAV overwrite, 1089 for FTP APPE.

`session_id` formats: `SFTP_<sshConnId>_<n>` (stable per session), `SSH_<id>_<n>` for SSH commands, `FTP_0_<n>`, and `DAV_<xid>` (new per request).

Example (L267): `{"action":"upload","username":"alice","path":"/srv/data/projects/a/files/q2-sftp.txt","virtual_path":"/Project A/q2-sftp.txt","file_size":14,"fs_provider":0,"status":1,"protocol":"SFTP","ip":"172.20.0.1","session_id":"SFTP_8015…_1","timestamp":1796587778627938759,"elapsed":1}`

Notes:
- `first-upload` and `first-download` fire once per user lifetime (user fields `first_upload`/`first_download`).
- The SFTP `copy-data` extension is unsupported; `copy` fires only through `sftpgo-copy` (L295). REST and WebClient copy are NOT TESTED.
- `ssh_cmd sha256sum` also fires pre-download and download.
- FTP APPE reported the final size (28) although 14 bytes were sent (L385-390).
- Actions carry no authentication header.

## Q3. Download `file_size` (VERIFIED)

`file_size` is bytes read or sent by SFTPGo; it is neither the file size nor what the client received.

| Case (1 MiB unless stated) | Client got | file_size | status |
|---|---|---|---|
| WebDAV Range 0-99 | 100 | 100 | 1 |
| SFTP `-r 0-99` | 100 | 400 | 1 |
| FTP `-r 0-99` | 100 | 229376 / 196608 | 2 |
| WebDAV kill -9, 1 MiB | ~303 KB | 1048576 | 1 |
| FTP kill -9, 1 MiB | ~303 KB | 1048576 | 1 |
| SFTP kill -9, 1 MiB | 307200 | 444800 | 2 |
| **WebDAV kill -9, 50 MiB** | 3.1 MB | 13271040 / 11501568 | **1** |
| SFTP kill -9, 50 MiB | 3.1 MB | 3420000 / 3390000 | 2 |
| FTP kill -9, 50 MiB | 3.1 MB | 9437184 / 12648448 | 2 |

The payload has no total-size field, and the `Download` log line for an aborted WebDAV download is info with no error. Evidence: `evidence/q3-client-output.txt`, `q3b-client-output.txt`, `q3-log-download-lines.jsonl`; L412-498 and L1060-1140. FTP ABOR via lftp is NOT TESTED (certificate refused).

**Implication.** Audit "bytes sent", not "delivered"; completeness needs a comparison against the known size.

## Q4. Hooks returning 500 (VERIFIED, `evidence/q4-client-output.txt`, `q4-log-excerpts.jsonl`, L547-741)

Every 500 was retried 4 times (+0, +2, +6, +14 s); a 403 was not retried (L731).

| Hook = 500 | SFTP | WebDAV | Persisted |
|---|---|---|---|
| pre-upload | Permission denied | 403 | no |
| upload, new file | `close remote: Failure` | 405 | deleted (visible at the target during the retries) |
| upload, overwrite | Failure | 405 | **target deleted; old and new content lost** |
| pre-download | Permission denied | **200 with headers, 0 bytes** (curl 18) | n/a |
| download | full file, no error | 200 full | n/a |
| rename | no error | 201 | **yes** |
| mkdir | no error | 201 | **yes** |
| delete | no error | 204 | **yes** |
| pre-delete | Permission denied | 403 | no |
| rmdir | no error | 204 | **yes** |
| copy (`sftpgo-copy`) | "OK" | WebDAV COPY does not call `copy` | **yes** |

The log shows "atomic upload completed, rename ..." *before* the upload hook, then "giving up after 4 attempt(s)".

**Implication.**
- Only pre-hooks can gate an operation.
- Never fail the upload hook.
- Use 4xx for a deliberate deny.
- The receiver must be idempotent.

## Q5. pre-delete trash (VERIFIED, `evidence/q5-q6-client-output.txt`, `q5-q6-log-excerpts.jsonl`, L759-775)

When the hook moves the file and returns 200:
- SFTPGo logs "file deleted from the hook", skips its own removal and reports success: SFTP OK, WebDAV 204, FTP OK.
- **`delete` still fires**, with `file_size`.
- 200 without a move lets SFTPGo delete the file itself; a non-200 denies.

The pattern is viable.

## Q6. WebDAV DELETE of a non-empty collection (VERIFIED, L746-788, `evidence/q6b-client-output.txt`, L1286-1288)

- Depth-first: pre-delete and delete per file, rmdir per directory (deepest first, including empty directories).
- No collection-level event and no pre-hook for directories.
- Trash mode works per file.
- With a pre-delete deny: 403 at the first denied file, but entries already processed stay deleted. The operation is not atomic.

## Q7. WebDAV COPY and MOVE (VERIFIED, L327-364)

- MOVE fires a single `rename` (file or collection). With overwrite: pre-delete and delete of the target, then rename.
- COPY never fires `copy`. A file copy fires pre-upload(dst), pre-download(src), upload(dst), download(src). A collection copy also fires mkdir. With overwrite, pre-delete and delete of the target come first.

## Q8. Interrupted 50 MiB upload, kill -9 (VERIFIED, `evidence/q8-client-output.txt`, `q8b-client-output.txt`, `q8-log-excerpts.jsonl`, L790-835 and L1190-1240)

- The temp file `.sftpgo-upload.<xid>.<name>` is in the target directory and users can see it during the upload (SFTP listing, PROPFIND). `temp_path` was unset.
- New file, SFTP or WebDAV:
  - `upload` with status=2, no `file_size`;
  - temp file deleted, nothing at the target;
  - the bytes received appear only in a log message.
- New file, FTP: `upload` with **status=1 and `file_size`=15728640, partial file committed**.
- Overwrite:
  - the original disappears from its path at upload start;
  - after the kill, SFTP and WebDAV leave **the original gone**;
  - FTP replaces it with the partial data (status=1).

**Implication.** Atomic mode does not protect existing files. Consider `temp_path` outside the user tree (NOT TESTED) and copy-versioning.

## Q9. Hard-link versioning (VERIFIED: fails, `evidence/q9-client-output.txt`, `q9b-client-output.txt`)

- After the overwrite the target keeps the same inode, so the hard link holds the new content (v2) on SFTP, WebDAV and FTP.
- A pre-upload move makes the upload fail (SFTP "No such file", WebDAV 409, FTP 550; no target).
- A pre-upload **copy** works: the version holds v1 and the target holds v2.

## Q10. REST API (VERIFIED, `evidence/q10-api.txt`, `q10-log-excerpts.jsonl`)

- Auth: JWT from `GET /api/v2/token` with basic auth, sent as Bearer. An API key (`X-SFTPGO-API-KEY`) also works after `PUT /admin/profile {"allow_api_key_auth":true}` and `POST /apikeys {"scope":1,"admin":"admin"}`.
- `GET /connections`, then `DELETE /connections/{id}`: the session closes immediately.
- `PUT /users/{u}?disconnect=1` on a hook user returns 200 and drops the session.
- `DELETE /users/{u}` with an open SFTP session drops it immediately. The next login re-creates the user (new id, `first_upload` reset).
- `PUT /quotas/folders/{name}/usage?mode=add|reset` works.

## Q11. post-connect and post-disconnect (VERIFIED, L9-14, L947-957, `evidence/q11-log-excerpts.jsonl`)

- post-connect: `GET ?ip=&protocol=SSH|FTP|DAV`, before authentication, with no username or timestamp.
- post-disconnect: `GET ?ip=&protocol=SFTP|FTP&username=&connection_duration=ms`, not fired for WebDAV.
- A 403 rejects the connection: SFTP banner failure, FTP 500 greeting, WebDAV 403. A warn line is logged.
- A 500 is retried 4 times (14 s) before the rejection.

## Q12. Logs (VERIFIED, `evidence/q12-log-line-examples.jsonl`, `q12-correlation.txt`)

- `login` (info): ip, username, method, protocol, connection_id, client, encrypted. The connection_id is the SSH bare id (session_id without the `SFTP_` prefix and `_n` suffix), equals the FTP session_id, and is absent for DAV.
- `connection_failed`: client_ip, username, login_type, protocol, error, at **debug level only**.
- `Upload`/`Download`: info on success, error with `error` on failure. Fields: local_addr, remote_addr, elapsed_ms, size_bytes, username, file_path, virtual_path, connection_id, protocol, ftp_mode. A failed upload logs `size_bytes=0`.
- `Rename/Remove/Mkdir/Rmdir/Copy/SSHCommand`: info, with paths, target paths, size, elapsed, ssh_command, connection_id, protocol.
- All 120 action hooks acknowledged with 200 matched a log line with `connection_id == session_id` and the same `virtual_path`.

## Q13. Provider actions (VERIFIED)

- `POST /provider?action=add|update|delete&object_type=&object_name=&username=&ip=&timestamp=`, with the object JSON as body, without the password (`has_password:true`).
- Seen for: REST user add, update and delete (L930, L932, L934); folder add (L7, L16); the `disconnect=1` PUT; admin profile update with `__self__` (L944); API key add (L945).
- **Not posted** for external-auth create or update (L935-942), nor for the default-admin creation at startup.

## Not tested

FTP ABOR (lftp refused the self-signed certificate) · REST/WebClient copy · `temp_path` outside the user tree · a hook endpoint with authentication or a signature (no auth header is sent by default; header injection via SFTPGo's `http.headers` config is untested).
