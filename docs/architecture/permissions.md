# Permission Model

Status: **Phase 1 proposal**, awaiting review.
Related: [overview](overview.md) · [database](database.md) · [file-transfer](file-transfer.md) · [security](security.md)

## 1. Shape of the organisation

EasyShare is a **single-organisation** application. Exactly one construction company operates a deployment. There is no tenant table, no `company_id` column, and no cross-company concept anywhere in the schema. Isolation is between **clients** and **projects** *inside* that one company.

```mermaid
flowchart LR
  subgraph Company["Construction company (the operator)"]
    A[Administrators]
    S[Staff - optional, capability-scoped]
  end
  subgraph Clients["External clients"]
    C1["Client: Harbor Health Group"] --> U1[user: dana]
    C1 --> U2[user: omar]
    C2["Client: Ridgeway Schools"] --> U3[user: priya]
  end
  P1[(Project: Riverside Clinic)]
  P2[(Project: Ridgeway Gym)]
  P3[(Project: Harbor Annex)]
  A -->|everything| P1 & P2 & P3
  S -->|per capability / assignment| P1
  C1 -. grant: full .-> P1
  C1 -. grant: full .-> P3
  C2 -. grant: full .-> P2
  U3 -. user grant: read_only .-> P1
```

| Entity | Meaning |
|---|---|
| **User** | A human login. One username/password for web, SFTP, FTP(S) and WebDAV. `kind` is `admin`, `staff` or `client`. |
| **Client** | An external customer organisation, such as a developer, owner, school district or homeowner. It groups client users for administration: contact details, suspending the whole client, reporting. A homeowner is a client with one user. |
| **Project** | The unit of file space and the unit of access. Each project has exactly one storage root. It has a *primary client* for organisation and reporting, but access comes only from **grants**. |
| **Grant** | "Principal *X* may use project *P* with permission profile *Q*." The principal is a whole **client** (all its current and future users) or a single **user**. |

> **Assumption to confirm (decision D2 in the [implementation plan](implementation-plan.md)):** a "client" is an organisation that can have several users. If every client is always one person, the model still works: each client has one user, and client-level grants behave like user grants.

## 2. Roles and capabilities (organisation level)

Authorisation is capability-based. Roles are named bundles of capabilities.

| Capability | Admin | Staff (configurable) | Client |
|---|:-:|:-:|:-:|
| `clients.view` / `clients.manage` | ✓ | optional | – |
| `users.manage` (create, suspend, reset password, roles) | ✓ | optional | – |
| `projects.view_all` / `projects.manage` | ✓ | optional | – |
| `projects.grants.manage` | ✓ | optional | – |
| `files.access_all` (full file access in every project) | ✓ | optional | – |
| `shares.manage_all` | ✓ | optional | – |
| `audit.view` / `audit.export` / `audit.verify` | ✓ | optional | – |
| `settings.manage` (system, protocols, retention, storage) | ✓ | optional | – |
| `branding.manage` | ✓ | optional | – |
| `security.manage` (sessions, lockouts, IP rules, MFA policy) | ✓ | optional | – |

- **Administrator** is a built-in, immutable role holding every capability, now and in future versions. At least one active administrator must always exist; the API refuses to suspend or demote the last one.
- **Staff roles** are admin-defined capability sets, for example "Project Manager" = `projects.view_all` + `files.access_all` + `clients.view`. A staff user without `files.access_all` reaches files only through project grants, exactly like a client. Staff are designed in from day one: the `staff` kind, the role table and the capability checks all exist. The staff management UI is scheduled for Phase 8.
- **Clients** have no organisation-level capabilities. Everything they can do comes from project grants plus their own account settings.

Capability checks are a single function, `authz.Can(subject, capability)`. Handlers never test `user.kind == "admin"` directly.

## 3. Project grants and file permissions

### 3.1 Atomic file permissions

These are EasyShare's permissions. They are chosen to map one-to-one onto SFTPGo's per-directory permissions, so the web and protocol paths enforce identical rules.

