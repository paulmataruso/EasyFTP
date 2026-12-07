# Permission Model

Status: **Phase 1 proposal**. Account model confirmed by the owner (decision D2, 2026-12-06).
Related: [overview](overview.md) · [database](database.md) · [file-transfer](file-transfer.md) · [security](security.md)

## 1. Shape of the organisation

EasyFTP is a **single-organisation** application. Exactly one construction company operates a deployment. There is no tenant table, no `company_id` column, and no cross-company concept anywhere in the schema. Isolation is between **clients** and **projects** *inside* that one company.

```mermaid
flowchart LR
  subgraph Company["Construction company (operator)"]
    PA["Portal admin<br/>(exactly one)"]
    S["Company staff<br/>(capability roles)"]
  end
  subgraph C1["Client: Harbor Health Group"]
    M1["master: dana"] -->|manages| T1["member: omar"]
    M1 -->|manages| T2["member: lee"]
  end
  subgraph C2["Client: Ridgeway Schools"]
    M2["master: priya"]
  end
  P1[(Riverside Clinic)]
  P2[(Ridgeway Gym)]
  P3[(Harbor Annex)]
  PA -->|everything| P1 & P2 & P3
  S -->|per capability / grant| P1
  C1 -. "client grant: full (ceiling)" .-> P1 & P3
  C2 -. "client grant: full (ceiling)" .-> P2
  T2 -. "member access (set by dana): read_only, P3 only" .-> P3
```

