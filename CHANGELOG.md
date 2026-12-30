# Changelog

All notable changes to EasyFTP are listed here. EasyFTP follows [semantic versioning](https://semver.org/).

## Unreleased

- Email Encrypted (server side): send a file as AES-256-GCM ciphertext; the key travels only in the emailed link's fragment and a one-time code, given out separately, releases the download. Migration 00030.
- CAD previews (server side): DWG and MicroStation V7 DGN drawings are converted to DXF on demand by a new sidecar with no network (`easyftp-cadconvert`, GNU LibreDWG and GDAL), and Revit files show their version and embedded preview image. Migration 00029. Upgrading: `make images` now builds a third image, which `make up` needs. DGN V8 is not supported.
- PDF signing (server side): send a PDF to one recipient with a signature box; they sign through an emailed one-time link by typing or drawing, and the signed copy is saved beside the original. Migration 00028.
- Office editing and conversion (server side): OnlyOffice Document Server integration with co-editing, "being edited" status and save-back as a new version; conversion of office files and images to PDF and other formats. Upgrading: run `easyftp init` again to create `office_jwt_secret`. The Document Server runs on its own Docker networks; `/onlyoffice/` exposes only the editor paths.

## 1.0.0 (2026-12-07)

The first release.

### Portal

- File browser for every project: folders, list and grid views, drag-and-drop uploads, resumable multi-GB uploads with an upload queue, previews for PDFs and images, version history, move, copy, rename, trash, search, starred and recent files, and zip downloads of several files or folders.
- Clients and their teams: each client company has a client master who invites colleagues, manages what each of them can open, and can create projects (an admin setting, on by default, with an optional storage limit).
- Access control: client grants, individual access and folder rules, with access levels from upload only and read only up to full access. Deny by default; clients only ever see their own projects.
- Share links with password, expiry, email verification codes, allowed email domains, download notifications and upload requests.
- Admin area: dashboard, clients, projects, people, shared links, audit log, settings and branding.
- Tamper-evident audit log: append-only events chained with SHA-256 and sealed with Ed25519-signed checkpoints; scheduled and on-demand verification; email and in-app alerts on a mismatch; search, filters and export.
- White-label branding: company name, logo, colours, sign-in page and emails, with automatic contrast adjustment for light and dark themes.
- Email: invitations, password resets, share notifications and security alerts through your own SMTP server; accounts can also be created with an initial password when email isn't set up.
- Optional ClamAV virus scanning with a scan hold and quarantine.

### File transfer

- SFTP, FTPS and WebDAV through SFTPGo 2.7.6, with the same accounts, permissions and audit trail as the web portal, switchable per client.
- Windows can map the portal as a network drive (WebDAV discovery is answered at the site root).

### EasyFTP for Windows

- Native Windows 10/11 app (Tauri 2, about 4 MB), downloadable from each portal's Connect page.
- Downloads to a remembered folder; **Open in desktop app** with save-back as new versions, conflict protection ("save as a copy"), an offline save queue, and **Files open for editing**.
- The installer is named after the portal, so the app fills in the portal address on first run.
- Not code-signed in this release: Windows SmartScreen asks for confirmation on first install.

### Deployment

- Docker Compose with explicit host directories; only Docker is needed on the server.
- TLS modes: automatic HTTPS (Let's Encrypt), self-signed, behind your own reverse proxy, and plain HTTP for trusted LANs.
- `easyftp` command for init, apply, backup, restore, audit verification and admin recovery; `make admin` creates the first administrator.
