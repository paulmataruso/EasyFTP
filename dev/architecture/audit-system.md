# Audit System

Status: **Phase 1 proposal**. This is the core accountability subsystem, not an activity feed.
Related: [database §5](database.md#5-schema-audit) · [file-transfer](file-transfer.md) · [sftpgo-assessment](sftpgo-assessment.md) · [security](security.md) · [storage](storage.md)

## 1. Guarantees

| # | Guarantee | Scope |
|---|---|---|
| G1 | **No unaudited mutation through EasyFTP.** Every state change made by the web UI, the API, share links or the worker commits *together with* its audit event, or not at all. | Web, API, share, worker |
| G2 | **No unaudited data access through EasyFTP.** File content is not served until a `*.started` event is durably committed. | Web download, preview, share download |
| G3 | **Protocol operations are recorded synchronously** while the audit store is healthy. Transfers and deletions are **denied** when it isn't (fail closed). | SFTP, FTP/FTPS, WebDAV |
| G4 | **Protocol operations that can't be pre-empted** (rename, mkdir, rmdir, copy) are recorded synchronously when healthy, and **eventually** from SFTPGo's own log when not. The kill switch bounds that exposure to sessions already open. | SFTP, FTP/FTPS, WebDAV |
| G5 | **Every transfer reaches a terminal state:** completed, failed, cancelled, interrupted, or unknown with a reason, even if a process dies mid-transfer. "Completed" is never inferred from a request alone. Protocol downloads count as completed only if the server sent every byte, and FTP upload completions are flagged *unverifiable* ([sftpgo-assessment L17–L18](sftpgo-assessment.md#5-limitations-and-mitigations)). | All channels |
| G6 | **Records are append-only and tamper-evident.** Any modification, deletion, reordering or insertion of sealed events is detected by verification. | All events |
| G7 | **No secrets in the audit trail.** No passwords, tokens, cookies, share tokens, TOTP codes or keys. | All events |

What is **not** guaranteed, stated plainly:

- Someone with root on the host, or PostgreSQL superuser, can delete or rewrite rows. Signed checkpoints make that detectable. **External anchoring** of checkpoints, or streaming events to an independent sink, makes it detectable even against root for everything up to the last anchor.
- Directory *listing* over protocols (PROPFIND, LIST, readdir) is not audited, because SFTPGo exposes no hook for it. Web listings are not audited either, by design: they are reads of metadata, high in volume and low in value. Content reads are always audited.
- A successful login means *credential verification* succeeded. WebDAV is stateless and SFTPGo caches authenticated WebDAV users, so there is no one-to-one "login per WebDAV request" ([§7](#7-protocol-by-protocol-capture-plan)).

## 2. Event model

An event is a typed, versioned record (DDL in [database §5](database.md#5-schema-audit)).

| Field group | Fields | Notes |
|---|---|---|
| Identity | `id` (UUIDv7), `recorded_at` (DB clock, µs), `occurred_at` (source clock, µs; raw ns in `metadata.source_ts_ns`) | Both clocks are kept; NTP is required on the host. |
| Classification | `event_type`, `category`, `outcome` (`success`/`failure`/`denied`/`partial`/`unknown`), `severity` | `event_type` is `domain.object.action`. |
| Actor | `actor_type` (`user`/`share_link`/`anonymous`/`system`), `actor_user_id`, `actor_username`, `actor_kind`, `actor_role` | Username is denormalised so events stay readable after the user is deleted. |
| Scope | `client_id`, `project_id` | Always set when the object belongs to a project; this drives client and project timelines. |
| Object | `object_type`, `object_id`, `object_name`, `object_path`, `target_path` | Paths are project-relative. Move and copy also set `target_path`. |
| Change | `previous_value`, `new_value` (jsonb) | Diffs of *settings and entities*, with secrets redacted by type (see §9). |
| Origin | `source` (`web`/`api`/`share`/`sftp`/`scp`/`ftp`/`ftps`/`webdav`/`worker`/`system`/`cli`/`reconciler`), `source_ip`, `user_agent`, `session_ref`, `request_id`, `correlation_id`, `transfer_id` | `session_ref` is the session's **ID**, never its token. For protocols it is SFTPGo's `session_id`. |
| Result | `failure_reason` | Machine code plus short text, e.g. `quota_exceeded`, `permission_denied`, `client_disconnected`. |
| Extra | `metadata` (jsonb), `schema_version` | Typed per event_type in Go. Unknown keys are rejected at write time. |

### 2.1 Event catalogue

Each event type is declared once in Go, with its required fields, category, default severity and whether clients may see it. The writer rejects events that don't match their declaration.

| Category | Event types |
|---|---|
| **auth** | `auth.login.succeeded` · `auth.login.failed` · `auth.protocol_session.started` · `auth.protocol_session.ended` (SFTP/FTP(S)/WebDAV connect and disconnect hooks) · `auth.logout` · `auth.session.expired` · `auth.session.revoked` · `auth.password.changed` · `auth.password.reset.requested` · `auth.password.reset.completed` · `auth.mfa.*` (reserved — MFA deferred, D3) · `auth.app_password.*` (reserved — MFA deferred, D3) · `auth.account.locked` · `auth.account.unlocked` |
| **account** | `account.user.created` · `.updated` · `.activated` · `.suspended` · `.reactivated` · `.deactivated` · `.deleted` · `account.user.role.changed` · `account.user.protocols.changed` · `account.user.password.reset_by_admin` · `account.user.password.set_by_admin` · `account.invitation.sent` · `.accepted` · `account.client.created` · `.updated` · `.suspended` · `.reactivated` · `.archived` · `.deleted` · `account.team.member.invited` · `.updated` · `.suspended` · `.reactivated` · `.removed` · `account.team.access.changed` · `account.client.master.transferred` · `account.admin.master.transferred` |
| **project** | `project.created` (also written when a client master creates a project: actor is the master, value has `created_by_client: true`) · `.updated` · `.archived` · `.unarchived` · `.deleted` · `.purged` · `project.grant.added` · `.changed` · `.revoked` · `project.quota.changed` · `project.quota.warning` · `project.sharing.changed` |
| **file** | `file.upload.started` · `.completed` (`metadata.disposition` = `created`/`replaced`) · `.failed` · `.cancelled` · `.abandoned` · `file.download.started` · `.completed` · `.failed` · `.interrupted` · `file.download.bulk.started` · `.completed` · `.failed` · `file.previewed` · `file.deleted` (to trash) · `file.restored` · `file.purged` · `file.renamed` · `file.moved` · `file.copied` · `file.version.created` · `file.version.restored` · `file.version.purged` · `file.scan.completed` · `file.scan.skipped` · `file.download.override_scan` (admin releases an unscanned file) · `file.change.detected` (out-of-band, reconciler) · `file.office.opened` · `file.office.saved` · `file.office.save_failed` · `file.conversion.requested` · `.completed` · `.failed` · `file.signature.requested` · `.viewed` · `.signed` · `.declined` · `.canceled` (PDF signing; the signer is an anonymous actor, named by the address the link was sent to) · `file.encrypted_share.requested` · `.opened` · `.failed` · `.revoked` (Email Encrypted; the recipient is anonymous) |
| **folder** | `folder.created` · `.deleted` · `.restored` · `.renamed` · `.moved` · `.copied` · `folder.permissions.changed` |
| **share** | `share.link.created` · `.updated` · `.revoked` · `.expired` · `.accessed` · `.password.failed` · `.locked` · `share.email_otp.sent` · `.verified` · `.failed`. Downloads and uploads *through* a link are `file.download.*` and `file.upload.*` with `actor_type=share_link`. |
| **admin** | `admin.settings.changed` (with `metadata.section`: protocols, security, upload, email, storage, retention, antivirus, backup, session, audit, transport, sharing) · `admin.branding.changed` · `admin.staff_role.created` · `.changed` · `.deleted` · `admin.ip_rule.changed` |
| **security** | `security.access.denied` · `security.path.invalid` · `security.path.traversal_attempt` · `security.auth.failures.aggregated` · `security.ratelimit.triggered` · `security.ip.blocked` · `security.malware.detected` · `security.file.quarantined` · `security.file.released` · `security.sftpgo.drift_detected` · `security.insecure_transport` (plain-HTTP mode active; at startup and daily) · `security.weak_password_bootstrap` (initial admin created with a policy-violating password; http mode only) · `security.symlink.detected` · `security.integrity.mismatch` (stored checksum/size ≠ disk) · `security.hook.rejected` · `security.suspicious_activity` · `security.kill_switch.activated` · `.deactivated` |
| **system** | `system.job.started` · `.completed` · `.failed` (cleanup, retention, scan, integrity, backup, thumbnailing, reconciliation) · `system.trash.purged` · `system.versions.purged` · `system.backup.completed` · `.failed` · `system.notification.sent` · `.failed` · `system.sftpgo.resynced` · `system.startup` (metadata includes the transport mode) · `system.shutdown` · `system.restore.reconciled` · `system.disk.low` |
| **audit** | `audit.accessed` (once per admin session) · `audit.exported` · `audit.verification.completed` · `audit.checkpoint.anchored` · `audit.archive.created` · `audit.partition.dropped` · `audit.settings.changed` |

`*.started` / `*.completed` / `*.failed` pairs share one `transfer_id`. Multi-step operations, such as a bulk delete of 40 items, share one `correlation_id`: one parent event plus one event per item.

## 3. Capture architecture

```mermaid
flowchart TB
  subgraph Channels
    W[Web UI / REST API]
    SH[Share links]
    WK[Worker jobs]
    SG[SFTPGo: SFTP · FTP/FTPS · WebDAV]
  end
  subgraph App["EasyFTP app (Go)"]
    SVC[Domain services]
    AW["audit.Writer<br/>(validate · redact · canonicalise · content_hash)"]
    HK["Hook endpoints (internal listener)<br/>external-auth · actions · connect/disconnect · provider"]
  end
  subgraph Worker
    SEAL[Sealer + checkpoint signer]
    TR[Transfer reconciler]
    LI[SFTPGo log ingester / reconciler]
    FR[FS index reconciler]
    VER[Verifier · archiver · anchor]
  end
  DB[(PostgreSQL<br/>audit.events)]
  LOG[[SFTPGo JSON log<br/>bind-mounted]]
  EXT[(External anchor / SIEM<br/>optional)]

  W --> SVC
  SH --> SVC
  WK --> SVC
  SVC -->|same transaction| AW
  SG -->|sync HTTP hooks| HK --> AW
  SG -->|writes| LOG --> LI
  AW --> DB
  LI -->|missing events only| AW
  TR -->|terminal states for dangling transfers| AW
  FR -->|out-of-band changes| AW
  DB --> SEAL --> DB
  SEAL --> VER --> EXT
```

There are five capture channels. Each has a defined correctness role.

| Channel | Captures | Role |
|---|---|---|
| **In-process writer** | Everything initiated by web, API, share links and worker | Primary. Atomic with the mutation. |
| **SFTPGo sync hooks** | Logins, connects and disconnects, every file operation over every protocol | Primary for protocols. Synchronous; pre-* hooks can deny. |
| **SFTPGo log reconciliation** | Upload/Download transfer lines, Rename/Remove/Mkdir/Rmdir/Copy command lines, login lines | **Witness.** Fills any event whose hook didn't land (audit store outage, app crash). A gap it fills is itself a `warning`-severity signal. |
| **Transfer reconciler** | Transfers stuck in `started`/`in_progress`/`finalizing` | Drives every transfer to a terminal state (G5). |
| **FS reconciler** | Changes found on disk that no channel reported | Records `file.change.detected` for changes outside every channel, such as edits on the host. |

## 4. Atomicity and failure handling

### 4.1 Pattern A: DB mutation + audit in one transaction

Used for accounts, projects, grants, settings, branding and shares, i.e. everything that lives only in PostgreSQL.

```go
err := db.InTx(ctx, func(tx pgx.Tx) error {
    prev, err := projects.Get(ctx, tx, id)                 // previous value
    next, err := projects.Update(ctx, tx, id, patch)        // mutation
    return audit.Record(ctx, tx, audit.ProjectUpdated(actor, prev, next)) // same tx
})   // commit = both, rollback = neither → fail closed by construction
```

`audit.Record` takes a `pgx.Tx`, not a pool, so the compiler won't accept an audit write outside the caller's transaction. A lint rule also flags any service-layer function that mutates without calling the writer.

### 4.2 Pattern B: filesystem mutation through a write-ahead intent

Files aren't transactional, so EasyFTP-initiated file operations go through `app.fs_intents`:

1. **Tx 1:** insert intent `pending` (op, from, to, actor). Commit. *If this fails, nothing happens and the user gets an error: fail closed.*
2. **Perform** the filesystem operation (rename into trash, move, mkdir, finalize upload) through `os.Root`.
3. **Tx 2:** update the index, insert the audit event, mark the intent `applied`. Commit.
4. If step 2 fails, Tx 2 records outcome `failure` and marks the intent `failed`.
5. **Crash recovery:** at startup and every minute, the worker examines intents still `pending` after a grace period. It checks the disk to decide whether the operation took effect, writes the audit event with `metadata.recovered=true`, and marks the intent `recovered`.

So EasyFTP never makes a filesystem change without a durable record of the attempt, and every attempt reaches a recorded outcome.

### 4.3 Pattern C: reads and transfers (state machine)

```mermaid
stateDiagram-v2
  [*] --> started: authz ok + event committed (else 503, nothing served)
  started --> in_progress: first byte
  in_progress --> completed: all requested bytes delivered / file finalized
  in_progress --> failed: I/O error, quota, AV reject
  in_progress --> cancelled: user cancel (tus DELETE)
  started --> interrupted: client gone / process died (reconciler)
  in_progress --> interrupted: client disconnect mid-stream / process died (reconciler)
  in_progress --> finalizing: upload bytes complete, moving into place
  finalizing --> completed
  finalizing --> failed
  completed --> [*]
  failed --> [*]
  cancelled --> [*]
  interrupted --> [*]
```

- **Web download:** `file.download.started` is committed (with `transfer_id` and requested range) **before** `http.ServeContent` writes a byte. A counting writer then records `completed` (bytes = requested length) or `interrupted` (bytes sent, client gone) or `failed`.
- **Ranged requests:** each request is one transfer, with `byte_range`. Viewers that issue many range requests (PDF, video) run under a short-lived **preview grant**. It produces one `file.previewed` event and folds subsequent ranges into the same transfer row, so the trail stays readable.
- **Web upload (tus):** `started` at creation, `in_progress` per chunk (row update only, no events), `finalizing` → `completed` through Pattern B. `cancelled` comes from tus termination. `abandoned` comes from the staging purge job.
- **Protocol transfers:** `started` from the pre-upload or pre-download hook; terminal state from the upload or download hook. The spike showed what SFTPGo reports ([spike Q3/Q8](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)):
  - downloads: `file_size` = bytes **sent by the server**, and an aborted WebDAV download still reports status 1. So `completed` requires status 1 **and** bytes ≥ the indexed size; anything else is `interrupted` (outcome `partial`) with the byte count;
  - SFTP and WebDAV uploads report a client abort as status 2;
  - **FTP/FTPS commits an aborted upload as status 1**, so FTP completions carry `metadata.completeness="unverifiable"`;
  - an overwrite that doesn't complete makes the reconciler restore the pre-upload version copy (`file.version.restored`, `recovered=true`), because SFTPGo removes the original at upload start ([storage](storage.md)).
- **Dangling transfers:** the transfer reconciler finds transfers stuck in a non-terminal state with no progress for a timeout. For protocol transfers it checks whether the SFTPGo session is still alive (`GET /api/v2/connections`) and consults the log ingester. It then writes `*.interrupted` or `*.completed` (`metadata.recovered=true`) or `outcome=unknown` with the reason. This covers the requirement that completion or failure is recorded "even if the original request or process terminates unexpectedly".

### 4.4 Pattern D: protocol operations

Verified semantics ([assessment §4](sftpgo-assessment.md#4-integration-hooks-verified-behaviour)). Handlers answer **403** for deliberate denials, which SFTPGo never retries. They answer **503** only for transient audit-store failures, which SFTPGo retries 3 times over about 14 s, so short database blips are absorbed. Every handler is idempotent.

| Hook | Sync? | On audit-store failure (after retries) |
|---|---|---|
| external auth | always (never retried) | Login **denied** (fail closed). Never answer 200 with an empty body, which admits an existing user with any password. |
| pre-upload, pre-download, pre-delete | always | Operation **denied** (fail closed). On WebDAV, a denied GET returns 200 with no body. No data leaks. |
| upload | `execute_sync` | SFTPGo **deletes the target**, even on an overwrite, and the client gets an error (fail closed). The version copy taken in pre-upload is restored by the reconciler. |
| download | `execute_sync` | No effect: bytes already sent. Recorded from the witness log and the transfer reconciler. |
| rename, mkdir, rmdir, copy, delete | `execute_sync` | **No effect**: the change persists and the client sees success, only delayed. Recorded later from the witness log. Bounded by the kill switch. |

**Kill switch.** The app and worker both watch audit-store health: DB reachable, insert latency, sealer backlog. On failure past a threshold they:

1. call SFTPGo's REST API to close **all** active connections; SFTPGo's API doesn't depend on our DB;
2. deny every new protocol login, which happens naturally because external auth can't record an event;
3. record `security.kill_switch.activated` once the store returns, together with the backfilled witness-log events.

The exposure window for un-preventable protocol mutations is therefore the time from store failure to connection teardown: seconds, and only for already-authenticated sessions.

### 4.5 Durability settings

- `synchronous_commit = on` (the default) is **required** for the `easyftp` database. `easyftp doctor` and the app's startup check refuse to run otherwise.
- A DEFAULT partition catches inserts if a monthly partition is missing. The worker creates partitions three months ahead and raises an alert whenever the DEFAULT partition is non-empty. Inserts therefore never fail because of partition maintenance.

## 5. Integrity: append-only + hash chain + signed checkpoints

### 5.1 Append-only enforcement (database level)

- **Privileges.** The `easyftp_app` and `easyftp_worker` roles have `INSERT` on content columns only, plus `SELECT`. They have no `UPDATE`, `DELETE` or `TRUNCATE` on any `audit.*` table.
- **Triggers.** `BEFORE UPDATE` raises unless the transaction-local flag `audit.sealing` is set (only `audit.seal_batch()` sets it) *and* only chain columns change from NULL to non-NULL. `BEFORE DELETE` and `BEFORE TRUNCATE` always raise, except inside `audit.drop_archived_partition()`, and partition drops go through that function's checks.
- **No application code path** exists to edit or delete events. The API has no such endpoint, and the repository layer for `audit` exposes `Insert` and query methods only.

### 5.2 Sealing (hash chain)

Concurrent transactions commit out of order, so events are **chained by a single sealer after they commit**, not at insert time.

```
content_hash_i = SHA-256( JCS(content fields of event i) )            -- computed by the writer in Go
chain_hash_i   = SHA-256( chain_hash_{i-1} ‖ content_hash_i ‖ int64be(seq_i)
                          ‖ int64be(recorded_at_i µs) ‖ uuid_bytes(id_i) )
genesis        = SHA-256("easyftp-audit-genesis-v1" ‖ installation_id)
```

`audit.seal_batch(max)` is a SECURITY DEFINER PL/pgSQL function. It runs in the singleton worker every 250 ms and:

1. reads `xmin = pg_snapshot_xmin(pg_current_snapshot())`;
2. selects unsealed events with `writer_xid < xmin`, i.e. whose transactions have certainly finished. It orders them by `(writer_xid, recorded_at, id)`, takes `FOR UPDATE`, and applies the limit;
3. extends the chain from `audit.chain_head`, assigns a gapless `chain_seq`, and sets `sealed_at`.

Only committed rows are visible, so rolled-back events never enter the chain. A long-running write transaction delays sealing but never breaks it. The backlog age is a health metric.

**JCS canonicalisation rules,** so the writer and the verifier agree byte for byte: RFC 8785 JSON over a fixed field list. Timestamps are RFC 3339 UTC with exactly six fractional digits, truncated before insert. IPs use the canonical `netip` text form. UUIDs are lowercase. `metadata`, `previous_value` and `new_value` allow strings, integers, booleans, null, arrays and objects; **no floats**. A property test inserts random events, reads them back and asserts that the content hash is reproducible.

### 5.3 Signed checkpoints and external anchoring

- **Checkpoints.** Every hour, and every 10,000 events, the worker signs `(chain_seq, chain_hash, created_at)` with an **Ed25519** key. The key file is mounted *only* into the worker. The signature goes into `audit.checkpoints`. With DB access alone, an attacker can't recompute a valid chain *and* matching signatures.
- **Anchoring (optional, recommended)** removes trust in the host entirely, for everything up to the last anchor. Supported sinks:
  1. **Syslog/SIEM stream** of every sealed event (RFC 5424 over TLS). This is the strongest option because the full copy lives elsewhere.
  2. **Email digest** of each checkpoint to an address the host admin doesn't control, such as the company owner or an auditor.
  3. **S3-compatible bucket with Object Lock** (compliance mode) for checkpoints and archives.
  4. **RFC 3161 timestamp** from a TSA, stored as the anchor receipt.

### 5.4 Verification

`easyftp audit verify [--from SEQ] [--full] [--bundle FILE]` and a scheduled worker job (incremental hourly, full weekly) check that:

1. every row's `content_hash` matches its recomputed canonical content (detects edited fields);
2. the chain links with no gaps in `chain_seq` (detects deletion, insertion and reordering);
3. checkpoint signatures are valid and the chain passes through every checkpoint (detects a recomputed chain);
4. anchored checkpoints match their external receipts (detects a rewrite by root);
5. archives match `audit.archives` hashes and still link to the live chain.

Results go to `audit.verification_runs` and are emitted as `audit.verification.completed` (`critical` on mismatch, which also emails admins). The admin UI shows the status, the last verified sequence number and the first bad sequence number if any.

## 6. Retention and archival

- **Retention** is configurable per category, e.g. security and auth 3 years, file 7 years. The default is **7 years for everything**, a common records-retention horizon in construction; confirm with the operator. Settings changes are themselves audited.
- **Archival** is monthly, per partition, once the partition is older than the hot-retention window (default 24 months online):
  1. export the partition to `backups/audit/<partition>.jsonl.zst` with a manifest: first and last seq, first `prev_hash`, last `chain_hash`, the covering checkpoint signatures, and the file's SHA-256;
  2. verify the export by re-reading it, and optionally upload it to the Object Lock sink;
  3. `audit.archive.created`;
  4. after the *total* retention period expires, `audit.drop_archived_partition()` drops the partition. It is SECURITY DEFINER and refuses unless a verified archive row exists *and* the retention period has passed. It then emits `audit.partition.dropped`.
- Archived events can be imported into a scratch database for investigation. `audit verify --bundle` verifies an archive offline, so an auditor can check it without access to the server.

## 7. Protocol-by-protocol capture plan

Legend: **A** = atomic with the operation / fail closed · **P** = pre-hook, can deny, fail closed · **S** = synchronous post-hook (operation already applied; the witness log covers outages) · **W** = witness log only · **–** = not observable.

| Operation | Web / API / Share | SFTP | FTP / FTPS | WebDAV |
|---|---|---|---|---|
| Login success / failure | **A** (session tx) | **P** external auth | **P** external auth | **P** external auth, once per `external_auth_cache_time` window (300 s); wrong passwords inside the window are rejected locally by SFTPGo and appear only in its debug log |
| Logout / session end | **A** logout; worker sweeper for expiry | **S** post-disconnect (duration) | **S** post-disconnect | – (stateless; cache expiry not observable) |
| Upload started | **A** tus create | **P** pre-upload | **P** pre-upload | **P** pre-upload (PUT) |
| Upload completed / failed | **A** finalize intent | **S** upload, sync: hook failure ⇒ file deleted | **S** same | **S** same |
| Upload interrupted | **A** tus state + reconciler | **S** upload status 2 (verified) | **S** ⚠ committed as status 1, flagged `completeness=unverifiable` (verified) | **S** upload status 2 (verified) |
| Download started | **A** before first byte | **P** pre-download | **P** pre-download | **P** pre-download (GET) |
| Download completed / failed / partial | **A** counting writer | **S** download: bytes sent + status; completed only if bytes ≥ size | **S** same | **S** same; an aborted transfer reports status 1, so classification is by bytes |
| Preview / view | **A** `file.previewed` | n/a (= download) | n/a | n/a |
| Delete file | **A** intent (to trash) | **P** pre-delete (move to trash; SFTPGo skips its own delete) + **S** delete | **P** + **S** | **P** + **S** |
| Delete folder | **A** intent | **S** rmdir (empty dir; files already deleted one by one) | **S** rmdir | **P**+**S** per file (trash move), then rmdir per directory, deepest first; one DAV session id = correlation id (verified) |
| Rename / move | **A** intent | **S** rename | **S** rename (RNFR/RNTO) | **S** rename (MOVE) |
| Copy | **A** intent | – (copy-data extension unsupported; SSH commands disabled) | – (no FTP copy verb) | **P**+**S** derived: COPY appears as pre-upload(dst) + pre-download(src) + upload + download in one session, classified as `file.copied` (verified) |
| Create folder | **A** intent | **S** mkdir | **S** mkdir | **S** mkdir (MKCOL) |
| Overwrite (replace) | **A** intent (rename-based version) | **P** pre-upload: reflink or copy of the original into `versions/` + **S** upload; auto-restore if incomplete | same | same; MOVE onto an existing target sends the target to trash first |
| Permission denied | **A** `security.access.denied` | **P** our pre-hook denials; SFTPGo-internal permission denials appear in the witness log → `security.access.denied` (source `reconciler`) | same | same |
| Directory listing | not audited (by design) | – | – | – |
| Connection rejected (IP rules) | **A** | **P** post-connect | **P** post-connect | **P** post-connect |
| Brute-force ban | **A** own throttle | SFTPGo defender (Event Manager "IP blocked" rule → HTTP hook) | same | same |

Each hook handler resolves `username → user`, `virtual path → (project, project-relative path)`, attaches `client_id`/`project_id`, maps SFTPGo `protocol` to `source` (`SFTP`→`sftp`, `FTP`+TLS→`ftps`, `DAV`→`webdav`, …), and copies `session_id` → `session_ref`, `ip` → `source_ip`, `timestamp` → `occurred_at`. FTP and FTPS look identical in hook payloads. With plain FTP disabled (the default), `FTP` maps to `ftps`. If plain FTP is enabled, the TLS state per session comes from the witness `login` line (`encrypted`), joined on `connection_id`, which the spike showed equals the hook's `session_id`.

## 8. Noise control (without losing events)

- **Unauthenticated failures** (unknown users, bad passwords from scanners): for each (IP, username, source) per minute, the first 5 are individual `auth.login.failed` events. After that, one `security.auth.failures.aggregated` per minute with the count. Counts are never lost, only grouped.
- **Rate-limit hits** are aggregated the same way.
- **Transfer progress** updates the `transfers` row and never emits events.
- **Bulk operations** emit one parent event plus per-item events. Bulk-download manifests over 200 items go into `audit.attachments`, whose hash is included in the parent event's content.

## 9. Redaction

- Allow-list approach: each event type declares the `metadata` keys it accepts, and values are typed.
- `previous_value` and `new_value` for entities go through per-type serializers that **drop** credential fields (`password_hash`, `secret_enc`, `token_hash`, API keys, SMTP password). Changes to them are expressed as booleans, e.g. `{"password": "changed"}`.
- Settings diffs mask secret-typed fields as `"••••(changed)"`.
- Logs (slog) use the same redaction types. A unit test grep-scans the serialized output of every event type for test secrets.

## 10. Audit viewer, timelines, exports

- **Admin viewer** (`audit.view`): filters for every field the requirement names (username, client, project, filename/path with trigram search, folder prefix, event type and category, source, outcome, IP/CIDR, date range). Keyset pagination, a detail drawer showing the full record with chain position and seal status, and links to "same transfer", "same session" and "same correlation".
- **Timelines:** the user activity timeline is `actor_user_id`; the project timeline is `project_id`; the client timeline is `client_id`. These are the same query with different predicates, so there's no separate store.
- **Exports** (`audit.export`): streaming CSV and JSONL, chunked and never buffered in memory. Each export is itself audited, with its filter. A **verifiable bundle** (JSONL + chain segment + checkpoints) can be checked offline with `easyftp audit verify --bundle`.
- **Client activity** (served from a separate endpoint with a fixed predicate; D2 default): **members** see their own activity in their granted projects. The **client master** sees their whole team's file and folder events, team account events (`account.team.*`) and team login successes/failures, all limited to their client's projects. Actors are shown by display name only. **Never** IP addresses or user agents, never other clients' data, and never operator-side security or admin events. `actor_role` values: `portal_admin`, `staff:<role>`, `client_master`, `client_member`.

## 11. Audit health (admin dashboard + `/readyz`)

| Metric | Alert threshold (default) |
|---|---|
| Sealer backlog: count and oldest unsealed age | > 60 s |
| Last checkpoint age / last anchor success | > 2 h / > 26 h |
| Last verification result | any mismatch → critical |
| Hook failures (count, last error) | any in 5 min |
| Witness-log ingestion lag; events backfilled from the witness log (24 h) | lag > 60 s; backfilled > 0 → warning |
| Dangling transfers resolved as `unknown` | > 0 → warning |
| DEFAULT partition row count | > 0 |
| Kill switch state | active → critical |

## 12. Verification status of protocol assumptions

Every SFTPGo behaviour this design relies on was checked against a real v2.7.6 instance ([FINDINGS.md](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md); summary in [sftpgo-assessment §4](sftpgo-assessment.md#4-integration-hooks-verified-behaviour)). The spike changed three parts of the design:

- versions are made by **copy or reflink**, not hardlink;
- that copy is **mandatory**, because overwrites destroy the original at upload start, and the reconciler **auto-restores** it;
- FTP upload completion is **unverifiable**.

These items stay open as Phase 3 contract tests against the pinned image:

- `temp_path` outside the tree;
- a shared-secret header on hook calls;
- stopping SFTPGo persisting a password hash;
- the `ftp_security` filter;
- FTP ABOR;
- the WebDAV-COPY classification.