| EasyShare permission | Allows | SFTPGo permission(s) |
|---|---|---|
| `list` | Browse folders, see names, sizes and dates | `list` |
| `download` | Read file content, preview, bulk zip | `download` |
| `upload` | Create new files | `upload` |
| `overwrite` | Replace existing files (creates a version) | `overwrite` |
| `create_dirs` | Create folders | `create_dirs` |
| `rename` | Rename or move files and folders within the project | `rename_files`, `rename_dirs` |
| `delete` | Delete files and folders (to trash) | `delete_files`, `delete_dirs` |
| `copy` | Server-side copy | `copy` |
| `share` | Create share links / upload requests (only if sharing is enabled for the project) | *(web only)* |

These are **never** granted on protocols: `create_symlinks`, `chmod`, `chown`, `chtimes`. SFTPGo is configured with `setstat_mode: 1`, which silently ignores attribute changes so that clients like WinSCP don't error. The SSH command and SCP surface is disabled.

### 3.2 Permission profiles

A grant carries a **profile**. A profile expands to a permission set; `custom` stores an explicit set.

| Profile | Permissions | Typical use |
|---|---|---|
| `full` **(default for clients)** | list, download, upload, overwrite, create_dirs, rename, delete, copy | Normal client collaboration. This is the requirement in §2.2. |
| `contributor` | full minus `delete` | Clients who may add and organise but not remove |
| `read_only` | list, download | Consultants, inspectors |
| `upload_only` | upload, create_dirs (no list or download) | Drop-box style submission |
| `custom` | explicit subset | Edge cases |

