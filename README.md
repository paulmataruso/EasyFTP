<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/easyftp-lockup-dark.svg">
    <img src="docs/assets/easyftp-lockup-light.svg" alt="EasyFTP: secure file sharing for construction projects" width="520">
  </picture>
</p>

<p align="center">
  A self-hosted, white-label file-sharing and client portal for construction companies,<br>
  with full access auditing on every channel.
</p>

<p align="center">
  <a href="LICENSE"><img alt="License: AGPL-3.0-only" src="https://img.shields.io/badge/license-AGPL--3.0--only-0c2230"></a>
  <img alt="Status: design phase" src="https://img.shields.io/badge/status-design%20phase-00a9d6">
</p>

---

One construction company runs the portal on its own server. Each of its clients gets isolated project spaces for exchanging plans, drawings, specifications, submittals and photos. Clients use them from the browser, from Windows Explorer (WebDAV), or from SFTP and FTPS apps, all with **one set of credentials**. Every operation on every channel is recorded in a **tamper-evident audit trail**.

Each company brands the portal as its own (name, logo, colours, sign-in page, emails). EasyFTP is the product underneath.

## Highlights

- **Client isolation by design.** A client only ever sees its own projects. Isolation is enforced in the API, the storage layer and the file-transfer protocols.
- **A real file manager.** Upload, download, folders, rename, move, copy, trash and version history. Resumable multi-GB uploads with pause, resume and retry.
- **Same access everywhere.** Web, SFTP, FTPS and WebDAV (via [SFTPGo](https://github.com/drakkan/sftpgo)) authenticate against EasyFTP and get identical permissions.
- **Client teams.** Each client has a master user who invites colleagues and decides which of the client's projects each of them can use.
- **Accountability.** Append-only audit events, chained with SHA-256 and sealed with Ed25519-signed checkpoints. Search, filter and export from the admin console.
- **White-label theming.** Design tokens with light and dark themes. Brand colours are adjusted automatically to keep WCAG 2.2 AA contrast.
- **Self-hosted.** Docker Compose with explicit host bind mounts, automatic HTTPS, and an optional plain-HTTP mode for LAN-only installs.

## Status

EasyFTP is being designed in the open. No application code exists yet, by design.

| Phase | State |
|---|---|
| 1. Research and architecture | ✅ Complete: [architecture docs](docs/architecture/overview.md) |
| 2. UX and visual design | 🛠 In progress: [design system and clickable prototype](design/README.md) |
| 3–9. Build: protocol integration, accounts, audit, file manager, sharing, admin, hardening | Planned: [implementation plan](docs/architecture/implementation-plan.md) |

Owner decisions D1–D3, D5 and D6 are resolved: AGPL-3.0-only; the account model; no MFA in v1; the client activity default; and HTTPS modes. D4 and D7–D10 are open; see the [implementation plan](docs/architecture/implementation-plan.md#decisions-needed-from-the-owner).

## Architecture at a glance

- **Go** API and worker (one binary). **PostgreSQL 18** is the single source of truth, including the audit log.
- **SFTPGo 2.7.6** for SFTP, FTP/FTPS and WebDAV. It authenticates every login through EasyFTP (external-auth hook) and reports every file operation synchronously (action hooks).
- **React + TypeScript + Vite** single-page app: client portal and admin area.
- **tus** resumable uploads, **Caddy** for TLS and routing, optional **ClamAV**.
- Docker Compose with explicit host bind mounts.

## Documentation

| Area | Docs |
|---|---|
| Architecture | [overview](docs/architecture/overview.md) · [permissions](docs/architecture/permissions.md) · [database](docs/architecture/database.md) · [audit system](docs/architecture/audit-system.md) · [file transfer](docs/architecture/file-transfer.md) · [storage](docs/architecture/storage.md) · [security](docs/architecture/security.md) |
| Research | [SFTPGo assessment](docs/architecture/sftpgo-assessment.md) · [licensing](docs/architecture/licensing.md) · [SFTPGo spike findings](research/sftpgo-spike/FINDINGS.md) |
| Design | [design overview](design/README.md) · [information architecture](design/information-architecture.md) · [tokens](design/tokens.md) · [components](design/components.md) · [product context](PRODUCT.md) |
| Deployment | [Docker deployment architecture](docs/deployment/docker.md) |
| Planning | [implementation plan](docs/architecture/implementation-plan.md) |

### Try the design prototype

```bash
python3 -m http.server 8000 --directory design/prototype
# open http://localhost:8000
```

## Security

Please report vulnerabilities privately. See [SECURITY.md](SECURITY.md).

## License

EasyFTP is licensed under the [GNU Affero General Public License v3.0 only](LICENSE). If you run a modified version for others, the AGPL requires you to offer them its source code. EasyFTP bundles SFTPGo (AGPL-3.0-only); see [licensing](docs/architecture/licensing.md) for attribution and compliance details.
