# Storage Architecture

Status: **Phase 1 proposal, updated after the SFTPGo spike** (evidence: [dev/research/sftpgo-spike/FINDINGS.md](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)). Behaviour referenced as "spike Qn" is verified. Items still marked *NOT TESTED* (SFTPGo honouring `temp_path` for virtual-folder overwrites, `filters.ftp_security`) are Phase 3 contract tests.
Related: [database](database.md) · [audit-system](audit-system.md) · [file-transfer](file-transfer.md) · [sftpgo-assessment](sftpgo-assessment.md) · [security](security.md) · [permissions](permissions.md) · [overview](overview.md) · [docker deployment](docker-deployment.md)

## 1. Principles

| # | Principle | Consequence |
|---|---|---|
| 1 | **Explicit host bind mounts, not named volumes.** | Operators see, back up and restore plain directories. Paths are configurable (`DATA_ROOT`, default `/srv/easyftp/data`). |
| 2 | **Filesystem is authoritative for content and existence; the Postgres index is authoritative for identity, attribution and metadata.** | A file exists if the filesystem says so. Who uploaded it, its stable ID, checksum and scan state live in `app.file_nodes`. Disagreements are resolved by reconciliation ([§4](#4-file-index-and-reconciliation)), never by trusting the index over the disk. |
| 3 | **Directory names are opaque UUIDs.** | `projects/<storage_key>/files/` uses `projects.storage_key`, never the project name or code. Renaming a project or re-parenting it under another client moves no data. |
| 4 | **One filesystem for the whole data root.** | `rename(2)` is atomic only within a filesystem: the protocol trash move, web renames and reflink clones (versions) cannot cross filesystems. staging, projects, trash, versions and quarantine must share one mount. |
| 5 | **All file-touching containers run as one UID:GID (default 1000:1000), umask 027.** | No ownership drift between app, worker and SFTPGo. |

### 1.1 Preflight check

`easyftp doctor` and the `serve`/`worker` startup both run the same checks. A failure of a **must** check refuses to start (or, for `doctor`, exits non-zero).

| Check | Method | Level |
|---|---|---|
| Single filesystem | `stat(2)` `st_dev` of `projects/`, `trash/`, `versions/`, `quarantine/`, `staging/tus/`, `staging/sftpgo-tmp/` all equal | must |
| Same-FS move and reflink capability | `rename(2)` probe into `trash/`; attempt `FICLONE` of a probe file from `staging/` into `versions/`, clean up; report `reflink` or `full-copy` | move: must; reflink: report (ext4: warn that protocol overwrites are full copies, bounded by `versioning.protocol_copy_max_bytes`, see [§7.1](#71-when-a-version-is-created); XFS or btrfs strongly recommended) |
| Atomic rename works | rename across `staging/` to `projects/` probe directory | must |
| Writable by process UID | create/delete probe file in each directory | must |
| SFTPGo `upload_mode` = 1 | read SFTPGo configuration via REST/config; see [§5.4](#54-sftpgo-uploads) and [§7.3](#73-hardlink-caveat) | must |
| SFTPGo symlink mode off, `temp_path` on same `st_dev` | config + `stat` | must |
| Mount is a real bind mount (not an overlay of container layer) | compare `st_dev` with container root | must |
| Filesystem supports inode numbers | `st_ino` non-zero and stable across restart | warn (index uses inode for rename detection) |
| Free space / free inodes | `statfs(2)` | warn below threshold ([§9](#9-quotas-and-usage)) |
| Case sensitivity | probe `a`/`A` creation | informational (affects [§3.3](#33-case-collision-policy)) |

Network filesystems (NFS, SMB) are *not supported* in v1: inode stability, rename and reflink semantics, and directory mtime behaviour are not reliable enough for the reconciliation design. `doctor` warns when `statfs` reports one.

## 2. Layout

```
${DATA_ROOT}/                      (/srv/easyftp/data, mounted at /data in app, worker, sftpgo)
├── projects/<storage_key>/files/  live tree
├── trash/<storage_key>/<trash uuid>
├── versions/<storage_key>/<version uuid>
├── quarantine/<uuid>
├── staging/
│   ├── tus/                       tusd filestore (upload + .info files)
│   └── sftpgo-tmp/                SFTPGo temp_path for upload_mode=1 (`.sftpgo-upload.*` names are ignored by the index)
├── homes/empty/                   read-only empty SFTPGo home
├── branding/                      logo/favicon variants
└── previews/                      derived thumbnail/preview cache
/srv/easyftp/postgres            PG data (not in DATA_ROOT)
/srv/easyftp/backups
/srv/easyftp/logs/sftpgo         SFTPGo JSON logs (ingested by worker)
/srv/easyftp/config              secrets, TLS certs, SFTPGo config
```

| Path | Purpose | Writers | Visible to protocol users? | Backup class |
|---|---|---|---|---|
| `projects/<key>/files/` | Live project content | app (web ops), worker (restore, finalize), sftpgo (protocol ops) | **Yes**, only here: each granted project is an SFTPGo virtual folder mapped to this path | **Critical** |
| `trash/<key>/<uuid>` | Deleted files and folders awaiting purge | app, worker (purge, restore), sftpgo hook link created by app | No | **Critical** (deleted data is still customer data and restorable) |
| `versions/<key>/<uuid>` | Previous contents of overwritten files | app, worker | No | **Critical** |
| `quarantine/<uuid>` | Infected files, held for admin review | worker | No | Class: critical-optional (config: exclude infected files from backup, default exclude) |
| `staging/tus/` | In-flight web uploads | app (tusd) | No | **Derived**: never back up; loss only interrupts uploads |
| `staging/sftpgo-tmp/` | In-flight protocol uploads | sftpgo | No | **Derived**: never back up |
| `homes/empty/` | SFTPGo home placeholder | none (read-only, created by `init`) | Appears empty at `/` | Derived |
| `branding/` | Logo variants | app | No (served by app/Caddy) | Critical for convenience; originals also recoverable from re-upload |
| `previews/` | Thumbnail/preview cache | worker, app | No | **Derived**: rebuildable ([§10](#10-derived-data)) |
| `/srv/easyftp/postgres` | Database files | postgres | No | Via `pg_dump`/base backup, not file copy of live dir |
| `/srv/easyftp/backups` | Backup output | worker/CLI | No | n/a |
| `/srv/easyftp/logs/sftpgo` | SFTPGo JSON logs | sftpgo | No | Derived once ingested; retain per ops policy |
| `/srv/easyftp/config` | Secrets, certs, SFTPGo config | `easyftp init`, operator | No | **Critical** (encrypted backup; secrets never in plain-text backup) |

Backup consequence: a complete restore needs `projects/`, `trash/`, `versions/`, `branding/`, the `easyftp` database and `config/`. Trash entries are moved files and versions are independent files (reflink clones share extents on XFS/btrfs but are separate inodes), so backup tools need no hardlink awareness; tools that do not understand extents store reflinked data in full, so backups are merely larger. Backups of `projects/` and `versions/` taken at different instants can disagree with the index; the post-restore reconciliation ([§4.4](#44-periodic-full-scan)) repairs this and records it.

## 3. Path handling and name rules

### 3.1 Safe file access

- Every EasyFTP file operation (web, API, worker) goes through **`os.Root`** (Go 1.24+), opened once per project at `projects/<key>/files/` (and separately for `trash/`, `versions/`, `quarantine/`, `staging/`). `os.Root` rejects `..` escapes and symlinks that resolve outside the root. No code path calls `os.Open(filepath.Join(...))` on user-influenced strings; a lint rule (`forbidigo`) enforces this in `internal/storage`.
- Cross-root moves (live → trash, staging → live) are `link`/`rename` between two `os.Root` handles resolved by the storage package, not by string joining. Because `os.Root` has no cross-root rename, the storage package uses `renameat`-style operations on directory file descriptors opened through each root, behind one reviewed function. *Exact API to be confirmed in Phase 3 against the pinned Go release; a fallback is opening the data root with `os.Root` and using relative paths through it, since all roots share one filesystem.*
- API paths are **canonical project-relative paths**: leading `/`, `/` separators, no trailing slash (except root), no empty/`.`/`..` segments. `file_nodes.path` and `folder_rules.path` use this exact form. Clients address nodes by ID where possible; paths are accepted at the edges (WebDAV/SFTP are path-based by nature).
- The project directory is *never* derived from user input, only from `projects.storage_key`.

### 3.2 Name validation

Applied to every segment on web/API create, rename, move, upload and in the SFTPGo `pre-upload` hook (the only pre-hook for creation; there are no pre-rename or pre-mkdir hooks).

| Rule | Detail |
|---|---|
| Unicode normalisation | NFC. Web input is normalised before storing and before collision checks. Names that arrive via protocols in another form (macOS clients often send NFD) are *accepted* on disk but reported by the reconciler; the index stores the NFC form plus the raw on-disk bytes when they differ. |
| Forbidden characters | NUL, all C0/C1 control characters, `/`, `\` (SFTPGo >= 2.7.1 treats backslash as a path separator, so a backslash in a name is a traversal-class risk), and the Unicode bidi override/isolate characters (U+202A–202E, U+2066–2069). |
| Forbidden segments | `.` and `..` (also after NFC and whitespace trimming) |
| Trailing characters | Name must not end in a space or `.`; must not begin with a space |
| Windows reserved | `CON PRN AUX NUL COM1`–`COM9 LPT1`–`LPT9`, case-insensitive, with or without extension (`con.txt` rejected) |
| Windows-hostile characters | `< > : " \| ? *` |
| Length | Max **255 bytes** (UTF-8) per segment; max **4096 bytes** per full project-relative path; max depth 64 |
| Empty | Rejected |

**Policy per entry point**

| Entry point | Behaviour |
|---|---|
| Web/API | Rejects all of the above with a specific error (`name_invalid`, with the violated rule). |
| SFTPGo `pre-upload` hook | Rejects names that violate any rule it can see (it gets `virtual_path` and `path`). Returns non-200, so the client sees permission denied; the denial is audited. |
| SFTP/FTP/WebDAV mkdir, rename, copy | **Cannot be blocked** (post-only events). A protocol client can therefore create a directory or rename a file to a name that web would reject (Windows-hostile characters, trailing dot, reserved names). Control characters, `/` and NUL cannot be expressed by the protocols; backslash handling depends on the SFTPGo version *(unverified for FTP/WebDAV; spike)*. |
| Reconciler | Flags such nodes: index row gets `name_issue` metadata *(column to add; Phase 3)*, audit event `file.change.detected` severity `notice`, and the web UI marks them "name not portable". They remain accessible; the web UI offers rename. Nodes with names that are unsafe for the **web** (control chars, bidi) are hidden from non-admins until renamed and are reported as `warning`. |

Documented trade-off: we reject at the edge we control and detect at the edges we do not, instead of rejecting by proxying every protocol operation.

### 3.3 Case-collision policy

The data root is on a case-sensitive Linux filesystem, but clients are often Windows/macOS (case-insensitive) and WebDAV clients assume case-insensitivity.

- Web, API and the `pre-upload` hook **reject** a new name that collides case-insensitively (after NFC and Unicode case folding) with an existing sibling, unless the exact same name is being replaced (then the replace/keep-both/skip policy of [§5.2](#52-conflict-policy) applies).
- Renames, mkdirs and copies made through protocols cannot be prevented. If `Report.pdf` and `report.pdf` end up in one folder, the reconciler detects the pair (lazy listing check and full scan), emits `file.change.detected` severity `warning` with both node IDs, and the UI shows a collision badge. Both remain accessible by ID; no automatic rename occurs.
- The `(project_id, path)` unique constraint is case-sensitive; collision detection is a query on `lower(name)` within `parent_id` run at write time and by the reconciler.

### 3.4 Symlinks

- **Never created**: SFTPGo users never receive `create_symlinks`; SFTPGo symlink handling is configured off; web/API has no symlink operation.
- **Never followed** by EasyFTP: `os.Root` refuses escapes, and the storage package opens leaf files with `O_NOFOLLOW` semantics and `lstat` for listing. A symlink inside a project tree is never resolved into an index row's content.
- **Reported**: any symlink found by the reconciler (including hardlink-count anomalies on directories, device nodes, FIFOs, sockets) is a **security event**: audit `security.symlink.detected` severity `critical`, the entry is excluded from the index and from downloads, and admins are notified. Symlinks appear only through host-level tampering or an SFTPGo misconfiguration, so each is treated as an incident.

## 4. File index and reconciliation

`app.file_nodes` ([database §4.3](database.md#43-file-index)) is an **index**: it exists to give stable IDs, attribution, search and fast paginated listings. It can always be rebuilt from the filesystem (losing only attribution and IDs for the rebuilt entries), and it is never trusted over the filesystem about existence.

### 4.1 Update paths

| Path | Trigger | How the index is updated |
|---|---|---|
| (a) Web/API operations | User action in EasyFTP | Filesystem op is wrapped in an `fs_intent`; on success the **index update and the audit event commit in one transaction** ([audit-system §4.2](audit-system.md)). |
| (b) SFTPGo hook events | `common.actions` sync hooks (`upload`, `rename`, `mkdir`, `rmdir`, `delete`, `copy`) | Handled in the app's internal listener; index + audit in one tx. See below. |
| (c) Lazy directory reconciliation | A directory is listed | Cheap check; re-sync one directory if it changed. |
| (d) Periodic full scan | Nightly and on demand | Detects out-of-band changes; fixes index; audits. |
| (e) Async checksum | After upload | SHA-256 stored; duplicate report. |

**(b) Hook semantics**

| Event | Index effect |
|---|---|
| `upload` (status ok) | Upsert by `(project_id, path)`: new node, or update size/mtime/inode on overwrite, keeping `node_id`. `scan_status='pending'`, enqueue checksum + AV jobs in same tx. |
| `rename` | **Node ID is kept**: update `name`, `path`, `parent_id`; subtree path prefix update for directories. Matched by inode where available. |
| `copy` | **New node IDs** for the copy (and for every descendant for directories). Source nodes unchanged. |
| `mkdir` / `rmdir` | Insert / remove dir node (rmdir of a non-empty dir does not occur; SFTPGo reports it per directory). |
| `delete` | Node removed from the live index; `trash_items` row finalised from the move made at `pre-delete` ([§6.2](#62-protocol-deletes)). |
| any with status error | No index change; the filesystem is re-checked for the path (idempotent resync of that entry). |

**(c) Lazy per-directory reconciliation.** On listing, the backend `lstat`s the directory and compares its `mtime` (and entry count from `getdents`, which is bounded by the directory's own size) against the indexed snapshot (`max(fs_mtime)` of the directory node and child count). If equal, serve from the index. If different, read the directory entries, diff them against the indexed children (name, size, mtime, inode) and apply the changes in one transaction before answering. Cost is bounded to one directory per request; it never recurses. Directory mtime changes when entries are added, removed or renamed, but **not** when a file's contents change in place. Content modifications (rare with `upload_mode=1`, possible by host-level edits) are therefore caught by the full scan, or by comparing child `mtime`/`size` during the diff when the directory is re-read.

**(d) Periodic background full scan.** Singleton worker job (advisory lock), nightly at a configurable quiet hour and on admin request (`easyftp fs scan [--project]`). Walks each project with `os.Root`, IO-throttled (default: at most N entries/s and N concurrent `lstat`, adjustable; yields when the web request rate is high *(tuning in Phase 3)*), resumable from a checkpoint in `app.ingest_checkpoints`. For each difference it fixes the index and audits:

| Finding | Index action | Audit |
|---|---|---|
| New entry not in index | Insert node, `created_via='reconciler'`, `created_by` NULL | `file.change.detected` `source=reconciler`, severity `warning` |
| Indexed entry missing on disk, no matching inode elsewhere | Remove node | same |
| Missing at path A, same inode (and size) appears at path B | Treated as **rename/move**: keep node ID, update path | same, with `previous_value`/`new_value` |
| Same path, different inode | Content replaced out-of-band: update node, reset `sha256`, `scan_status='pending'`; the old content is not recoverable unless a version exists | same |
| Same path, same inode, different size/mtime | Content modified in place: update, reset checksum and scan | same |
| Symlink, special file | Excluded | `security.symlink.detected` `critical` ([§3.4](#34-symlinks)) |
| Non-portable name, case collision | Flag | `notice` / `warning` ([§3](#3-path-handling-and-name-rules)) |
| Orphans in `trash/`, `versions/`, `staging/` | See [§6](#6-trash), [§7](#7-versioning), [§5](#5-uploads-storage-flow) | respective events |

Events from a single scan are aggregated per project and directory (one event with a count and an attachment manifest for large batches) to avoid flooding the audit log after, for example, a restore from backup.

**(e) Checksums and duplicates.** After an upload completes, a worker job streams the file from disk and stores `sha256` in the index (and in `file_versions` for versioned content). Duplicate detection is **report-only**: a project-level report groups nodes with equal `(size_bytes, sha256)`; no automatic deduplication or deletion. Files modified out-of-band get their checksum recomputed by the next job.

### 4.2 Why not inotify as the primary mechanism

| Concern | Detail |
|---|---|
| Watch limits | One watch per directory; `fs.inotify.max_user_watches` and kernel memory limit large trees, and the limit is a **host** setting that containers inherit and cannot reliably raise. |
| Lost events | Queue overflow (`IN_Q_OVERFLOW`) drops events silently; a full rescan is then required anyway. |
| No attribution | inotify does not say who or via which protocol; hooks already provide that. |
| Gaps | Events are lost across process restarts and while the worker is down; bind mounts and some filesystems restrict coverage. |
| Complexity | Recursive watch bookkeeping for new directories has races. |

Therefore: hooks for attributed changes, lazy per-directory checks for freshness, nightly scans for completeness. inotify/fanotify may be added later as an **optional accelerator** that merely triggers earlier per-directory reconciliation; correctness never depends on it.

### 4.3 Concurrency

- The **filesystem operation is the arbiter**: an operation succeeds or fails there first (e.g. `link`/`renameat2(RENAME_NOREPLACE)` to detect name collisions); the index follows.
- Index updates are **idempotent upserts keyed by `(project_id, path)`** with an inode check: if the row exists with a different inode, the row is updated as a replacement rather than rejected; if the row is missing but the entry exists, it is inserted. Replaying a hook payload or an `fs_intent` after a crash therefore converges.
- Pending `fs_intents` older than a threshold are resolved at startup and by the worker: inspect the filesystem, mark `applied` or `recovered`, and complete the index/audit transaction.
- Concurrent web and protocol operations on one path may produce either order; the final state is whatever the filesystem holds, and the reconciler corrects the index and emits the events the hooks did not.

### 4.4 Periodic full scan

(Detailed in [§4.1(d)](#41-update-paths).) A scan is also run automatically after the preflight detects that the data root was restored or remounted (`st_dev`/boot marker file changed), and after a restore from backup.

## 5. Uploads storage flow

### 5.1 Web uploads (tus)

```mermaid
sequenceDiagram
  participant C as Browser (tus-js-client)
  participant A as app (tusd)
  participant S as staging/tus
  participant P as projects/<key>/files
  participant DB as Postgres
  C->>A: POST create (Upload-Length, name, conflict choice)
  A->>DB: authz + quota + name validation + audit file.upload.started (fail closed), transfers row
  A->>S: create upload file
  C->>A: PATCH chunks (resumable)
  A->>S: append
  A->>DB: fs_intent finalize_upload (pending)
  A->>P: renameat2 (staging -> final path, same FS, NOREPLACE or versioned replace)
  A->>DB: tx: index upsert + audit file.upload.completed + fs_intent applied + enqueue checksum/AV/preview jobs
```

- The temporary file never appears in the visible tree; the final rename is atomic, so readers see the whole file or nothing.
- If the process dies between rename and the DB tx, the pending `fs_intent` plus the reconciler complete the record on restart (the file exists, so the filesystem is the arbiter).
- Details of tus configuration, chunking and checksums: [file-transfer](file-transfer.md).

### 5.2 Conflict policy

The client chooses at upload time (per file, or "apply to all"). The default is configurable (`prompt`).

| Choice | Behaviour |
|---|---|
| **Replace** | The existing file becomes a version ([§7](#7-versioning)); the new file takes the path; node ID is kept. Requires the overwrite permission ([permissions](permissions.md)). |
| **Keep both** | New file is stored as `name (1).ext`, `name (2).ext` … (first free; collision check is case-insensitive per [§3.3](#33-case-collision-policy)). New node ID. |
| **Skip** | The upload is discarded; transfer ends `cancelled` with reason `skipped_conflict`. |

Protocol uploads have no prompt: an upload to an existing name is a replace and requires overwrite permission in the user's folder profile; otherwise the `pre-upload` hook denies it.

### 5.3 Abandoned uploads

The worker purges tus uploads in `staging/tus/` with no activity for **N hours** (default 24, configurable) and their `transfers` rows (`state=interrupted`→`cancelled`), writing audit `file.upload.abandoned` with bytes received. Orphan `.info`/data files without a `transfers` row are removed by the same job.

### 5.4 SFTPGo uploads

SFTPGo is configured with `upload_mode = 1` (atomic: write to a temporary file, then rename to the final path on success) and `temp_path=/data/staging/sftpgo-tmp` on the same filesystem. With `temp_path` unset, SFTPGo creates `.sftpgo-upload.<id>.<name>` temp files **in the target directory**, visible in SFTP/WebDAV listings ([spike Q8](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)). Whether SFTPGo honours `temp_path` for virtual-folder overwrites is **NOT TESTED** (Phase 3 contract test). Regardless, the index, the web listing and downloads **ignore `.sftpgo-upload.*` names**.

- A failed or interrupted **new-file** upload deletes the temp file; nothing partial is visible at the real path. **Overwrites are not safe**: with `upload_mode=1` SFTPGo moves the existing file to the temp path at upload start (same inode) and truncates it, so an interrupted SFTP/WebDAV overwrite leaves the original gone ([spike Q8](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)). The only protection is the pre-upload version copy ([§7.1](#71-when-a-version-is-created)); the transfer reconciler **auto-restores the latest version** to the path when an overwrite ends with `status=2` and nothing is at the target (audit `file.version.restored`, source `reconciler`, `metadata.recovered=true`).
- **FTP/FTPS:** an interrupted upload is committed at the target as complete (`status=1`; FTP stream-mode limitation, undetectable). FTP upload completions carry `metadata.completeness="unverifiable"`; overwrites are protected by the version copy; user docs recommend SFTP or the web for large files.
- **Upload hook failure** ([spike Q4](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)): `upload` is the only sync post-hook whose failure has an effect: SFTPGo **deletes the target** (even on an overwrite, so old and new content are lost; the new file is visible at the target during retries). Policy: return 200 only after the completion event is durably committed; on audit-store failure return **503** (SFTPGo retries 3 times over about 14 s, absorbing blips), after which the file is deleted and the client gets an error (fail closed). The version copy lets the reconciler restore the previous content. Never return non-200 from `upload` for any other reason: all validation happens in `pre-upload`.
- **Trade-off:** protocol uploads **cannot be resumed mid-file**. `upload_mode=2` (resume support) would write under the real name and expose partial files to other users and to the AV scanner. We choose integrity over resume. Large-file users are pointed to the web (tus) uploader, which resumes.
- Stale files in `staging/sftpgo-tmp/` (crashed SFTPGo) are removed by the worker after a grace period (default 24 h) and the removal is audited as `file.upload.abandoned` with `source=reconciler`.

## 6. Trash

### 6.1 Web deletes

1. `fs_intent op=delete` is written (pending).
2. The file or directory is `rename`d from `projects/<key>/files/<path>` to `trash/<key>/<trash uuid>` (single atomic move, even for large trees).
3. In one transaction: `trash_items` row (`original_path`, `kind`, `size_bytes`, `storage_key`, `purge_after`), node(s) removed from `file_nodes`, audit `file.deleted` (or `folder.deleted`), intent `applied`.

Directory trash keeps the whole subtree intact under one trash ID; the subtree's nodes are re-created on restore (new IDs for descendants unless the index snapshot is retained; *decision for Phase 3: keep descendant `node_id`s in the trash item's `params` so restore preserves them*).

### 6.2 Protocol deletes

SFTPGo's `delete` action fires *after* unlink only in the post-event; the file is gone by then. So:

Verified ([spike Q5](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)): the `pre-delete` hook can perform the delete itself.

1. `pre-delete` hook (sync): the app authorises the delete, then **moves** (`rename(2)`, same FS) the file to `trash/<key>/<trash uuid>`, writes a `trash_items` row (`deleted_via=sftp|ftp|webdav`), and returns 200. (The earlier hardlink-into-trash idea is dropped: the move is verified and simpler.)
2. SFTPGo logs "file deleted from the hook", skips its own removal and reports success to the client.
3. SFTPGo **still fires** the `delete` hook: it finalises the `trash_items` row, removes the node from the index and writes audit `file.deleted`.
4. **Failure handling:** if the `delete` event is never observed (timeout window, default 5 min), the reconciler checks `trash/` and the original path and confirms from the filesystem (file in trash, nothing at the path) or removes a stale pending row.
5. If the move fails (e.g. cross-FS misconfiguration, permissions), the hook returns **403** (deny; never 5xx, which SFTPGo would retry): we do not allow a delete we cannot make recoverable (configurable: `trash.fail_mode = deny | allow_unrecoverable_audited`; default `deny`).

**Folder deletes via protocols** arrive as per-file `pre-delete` + `delete` events followed by `rmdir` events, deepest first. SFTP clients recurse themselves; **WebDAV recursive `DELETE` behaves the same** ([spike Q6](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)): per-file events (the trash move works per file), `rmdir` per directory, no collection-level event, and one DAV session id per request, used as `correlation_id`. It is **not atomic**: a deny mid-way returns 403 but earlier items stay deleted (each audited). A WebDAV MOVE with overwrite fires `pre-delete`/`delete` for the target first, so an overwritten target also goes to trash ([spike Q7](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)).

Each protocol-deleted file restores to its original path, but a protocol folder delete yields many `trash_items`; the UI groups them by `correlation_id` as one "deleted folder" entry. **Folder restore** restores all trash items sharing that correlation id and path prefix.

### 6.3 Restore

| Option | Behaviour |
|---|---|
| Original path | If the parent exists and the name is free: rename back, restoring node ID where retained. |
| Chosen folder | User picks another folder they may write to. |
| Parent missing | Recreate the parent chain (audited `folder.created`) or require choosing a folder (default: require choice). |
| Name conflict | Offer **keep both** (`name (restored).ext`, then numbered) or **replace** (existing becomes a version). Never silently overwrite. |

Restore runs through an `fs_intent op=restore`; it sets `trash_items.restored_at`, re-inserts nodes, and audits `file.restored` in one tx. Restore requires `delete` at the original location, or `files.access_all` ([permissions](permissions.md)); client users can restore only what they may delete in that folder.

### 6.4 Retention and purge

- Default retention **30 days** (`settings.retention.trash_days`, per-project override). `purge_after` is set at deletion time.
- The purge job removes `trash/<key>/<uuid>` and sets `purged_at`, one audit event per item (`file.purged`, `source=worker`); bulk runs add an aggregate event with a manifest attachment. Admins can purge early (audited, requires `files.access_all`).
- Trash **counts toward project storage usage**, shown separately ([§9](#9-quotas-and-usage)).
- Orphans: a file in `trash/` without a `trash_items` row (and not within the 5-minute pending window) is reported as `file.change.detected` and left for admin decision; rows whose file is missing are marked `purged_at` with an audit warning.

## 7. Versioning

### 7.1 When a version is created

| Overwrite source | Mechanism |
|---|---|
| Web "replace" (tus finalize with replace) | Old file is **renamed** from the live path into `versions/<key>/<version uuid>`; the new file is renamed into the live path; one tx writes `file_versions` row, index update and audit `file.version.created` + `file.upload.completed`. |
| Protocol overwrite | `pre-upload` detects an overwrite (target exists / truncating `open_flags`: 577 SFTP/FTP, 512 WebDAV) and makes a **reflink clone (`FICLONE`) when the filesystem supports it, else a full copy** into `versions/<key>/<version uuid>`, records a `file_versions` row, **before** returning 200 ([spike Q8/Q9](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)). The `upload` hook confirms the version row; if the upload fails and the target is intact, the reconciler removes the unused copy and row. |
| Out-of-band overwrite | Not preserved (the old content is gone); detected and audited ([§4.1(d)](#41-update-paths)). |

**Why a copy:** it is the **only protection of the original**. With `upload_mode=1` SFTPGo moves the existing file to the temp path at upload start and truncates it, so an interrupted SFTP/WebDAV overwrite leaves the original gone ([spike Q8](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)). The transfer reconciler **auto-restores the latest version** to the path when an overwrite ends with `status=2` and nothing is at the target (audit `file.version.restored`, source `reconciler`, `metadata.recovered=true`); the same restore covers an `upload`-hook failure that makes SFTPGo delete the target ([§5.4](#54-sftpgo-uploads)).

**Filesystem and copy cost.** **XFS (reflink, default in current `mkfs.xfs`) or btrfs is strongly recommended** for the data root: the clone is instant and shares extents. `easyftp doctor` reports reflink support ([§1.1](#11-preflight-check)). On ext4 a full copy is made, bounded by `versioning.protocol_copy_max_bytes` (default 5 GiB). Above the cap the protocol overwrite is **denied (403)** with a message, unless the policy option `allow_unversioned` is set, in which case it proceeds and is audited as `file.version.skipped`. The `pre-upload` hook timeout must cover the copy (SFTPGo http client timeout of at least 60 s; see [docker deployment](docker-deployment.md)). A pre-upload *move* is not an option: it makes the upload fail. Web overwrites keep rename-based versioning (no copy).

### 7.2 Retention and restore

- Defaults: keep the **last 10 versions** and/or **90 days** (`settings.retention.version_keep_count`, `version_keep_days`); whichever rule is configured to keep more wins by default (`any`/`all` selectable). `purge_after` is set per version.
- Purge job deletes expired version files, sets `purged_at`, audits `file.version.purged`.
- Versions count toward project usage.
- **Restore version:** the chosen version becomes the new current file; the current content first becomes a new version (so nothing is lost); node ID unchanged; audit `file.version.restored` with source/target version IDs. Restore uses a reflink/copy, not a move, so the version stays listed (as a version of its own right) until retention.
- Deleting a node moves its versions with it conceptually: versions remain tied to `node_id`/trash item and are purged with the trash item or by their own retention, whichever is later.

### 7.3 Hardlink caveat

**Hardlink versioning does not work** ([spike Q8/Q9](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)): with `upload_mode=1` SFTPGo moves the existing file to the temp path at upload start (same inode) and truncates it, so a version hardlink would be truncated together with the live file. Versions are therefore independent copies (reflink or full copy, [§7.1](#71-when-a-version-is-created)) and trash uses a move ([§6.2](#62-protocol-deletes)). Reflink extent sharing is copy-on-write and safe.

Safeguards:
- `easyftp doctor` and the `serve`/`worker` startup check refuse to run (or, for `serve`, refuse to enable protocol access) if the SFTPGo configuration is not `upload_mode=1`.
- The drift detector alerts if SFTPGo configuration changes (data-provider hook plus periodic check).
- The full scan verifies version files: a `versions/` file with `st_nlink > 1`, a size different from `file_versions.size_bytes`, or a checksum that no longer matches raises `security.integrity.mismatch` severity `critical`.

## 8. Quarantine and antivirus

ClamAV is optional (`clamav` compose profile). When disabled, `scan_status='skipped'`.

1. After upload completion (web or protocol, via `upload` event/finalize), a job is enqueued in the same tx as the index update. `scan_status='pending'`.
2. The worker streams the file from disk to clamd using **INSTREAM** over TCP, in chunks. Files larger than the configured limit (`av.max_scan_bytes`, which must not exceed clamd `StreamMaxLength`) are `scan_status='skipped'` with audit `file.scan.skipped` (policy option: treat oversize as `error`, hold).
3. **Clean:** `scan_status='clean'`, audit `file.scan.completed`.
4. **Infected:** the file is moved (rename within the same FS) to `quarantine/<uuid>`; the index records `scan_status='infected'` and the node is removed from live listings (a tombstone row stays visible to admins with signature name); audit `security.malware.detected` (severity `critical`) and `security.file.quarantined`; notifications to admins and the uploader; share links pointing at it are blocked. For protocol uploads the file disappears after the fact; the client sees it vanish, which is documented.
5. **Error:** `scan_status='error'`, retried with backoff; alert after N failures. clamd unreachable does not block uploads unless the hold policy is on.

**Policy "hold downloads until clean"** (setting, default on when ClamAV is enabled):

| Surface | While `scan_status` is `pending` or `error` |
|---|---|
| Web/API downloads, previews, shares | Blocked for client users and staff with "pending" message; **admins can override** per file with an explicit confirm, audited as `file.download.override_scan` |
| Protocols | `pre-download` hook returns non-200 (the hook has the path and can look up the node) |
| Zip bulk download | Pending files excluded and listed in the manifest |

Quarantine release (false positive) is an admin action: moved back to the original path (or chosen folder), `scan_status='skipped'` with `admin_released`, audited. Quarantined files are purged after retention (default 30 days) with audit.

## 9. Quotas and usage

**Usage definition** (per project):

`usage = live_bytes + trash_bytes + versions_bytes`, reported **separately** in the UI and API. `quarantine` is reported to admins as a fourth line. Usage is computed from index `size_bytes` per stored object (logical size); reflink-shared extents are not deduplicated in the figure, so physical use on XFS/btrfs can be lower than reported. Usage is maintained incrementally in a `project_usage` summary (updated in the same tx as the change) and recomputed during the full scan.

| Enforcement point | Web/API | Protocols |
|---|---|---|
| Limit | `projects.quota_bytes` (NULL = unlimited) | same |
| Check | **Exact**: at tus create using declared `Upload-Length` against `quota - usage - reserved`; reservation held for the transfer's life | **Soft**: `pre-upload` hook denies when `usage >= quota` (the hook cannot know the final size for streaming protocols; `file_size` is 0 for uploads in the pre event) |
| Overshoot | none | one in-flight upload per connection can exceed quota; the next `pre-upload` denies. Overshoot is bounded by concurrent uploads × size, documented as a soft limit. |
| In-transfer hard limit | n/a | **Optional:** SFTPGo virtual-folder quota (`quota_size`) can cut a transfer mid-stream. The folder-usage endpoint `PUT /api/v2/quotas/folders/{name}/usage?mode=add\|reset` exists ([spike Q10](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)), so EasyFTP can sync its usage into the folder's counters and set `quota_size`; accuracy and races with trash/versions accounting are checked in Phase 3. Default off. |

**Global disk threshold.** Uploads are refused through both paths when free space on `DATA_ROOT` is below the configured floor (default **5%** of the filesystem or a configured absolute bytes value, whichever is larger; also a free-inode floor). The check uses `statfs(2)` cached for a few seconds. Web returns a clear error before `Upload-Length` bytes are accepted; protocols are denied in `pre-upload`. Crossing the threshold raises a system notification and audit `system.disk.low` (once per crossing, not per refused upload). Downloads, deletes and trash purge continue.

**Warnings.** At 80%, 90% and 100% of a project quota, notifications go to project admins (and the primary client contact if configured) through the notification centre and email outbox, once per threshold per rising crossing, with audit `project.quota.warning`. The same thresholds apply to the global disk.

## 10. Derived data

| Data | Location | Rebuild | Control |
|---|---|---|---|
| Thumbnails (images only; other types show their file-type icon) and previews (image, PDF, text) | `previews/<node id>/<variant>` keyed by `(node_id, sha256, variant)` | Regenerated on demand or by worker from the live file | LRU eviction at a size cap (default 5 GiB, configurable), TTL for unused entries; never backed up |
| Branding variants (logo sizes, favicon, apple-touch) | `branding/<asset uuid>` + `app.branding_assets` | Re-derived from the stored `original` variant | Originals count as critical; variants as derived |

Image decoding runs under the decode-bomb limits in [security](security.md); a preview failure never affects the file. Preview cache entries are keyed by checksum, so an out-of-band content change invalidates them naturally. Previews of files with `scan_status` `pending`/`infected` are not generated under the hold policy.

## 11. Project lifecycle on disk

| Stage | On disk | Index / SFTPGo |
|---|---|---|
| **Create** | `mkdir projects/<storage_key>/files` (mode 0750, owner service UID); also pre-create `trash/<key>`, `versions/<key>` | `projects` row + audit in one tx; SFTPGo folder object `prj-<uuid>` with `mapped_path=/data/projects/<key>/files` created via REST (queued retry; drift detector corrects). Grants compile into user records ([sftpgo-assessment](sftpgo-assessment.md)). |
| **Rename project / change client** | **Nothing moves** (UUID directory names) | Only `projects.name`/`code`/`primary_client_id`; SFTPGo user records rewritten so virtual paths update |
| **Archive** | **No move.** Content stays in place | `status='archived'`; authz makes it read-only or hidden (`archived_mode`); SFTPGo users rewritten with read-only/no folder; uploads, edits and shares blocked. Quota and retention continue; unarchive is instant. |
| **Soft delete** | Whole project dir moved: `projects/<key>` → `deleted/<key>` (new top-level directory, same FS); `trash/<key>` and `versions/<key>` left in place | `status='deleted'`, `deleted_at`; SFTPGo folder object removed; shares revoked; audit `project.deleted`. Restorable by admin until retention expires. |
| **Hard purge** | After retention (default 90 days, configurable), purge job removes `deleted/<key>`, `trash/<key>`, `versions/<key>`, previews | Audit `project.purged` with byte/file counts and final manifest hash; index rows deleted or reduced to tombstones; audit history is retained per [audit-system](audit-system.md). Requires explicit admin capability and, by default, a second confirmation. |

`deleted/` joins the layout above as a **critical** backup path, not visible via protocols. The preflight also checks that it shares `st_dev`.

**Capacity reporting.** The worker keeps per-project and per-client rollups (`live`, `trash`, `versions`, `quarantine`, file count, largest files, growth over 30/90 days) in `project_usage` (updated incrementally, verified by the nightly scan). The admin dashboard shows per-project usage against quota, per-client totals (sum over `primary_client_id`, and shared projects shown separately to avoid double counting), the top consumers, derived-data size, and global `DATA_ROOT` free space with a days-to-full projection from the 30-day trend. Clients see only their own project usage and quota.
