# Architecture Overview

Status: **Phase 1 proposal**, awaiting owner review. Owner decisions D1 (AGPL-3.0-only), D2 (account model), D3 (no MFA in v1), D4 (plain FTP off by default), D6 (TLS modes), D8 (sharing on for clients), D9 (hold-until-scanned) and D10 (no Office previews in v1) are resolved; open decision D7 is in the [implementation plan](implementation-plan.md).
Date: 2026-12-06

## 1. What we are building

EasyFTP is a self-hosted file portal that **one construction company** runs for its **own clients**. The company side is one **portal admin** plus any number of **company staff** with configurable roles; each client organisation has one **client master** who manages the **client team members** within the client's granted projects. The portal admin sees and controls everything. Each client sees only the projects granted to it, and inside those projects has a complete file manager over the web, SFTP, FTPS and WebDAV, all with the same credentials. Every operation on every channel produces a durable, tamper-evident audit record.

It is a single-organisation product, not multi-tenant SaaS. Isolation is between clients and projects within one company ([permissions](permissions.md)).

## 2. System context

```mermaid
flowchart LR
  subgraph Company
    ADM[Admins / staff<br/>browser]
  end
  subgraph Clients
    CB[Client users<br/>browser]
    CP[Client tools<br/>WinSCP · FileZilla · Explorer WebDAV]
  end
  EXT[External recipients<br/>share links]
  ES((EasyFTP<br/>single host, Docker))
  SMTP[(SMTP relay)]
  ANCH[(Optional audit anchor<br/>SIEM · email · S3 Object Lock · TSA)]
  ADM -- HTTPS --> ES
  CB -- HTTPS --> ES
  CP -- SFTP · FTPS · WebDAV/HTTPS --> ES
  EXT -- HTTPS --> ES
  ES -- notifications --> SMTP
  ES -- checkpoints / event stream --> ANCH
```

## 3. Containers and responsibilities

```mermaid
flowchart TB
  subgraph edge[edge network]
    WEB["web: Caddy 2.11<br/>TLS: ACME (default), self-signed, none (opt-in), or external proxy — D6<br/>SPA · reverse proxy<br/>:443 :80"]
    SG["sftpgo 2.7.6<br/>SFTP :2222 · FTPS :21 + passive · WebDAV (internal :8090)<br/>REST API internal only"]
  end
  subgraph backend[backend network]
    APP["app: Go API<br/>:8080 public API (via Caddy)<br/>:8081 hook listener (internal only)"]
    WRK["worker: Go jobs<br/>sealer · reconcilers · AV · purge · email"]
    AV["clamav (optional)"]
  end
  subgraph db[db network - internal]
    PG[("PostgreSQL 18<br/>easyftp (authoritative)<br/>sftpgo (derived)")]
  end
  DATA[["/srv/easyftp/data<br/>bind mount, one filesystem"]]
  WEB -->|/api, /uploads| APP
  WEB -->|/dav| SG
  SG -->|external auth + sync hooks| APP
  APP -->|REST: provision, disconnect| SG
  APP --> PG
  WRK --> PG
  SG --> PG
  WRK -->|clamd| AV
  APP --- DATA
  WRK --- DATA
  SG --- DATA
```

| Container | Owns | Must never |
|---|---|---|
| **web** (Caddy) | TLS: ACME (default), self-signed, none (opt-in), or external proxy (D6); static SPA, routing `/api` `/uploads` → app and `/dav` → SFTPGo, security headers | Route anything to the hook listener (:8081) or the SFTPGo REST API |
| **app** (Go) | Authentication, sessions (no MFA in v1, deferred by D3), authorisation (`internal/authz`), all business APIs, web file operations via `os.Root`, tus uploads, downloads and previews, share links, SFTPGo hook endpoints, SFTPGo provisioning, writing audit events | Hold the audit checkpoint signing key; run DDL |
| **worker** (same binary) | Audit sealing, checkpoints, verification, archival; transfer, log and filesystem reconcilers; AV scans; thumbnails; trash, version and retention purges; email outbox; SFTPGo drift detection; kill-switch monitor | Serve user traffic |
| **sftpgo** | Protocol endpoints (SFTP, FTP/FTPS, WebDAV), protocol-level confinement to virtual folders, brute-force defender | Verify passwords itself, expose its WebAdmin/WebClient, or be reachable on its REST API from outside |
| **postgres** | `easyftp` DB (single source of truth, including audit); `sftpgo` DB (derived, disposable) | Be reachable outside the `db` network |
| **clamav** (optional) | Malware signatures and scanning over clamd | – |
| **migrate** (one-shot) | Schema migrations as `easyftp_owner` | Stay running |