`share` is added on top of a profile and only takes effect when sharing is enabled globally **and** for the project ([sharing policy](security.md#412-sharing)).

### 3.3 Folder rules (optional narrowing)

Admins can attach **folder rules** to a project path. A rule *restricts* the permissions inherited below that path, for example "`/Contract Documents` is read-only for client principals". Rules:

- apply to a path prefix and to an audience: `clients` (all client principals), `all non-admins`, or one principal;
- can only **remove** permissions, never add, so a rule can't escalate a read-only grant;
- compile directly into SFTPGo per-directory permission entries, so protocols enforce them too;
- are audited (`folder.permissions.changed`) with previous and new values.

### 3.4 Effective permission algorithm

```
effective(user, project, path):
  if !user.active or (user.client and !user.client.active): return ∅
  if Can(user, files.access_all):                 return ALL      # admins, privileged staff
  if project.status == deleted:                   return ∅
  grants = active grants on project where principal = user
           or principal = user.client                              # union of matching grants
  if grants == ∅:                                  return ∅       # → 404, not 403
  perms = ⋃ profile_perms(g) for g in grants
  for rule in folder_rules(project) where rule.path is prefix of path, most general first:
      if rule.audience matches user: perms = perms ∩ rule.allowed
  if project.status == archived: perms = perms ∩ {list, download}  # archive = read-only (configurable: hidden)
  return perms
```

This function lives in one Go package (`internal/authz`) and is the **only** place file permissions are computed. It is used:

1. by every web/API handler, before touching storage;
2. by the SFTPGo **external-auth hook**, which compiles it into the SFTPGo user definition (virtual folders + per-directory permissions) at login;
3. by the SFTPGo **pre-upload / pre-download / pre-delete hooks**, which re-evaluate it per operation (defence in depth against a stale SFTPGo user definition);
4. by **share-link** resolution, which re-checks the *creator's* current permissions on every access.

Table-driven tests cover the full matrix of kinds × profiles × folder rules × statuses.

## 4. Isolation invariants

These invariants are enforced server-side and each has dedicated tests (see [implementation plan §Testing](implementation-plan.md#testing-strategy)).

| # | Invariant | Enforcement points |
|---|---|---|
| **I1** | A non-privileged user can resolve a project only through an active grant matching the user or the user's client. | `authz` package; every repository query for client-visible data joins through `project_grants`. There is no "get project by id" without a subject. |
| **I2** | Every file-system path is resolved inside exactly one project root, and can't escape it. | Go `os.Root` (traversal- and symlink-escape-resistant) for every web file operation; path validator rejects `..`, absolute paths, NUL, backslashes, control chars, and Windows-reserved names. SFTPGo is confined by virtual-folder mapping + `symlink_mode` off. |
| **I3** | Possessing an identifier (file ID, project ID, share ID, upload ID) never grants access. | All lookups are `(subject, id)` pairs. "Not permitted" and "does not exist" both return **404**, and the attempt is logged as `security.access.denied`. |
| **I4** | A user's protocol view contains only granted projects, with the same permissions as the web. | External auth computes the SFTPGo user from `authz` at each login. Grant changes proactively rewrite or delete the SFTPGo user and close live sessions. Pre-* hooks re-check per operation. The project's SFTPGo folder object must exist (created at project creation, ensured by resync; [spike Q1](../../research/sftpgo-spike/FINDINGS.md)), otherwise login fails. |
| **I5** | Clients never see another principal's audit data. | The client activity endpoint applies a fixed predicate (actor = self, project ∈ granted, event-type allowlist) and redacts IP and user-agent. There is no client access to the audit API. |
| **I6** | Share links never widen access. | A link is bound to one project node. Every access re-validates link state, project state and the creator's current `share` + `download`/`upload` permission. An upload-request link can't list or read anything. |
| **I7** | Suspension is immediate on every channel. | Suspending a user or client: sessions revoked, SFTPGo user deleted (DELETE drops live sessions immediately, verified [spike Q10](../../research/sftpgo-spike/FINDINGS.md); also wipes the stored password hash), live protocol connections closed, share links created by the user deactivated. All of this happens in one audited operation; see §5. |

## 5. Lifecycle propagation

Any change that can reduce someone's access runs the **access-change pipeline**:

```mermaid
sequenceDiagram
  participant Admin
  participant API as EasyShare API
  participant DB as PostgreSQL
  participant SG as SFTPGo REST
  Admin->>API: remove grant / suspend user / change password / change rule
  API->>DB: BEGIN; mutate; insert audit event; enqueue job "sftpgo.resync(user)"; COMMIT
  API->>SG: DELETE /api/v2/users/{u} (or PUT with new definition)
  API->>SG: close the user's active connections
  API-->>Admin: 200 (includes propagation status)
  Note over API,SG: If SFTPGo is unreachable, the queued job retries.<br/>Meanwhile the pre-* hooks already deny by reading the new DB state,<br/>and the next login recomputes from scratch.
```

The design has three layers so that a single failure can't leave stale access:

1. **Synchronous best effort.** Rewrite or delete the SFTPGo user and kill its connections immediately (`DELETE /api/v2/users/{u}` or `PUT ...?disconnect=1` drop live sessions at once, [spike Q10](../../research/sftpgo-spike/FINDINGS.md)). If SFTPGo's API is unreachable, `external_auth_cache_time=300` is the fallback bound on local validation ([spike Q1](../../research/sftpgo-spike/FINDINGS.md)).
2. **Durable retry.** A job is enqueued *in the same transaction* as the change, so it can't be lost.
3. **Per-operation re-check.** Pre-upload, pre-download and pre-delete hooks evaluate current DB state on every transfer and deletion.

Listing, rename, mkdir and copy over a protocol have no pre-hook in SFTPGo ([assessment §5](sftpgo-assessment.md#5-limitations-and-mitigations)). Layers 1 and 2 are what bound those operations.

## 6. Protocol access policy

- Each user has a set of allowed protocols: `sftp`, `ftps`, `ftp`, `webdav`. These are bounded by the globally enabled protocols. Plain `ftp` is **disabled globally by default**.
- **Administrators:** protocol access is off by default. An admin's protocol view exposes every project, so enabling it is an explicit, audited choice.
- **MFA and protocols:** TOTP can't be used with WebDAV Basic auth, and only awkwardly with FTP. Policy options are defined in [security §MFA](security.md#44-mfa-and-protocol-credentials). The default follows the requirement: the same password works everywhere. The recommended hardening is to require *app passwords* for protocol access once a user enables MFA.

## 7. Staff extension path

Adding the staff UI later needs no schema or authz changes:

- `users.kind = 'staff'` and `users.staff_role_id` → `staff_roles(capabilities text[])` exist from the first migration.
- Every admin endpoint already declares a required capability rather than checking for "is admin".
- Staff without `files.access_all` are scoped by ordinary project grants, using the same code path as clients.
