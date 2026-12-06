# EasyShare

A self-hosted, Docker-based file-sharing and client portal for construction companies. One company runs the portal. Its clients get isolated project spaces, reachable from the browser and over SFTP, FTPS and WebDAV with a single set of credentials. Every operation on every channel is recorded in a tamper-evident audit trail.

The application name is configurable; "EasyShare" is the working name.

## Status

**Phase 1 (research & architecture) is complete and awaiting owner review.** No application code exists yet, by design.

Owner decisions **D1** (AGPL-3.0-only, see [licensing.md](docs/architecture/licensing.md)), **D2** (account model: portal admin, company staff, client master, client team) and **D3** (no MFA in v1) are resolved. The remaining decisions D4–D10 are in [implementation plan § decisions](docs/architecture/implementation-plan.md).

Licensed under GNU AGPL-3.0-only — see LICENSE.

## Architecture at a glance

- **Go** API and worker (one binary), **PostgreSQL 18** as the single source of truth, including the audit log.
- **SFTPGo 2.7.6** for SFTP, FTP/FTPS and WebDAV. It authenticates every login through EasyShare (external-auth hook) and reports every file operation synchronously (action hooks).
- **React + TypeScript + Vite** single-page app: client portal and admin area.
- **tus** resumable uploads, **Caddy** for TLS and routing, optional **ClamAV**.
- Append-only audit events, sealed into a **SHA-256 hash chain** with **Ed25519-signed checkpoints** and optional external anchoring.
- Docker Compose with **explicit host bind mounts**.

Start with [docs/architecture/overview.md](docs/architecture/overview.md).

## Documentation

| Area | Docs |
|---|---|
| Architecture | [overview](docs/architecture/overview.md) · [permissions](docs/architecture/permissions.md) · [database](docs/architecture/database.md) · [audit system](docs/architecture/audit-system.md) · [file transfer](docs/architecture/file-transfer.md) · [storage](docs/architecture/storage.md) · [security](docs/architecture/security.md) |
| Research | [SFTPGo assessment](docs/architecture/sftpgo-assessment.md) · [licensing](docs/architecture/licensing.md) · [SFTPGo spike findings](research/sftpgo-spike/FINDINGS.md) |
| Deployment | [Docker deployment architecture](docs/deployment/docker.md) |
| Planning | [implementation plan](docs/architecture/implementation-plan.md) |

The user guides (client guide, Windows WebDAV, FTP/SFTP), development setup and testing docs are written alongside the features they describe, in Phases 3–9.

## Repository workflow

Work happens on phase and feature branches and merges to `main` through pull requests. Phase 1 lives on `phase-1/architecture`.