Details: [docker deployment](docker-deployment.md) · [database ownership](database.md#1-two-databases-clear-ownership).

## 4. Backend structure (modular monolith)

One Go module and one binary: `easyftp serve | worker | migrate | audit verify | doctor | init | admin …`.

```
cmd/easyftp/            CLI entry points
internal/
  platform/               config, db (pgx), logging (slog + redaction), http server, jobs (PG queue), clock
  authn/                  passwords (argon2id), sessions, throttling, invitations/resets (MFA/TOTP and app passwords deferred, D3)
  authz/                  capabilities, grants, folder rules, effective-permission evaluation (single source)
  audit/                  event catalogue, writer (validate/redact/JCS/hash), sealer, checkpoints, verify, export, archive
  accounts/ clients/ projects/   domain services (Pattern A: mutation + audit in one tx)
  files/                  path validation, os.Root storage, index, fs_intents, trash, versions, listing/search, zip
  transfers/              tus integration, downloads/previews, transfer state machine + reconciler
  sftpgo/                 REST client, user-definition compiler, hook handlers, provisioning/drift, log ingester
  shares/                 links, upload requests, email OTP
  notify/                 in-app notifications, email outbox, templates (branded)
  branding/               settings, logo pipeline, favicon/variants, theme tokens
  settings/               typed settings sections, validation, SFTPGo config rendering
  av/                     clamd client, quarantine
  httpapi/                OpenAPI-generated server interfaces, middleware (session, CSRF, request id, rate limit)
web/                      React 19 + TypeScript + Vite 8 SPA (client portal + lazy-loaded admin area)
```

Rules: handlers call services, and services own transactions and audit. Only `files/` touches the data root. Only `authz/` decides permissions. Only `audit/` writes `audit.*`.

**Frontend.** A single SPA with two layouts. The client portal is the default; the admin area is a separately code-split bundle, and the server enforces every capability. It uses TanStack Router, Query and Virtual (virtualised file lists, lazy folder tree), a global upload manager backed by tus-js-client and IndexedDB, pdf.js for PDF previews, and CSS custom-property design tokens served from the branding settings. Visual design and component system are decided in Phase 2 with the Impeccable design workflow.

## 5. Key flows

### 5.1 Protocol upload (SFTP/FTPS/WebDAV)

```mermaid
sequenceDiagram
  participant C as Client (WinSCP)
  participant S as SFTPGo
  participant A as app (hooks)
  participant D as PostgreSQL
  C->>S: login (user, password)
  S->>A: POST /internal/sftpgo/auth
  A->>D: verify argon2id · status · protocol · throttle · audit auth.login.*
  A-->>S: 200 + user definition (virtual folders = granted projects)
  C->>S: put "Riverside Clinic/Drawings/A-101.pdf"
  S->>A: pre-upload (sync)
  A->>D: authz re-check · quota · name policy · version copy (reflink) · audit file.upload.started
  A-->>S: 200 (or 403 → client "permission denied")
  S->>S: write temp file → atomic rename into place
  S->>A: upload (sync, status, size)
  A->>D: index upsert · transfer completed · audit file.upload.completed · enqueue AV/checksum
  A-->>S: 200 (if this fails, SFTPGo deletes the file and errors the client)
```

### 5.2 Web upload (resumable)

Browser → `tus` create (authz, quota, name, `file.upload.started`) → PATCH chunks to staging → finalize via a write-ahead `fs_intent` → atomic rename into the project tree → one transaction for index + transfer + `file.upload.completed` → AV and checksum jobs. Details: [file-transfer](file-transfer.md) · [storage §5](storage.md).

### 5.3 Access revocation

Admin removes a grant or suspends a user → one transaction (mutation + audit + durable resync job) → SFTPGo user rewritten or deleted and live connections closed → pre-* hooks already deny from the new DB state. See [permissions §5](permissions.md#5-lifecycle-propagation).

## 6. Technology selection

| Concern | Choice (current line, Dec 2026) | Why |
|---|---|---|
| Backend | **Go 1.27.x** | Required by the brief. `os.Root` (Go ≥ 1.24) gives traversal-resistant file access; strong stdlib HTTP; same language as SFTPGo and tusd. |
| DB access | pgx v5 + sqlc | Typed SQL with no ORM magic; explicit transactions for the audit coupling. |
| Database | **PostgreSQL 18.x** | Current stable line. PG 19.0 shipped 2026-11-19; we adopt it after a few minor releases. |
| Jobs | PostgreSQL-native queue (River, license to verify) | Enqueue in the same transaction as the change. No extra broker. |
| Protocol engine | **SFTPGo 2.7.6** (OSS, AGPL-3.0 + terms) | Required by the brief. Covers SFTP, FTP/FTPS and WebDAV with mature hooks. Licensing: EasyFTP is AGPL-3.0-only (**D1** resolved). MFA is deferred (**D3**). |
| Resumable uploads | **tusd v2** (Go library, embedded) + tus-js-client | Open protocol, pause/resume/retry, no full-file buffering, runs in-process with our authz and audit. |
| Reverse proxy / TLS | **Caddy 2.11.x** | Automatic ACME, streaming proxy, simple config. Optional if the operator already runs a proxy. |
| Frontend | **React 19.2**, **TypeScript** (7.0 native compiler; 6.0 where tooling needs the TS API), **Vite 8.x** | Required by the brief. Vite 8 uses Rolldown. |
| Antivirus | **ClamAV 1.5.x** (1.4 LTS acceptable) via clamd | Optional, separate container, no linking. |
| Previews | pdf.js, browser images (with decode limits), text; office formats deferred (D10) | Honest support: CAD and engineering formats are download-only. |

Exact patch versions and image digests are pinned in Phase 3. CI tracks updates.

## 7. Key architectural decisions

| # | Decision | Alternatives rejected | Doc |
|---|---|---|---|
| AD-1 | Single organisation with one portal admin and company staff (configurable capability roles). A client is an organisation with one client master and any number of client team members. Access = project **grants** to a client (the permission ceiling) or a user; the client master allocates access to team members within that ceiling. Optional folder rules can only narrow. | Multi-tenant company model (out of scope); per-file ACLs (complex, unneeded) | [permissions](permissions.md) |
| AD-2 | SFTPGo **external-auth hook**: EasyFTP is the only place passwords and permissions live; SFTPGo users are compiled projections. Caveat (spike Q1): SFTPGo stores a bcrypt hash of the last accepted password; mitigated by DB isolation and DELETE-on-change ([security T30](security.md)). | Syncing password hashes into SFTPGo (two copies); SFTPGo groups as the source of truth (split brain) | [file-transfer](file-transfer.md) |
| AD-3 | The web path accesses storage **directly** (`os.Root`), not through SFTPGo. | Proxying through SFTPGo's user API (needs user credentials; no atomic audit; no tus) | [file-transfer](file-transfer.md) |
| AD-4 | Audit lives in the **same PostgreSQL**, written in the **same transaction** as each mutation. A post-commit sealer builds a SHA-256 hash chain, with Ed25519-signed checkpoints and optional external anchoring. | Separate audit DB or service (loses atomicity); hashing at insert time (serialises all writers) | [audit-system](audit-system.md) |
| AD-5 | **All** SFTPGo action hooks run synchronously; pre-* hooks re-check authorisation per operation. | Async hooks (events lost when the app is down) | [audit-system §4.4](audit-system.md#44-pattern-d-protocol-operations) |
| AD-6 | SFTPGo's JSON log is ingested as an independent **witness**, and reconciled against hook events. | Trusting hooks alone | [audit-system §3](audit-system.md#3-capture-architecture) |
| AD-7 | **Kill switch:** if the audit store is unhealthy, all protocol sessions are closed and new logins fail. | Accepting unaudited protocol mutations | [audit-system §4.4](audit-system.md#44-pattern-d-protocol-operations) |
| AD-8 | **Trash** = pre-delete hook **moves** the file into `trash/` (verified, spike Q5). **Versions** = pre-upload **reflink clone (else copy)** into `versions/`; hardlinks were rejected by the spike (SFTPGo truncates the same inode, Q8/Q9). Protocol deletes and overwrites become recoverable; XFS/btrfs recommended. | Permanent protocol deletes; hardlink versioning | [storage](storage.md) |
| AD-9 | Share links are implemented **in EasyFTP**, re-checking the creator's current permissions on every access. SFTPGo shares are not used. | SFTPGo shares (separate auth surface; 2.7.6 fixed a revocation bug there) | [security §4.12](security.md#412-sharing) |
| AD-10 | SFTPGo WebAdmin and WebClient are **disabled**. Its REST API is internal and used only by a service API key. | Exposing SFTPGo UIs (second admin surface, proprietary theme terms) | [licensing](licensing.md) |
| AD-11 | **Bind mounts** on explicit host paths, with the data root on one filesystem. | Docker named volumes | [docker](docker-deployment.md) |
| AD-12 | Modular monolith: `app` and `worker` are the same binary. | Microservices (operational cost on a modest single host) | §4 |

## 8. Requirements traceability

| Brief section | Where addressed |
|---|---|
| §2 Business and permission model, client isolation, staff | [permissions](permissions.md) |
| §3 Architecture, SFTPGo research, databases, storage | this doc · [sftpgo-assessment](sftpgo-assessment.md) · [database](database.md) · [storage](storage.md) |
| §4 Audit system (structure, operations, integrity, failure handling, UI) | [audit-system](audit-system.md) |
| §5 Protocols, unified credentials, Windows WebDAV, FTP security | [file-transfer](file-transfer.md) · [security §4.4](security.md#44-mfa-and-protocol-credentials) (MFA deferred, D3) |
| §6–7 Client portal, file browser, upload system | [file-transfer §7](file-transfer.md) (upload engine); UX in Phase 2 |
| §8–10 Projects, sharing, administration | [permissions](permissions.md) · [security §4.12](security.md#412-sharing) · [implementation plan](implementation-plan.md) |
| §11 Branding, logo pipeline | [implementation plan](implementation-plan.md) (Phase 8); tokens in Phase 2 |
| §12 Security | [security](security.md) |
| §13 Performance | [database §6](database.md#6-query-performance-notes) · [storage §4](storage.md#4-file-index-and-reconciliation) |
| §14–15 Docker, backup and recovery | [docker](docker-deployment.md) |
| §18–19 Standards, mandatory tests | [implementation plan § Testing strategy](implementation-plan.md#testing-strategy) |
| Licensing | [licensing](licensing.md) |

## 9. Document index

| Doc | Purpose |
|---|---|
| [sftpgo-assessment.md](sftpgo-assessment.md) | SFTPGo research: version, capabilities, OSS vs Enterprise, hooks, verified behaviour, limitations and mitigations |
| [licensing.md](licensing.md) | Licence assessment and compliance plan (D1 resolved: AGPL-3.0-only) |
| [permissions.md](permissions.md) | Clients, projects, grants, capabilities, isolation invariants, propagation |
| [database.md](database.md) | Database ownership, roles, schema (DDL), indexes |
| [audit-system.md](audit-system.md) | Audit guarantees, event catalogue, capture channels, integrity, protocol-by-protocol plan |
| [file-transfer.md](file-transfer.md) | SFTPGo integration (config, provisioning, hooks), tus uploads, downloads, protocol guidance |
| [storage.md](storage.md) | Disk layout, naming rules, index and reconciliation, trash, versions, AV, quotas |
| [security.md](security.md) | Threat model, threat register, controls, residual risks, security tests |
| [docker-deployment.md](docker-deployment.md) | Compose topology, ports and firewall, paths, config, TLS, health, backup strategy, upgrades |
| [implementation-plan.md](implementation-plan.md) | Phases, dependencies, owner decisions, risks, uncertainties, testing strategy |
| [SFTPGo spike findings (v1.0.0)](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md) | Empirical verification of SFTPGo hook behaviour against a real v2.7.6 instance |