| Entity | Meaning |
|---|---|
| **User** | A human login. One username and password for web, SFTP, FTPS and WebDAV. `kind` is `admin` (the portal admin), `staff` (company staff) or `client`. Client users also have `client_role`: `master` or `member`. |
| **Portal admin** | The company's single master account: every capability, including the non-delegable ones (§2.1). |
| **Company staff** | Company employees with admin-defined capability roles. |
| **Client** | An external customer organisation, such as a developer, owner, school district or homeowner. It has **exactly one client master** and any number of **team members** (the client's own staff). A homeowner is a client with only a master. |
| **Project** | The unit of file space and the unit of access. Each project has exactly one storage root. It has a *primary client* for organisation and reporting, but access comes only from **grants**. |
| **Client grant** | Set by the company: "client *C* may use project *P* with profile *Q*". This is the **ceiling** for every user of *C* on *P*. |
| **Direct grant** | Set by the company for one user, e.g. an outside consultant added to one project. |
| **Member access** | Set by the client master: which of the client's granted projects each team member may use, and with what profile. It can only **narrow** the client grant, never widen it. |

## 2. Roles and capabilities

Authorisation is capability-based. `authz.Can(subject, capability)` is the only check. Handlers never test `user.kind == "admin"`.

### 2.1 Company side

| Capability | Portal admin | Company staff (per role) |
|---|:-:|:-:|
| `clients.view` / `clients.manage` (create clients, appoint or replace a client master) | ✓ | optional |
| `users.manage` (client users of any client: create, suspend, reset or set password) | ✓ | optional |
| `projects.view_all` / `projects.manage` / `projects.grants.manage` | ✓ | optional |
| `files.access_all` (full file access in every project) | ✓ | optional |
| `shares.manage_all` | ✓ | optional |
| `audit.view` / `audit.export` / `audit.verify` | ✓ | optional |
| `settings.manage` (storage, upload limits, email, notifications, file retention) | ✓ | optional |
| `branding.manage` | ✓ | optional |
| `staff.manage` † (company staff accounts and staff roles) | ✓ | **never** |
| `security.manage` † (password policy, lockouts, IP rules, sessions) | ✓ | **never** |
| `protocols.manage` † (protocol enablement, ports, TLS) | ✓ | **never** |
| `audit.settings` † (audit retention, archival, anchoring) | ✓ | **never** |
| `ownership.transfer` † | ✓ | **never** |

† Non-delegable: only the portal admin holds these.

- **Exactly one portal admin**, enforced by a partial unique index. The role can be **transferred** to a company staff user (`account.admin.master.transferred`); the previous admin becomes staff. The portal admin can't be suspended or deleted through the API without a transfer first.
- **Lockout recovery** for the portal admin is a host-side CLI, `easyftp admin reset-master-password`, which requires shell access to the server and is audited with `source=cli`.
- **Staff roles** are admin-defined capability sets, for example "Project Manager" = `projects.view_all` + `files.access_all` + `clients.view`. Staff without `files.access_all` reach files only through direct grants, using the same code path as clients. Staff are **in scope for v1**.
- **Trash and version actions.** Restoring trashed items needs `delete` at the original location (or `files.access_all`). Early trash purge, version purge and quarantine actions need `files.access_all`.

### 2.2 Client side

| Capability (confined to the master's own client) | Client master | Team member |
|---|:-:|:-:|
| See the client's granted projects and use them at the client-grant level | ✓ | per member access |
| `team.invite`: create or invite team members (invitation email) | ✓ | – |
| `team.manage`: edit, suspend, reactivate or remove team members; trigger password-reset emails (never sees passwords) | ✓ | – |
| `team.access`: set each member's project access (all client projects, or selected projects with a profile ≤ the client grant) | ✓ | – |
| `team.activity`: view the team's activity within the client's projects (no IPs or user agents) | ✓ | own activity only |
| `team.transfer_master`: hand the master role to another member of the same client | ✓ | – |
| `team.projects.create`: create a project for the client (see below) | ✓, while the company allows it | – |

**Client-created projects.** Information flows both ways, so a client master can start a project for **their own client** (`POST /team/projects`: name, optional description, site address and code). Team members can not (the capability is master-only and easy to extend later). The company controls it with two storage settings: `clients_can_create_projects` (default on; when off the endpoint answers 404 and the web hides the action) and `client_project_quota_bytes` (default none; when set, every client-created project gets that quota, and the global free-space floor still applies). The primary client is always the caller's own client, never taken from the request. When no code is given one is generated from the client code (`NWB-001`); codes stay globally unique and the admin can change one later. Creation uses the same path as the admin's (storage directory, SFTPGo folder object) and adds a client grant with the `full` profile whose `can_share` follows the client's sharing switch. The master sees the project at once, team members in "all client projects" mode see it automatically, and selected-mode members see it once the master adds it. The audit trail records `project.created` (actor: the master, `created_by_client: true` in the value) and `project.grant.added`.

A client master can **not**:

- change the client's project grants or folder rules (the company decides which projects a client has);
- create clients, or projects for any client other than their own;
- see or target anything belonging to another client;
- give anyone permissions above the client ceiling;
- remove or demote themselves without first transferring the master role.

There is **exactly one active master per client**, enforced by a partial unique index. The company appoints the first master when it creates the client, and can replace the master at any time (`clients.manage`).

## 3. Project grants and file permissions

### 3.1 Atomic file permissions

These are EasyFTP's permissions. They are chosen to map one-to-one onto SFTPGo's per-directory permissions, so the web and protocol paths enforce identical rules.

| EasyFTP permission | Allows | SFTPGo permission(s) |
|---|---|---|
| `list` | Browse folders, see names, sizes and dates | `list` |
| `download` | Read file content, preview, bulk zip | `download` |
| `upload` | Create new files | `upload` |
| `overwrite` | Replace existing files (creates a version) | `overwrite` |
| `create_dirs` | Create folders | `create_dirs` |
| `rename` | Rename or move files and folders within the project | `rename_files`, `rename_dirs` |
| `delete` | Delete files and folders (to trash) | `delete_files`, `delete_dirs` |
| `copy` | Server-side copy | `copy` |
| `share` | Create share links / upload requests (unless an admin has turned sharing off for the project or globally) | *(web only)* |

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

`share` comes with any profile that includes `download` (owner decision D8, on for all clients). An admin can withhold it on a grant (`can_share = false`) or turn sharing off for a project or globally ([sharing policy](security.md#412-sharing)).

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
  if Can(user, files.access_all):                 return ALL      # portal admin, privileged staff
  if project.status == deleted:                   return ∅
  ceiling = ⋃ profile_perms(g) for active client grants g on project where g.client = user.client
  direct  = ⋃ profile_perms(g) for active direct grants g on project where g.user = user
  case user.client_role:
    master:  perms = ceiling
    member:  perms = ceiling                                         if member_access_mode = all_client_projects
             perms = ceiling ∩ profile_perms(member_access(user, project))   if selected (∅ when not selected)
    none:    perms = ∅                                               # company staff without access_all
  perms = perms ∪ direct
  if perms == ∅:                                   return ∅       # → 404, not 403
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

Member access is intersected with the ceiling **at evaluation time**, not only when it is saved. If the company later narrows or revokes the client grant, every member's access shrinks with it immediately.

Table-driven tests cover the full matrix of kinds × client roles × profiles × member access × folder rules × statuses.

## 4. Isolation invariants

These invariants are enforced server-side and each has dedicated tests (see [implementation plan §Testing](implementation-plan.md#testing-strategy)).

| # | Invariant | Enforcement points |
|---|---|---|
| **I1** | A non-privileged user can resolve a project only through an active company-issued grant: to the user's client (narrowed by member access for team members) or directly to the user. | `authz` package; every repository query for client-visible data joins through `project_grants`. There is no "get project by id" without a subject. |
| **I2** | Every file-system path is resolved inside exactly one project root, and can't escape it. | Go `os.Root` (traversal- and symlink-escape-resistant) for every web file operation; path validator rejects `..`, absolute paths, NUL, backslashes, control chars, and Windows-reserved names. SFTPGo is confined by virtual-folder mapping + `symlink_mode` off. |
| **I3** | Possessing an identifier (file ID, project ID, share ID, upload ID) never grants access. | All lookups are `(subject, id)` pairs. "Not permitted" and "does not exist" both return **404**, and the attempt is logged as `security.access.denied`. |
| **I4** | A user's protocol view contains only granted projects, with the same permissions as the web. | External auth computes the SFTPGo user from `authz` at each login. Grant changes proactively rewrite or delete the SFTPGo user and close live sessions. Pre-* hooks re-check per operation. The project's SFTPGo folder object must exist (created at project creation, ensured by resync; [spike Q1](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)), otherwise login fails. |
| **I5** | Clients never see another client's audit data. | The client activity endpoint applies a fixed predicate. Members: actor = self. Master: actor ∈ own client's users. Both: project ∈ the client's granted projects, event-type allowlist, IP and user agent redacted. There is no client access to the admin audit API. |
| **I6** | Share links never widen access. | A link is bound to one project node. Every access re-validates link state, project state and the creator's current `share` + `download`/`upload` permission. An upload-request link can't list or read anything. |
| **I7** | Suspension is immediate on every channel. | Suspending a user or client: sessions revoked, SFTPGo user deleted (DELETE drops live sessions immediately, verified [spike Q10](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md); also wipes the stored password hash), live protocol connections closed, share links created by the user deactivated. All of this happens in one audited operation; see §5. Suspending a **client** suspends all its users. |
| **I8** | A client master's management actions stay inside their own client. | Every `team.*` endpoint derives the client from the *caller's* session and never from the request. A target user must have the same `client_id`; a target project must be granted to that client; profiles are capped by the ceiling. Any attempt with another client's user or project ID returns 404 and logs `security.access.denied`. Tested for every `team.*` endpoint. |

## 5. Lifecycle propagation

Any change that can reduce someone's access runs the **access-change pipeline**:

```mermaid
sequenceDiagram
  participant Admin
  participant API as EasyFTP API
  participant DB as PostgreSQL
  participant SG as SFTPGo REST
  Admin->>API: remove grant / suspend user / change password / change rule / member access change (client master)
  API->>DB: BEGIN; mutate; insert audit event; enqueue job "sftpgo.resync(user)"; COMMIT
  API->>SG: DELETE /api/v2/users/{u} (or PUT with new definition)
  API->>SG: close the user's active connections
  API-->>Admin: 200 (includes propagation status)
  Note over API,SG: If SFTPGo is unreachable, the queued job retries.<br/>Meanwhile the pre-* hooks already deny by reading the new DB state,<br/>and the next login recomputes from scratch.
```

The design has three layers so that a single failure can't leave stale access:

1. **Synchronous best effort.** Rewrite or delete the SFTPGo user and kill its connections immediately (`DELETE /api/v2/users/{u}` or `PUT ...?disconnect=1` drop live sessions at once, [spike Q10](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)). If SFTPGo's API is unreachable, `external_auth_cache_time=300` is the fallback bound on local validation ([spike Q1](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)).
2. **Durable retry.** A job is enqueued *in the same transaction* as the change, so it can't be lost.
3. **Per-operation re-check.** Pre-upload, pre-download and pre-delete hooks evaluate current DB state on every transfer and deletion.

Listing, rename, mkdir and copy over a protocol have no pre-hook in SFTPGo ([assessment §5](sftpgo-assessment.md#5-limitations-and-mitigations)). Layers 1 and 2 are what bound those operations.

## 6. Protocol access policy

- Each user has a set of allowed protocols: `sftp`, `ftps`, `ftp`, `webdav`. These are bounded by the globally enabled protocols. Plain `ftp` is **disabled globally by default**.
- **Portal admin and staff with `files.access_all`:** protocol access is off by default. Their protocol view exposes every project, so enabling it is an explicit, audited choice.
- **Client users** (masters and members) get the protocols the company enables for the client. A master can't enable a protocol for a member that the client doesn't have.
- **No MFA in v1** (owner decision D3). The same username and password work on web, SFTP, FTPS and WebDAV. Compensating controls and the future path (TOTP plus app passwords for protocols) are in [security §4.4](security.md#44-mfa-and-protocol-credentials).

## 7. Company staff and client teams: lifecycle rules

| Event | Effect |
|---|---|
| Company creates a client | It appoints the client master: an invitation email, and the user is created with `client_role=master`. |
| Master invites a member | Member created in the master's client. Access mode chosen at invite time (default: all client projects). Audited as `account.team.member.invited`. |
| Master changes a member's project access | `client_member_access` rows written; access-change pipeline (§5) runs for that member; `account.team.access.changed`. |
| Master suspends or removes a member | Sessions revoked, SFTPGo user deleted, live sessions dropped, the member's share links deactivated; `account.team.member.suspended` / `removed`. |
| Master transfers the master role | Target must be an active member of the same client; one transaction swaps the roles; `account.client.master.transferred`. |
| Company revokes a client grant | Every user of the client loses the project at once (ceiling = ∅); stale member-access rows are cleaned up by a job. |
| Company suspends the client | All of its users are suspended (I7). |
| Portal admin transfers ownership | Target must be active company staff; roles swap; `account.admin.master.transferred`. |

API shape: company endpoints live under `/api/v1/admin/...` (capability-checked). Client team endpoints live under `/api/v1/team/...`; the client is always taken from the session (I8). The schema is in [database §4.1–4.2](database.md#4-schema-app).
