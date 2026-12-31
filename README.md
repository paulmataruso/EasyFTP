<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/easyftp-lockup-dark.svg">
    <img src="docs/assets/easyftp-lockup-light.svg" alt="EasyFTP: Secure File Sharing" width="340">
  </picture>
</p>

<p align="center">
  <b>The self-hosted file portal for construction companies and their clients.</b><br>
  Share drawings, plans and documents in both directions, from the browser, Windows or any SFTP app,<br>
  with every action recorded in a tamper-evident audit log.
</p>

<p align="center">
  <a href="https://github.com/paulmataruso/EasyFTP/releases/latest"><img alt="Latest release" src="https://img.shields.io/github/v/release/paulmataruso/EasyFTP?color=00a9d6"></a>
  <a href="https://github.com/paulmataruso/EasyFTP/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/paulmataruso/EasyFTP/actions/workflows/ci.yml/badge.svg"></a>
  <a href="LICENSE"><img alt="License: AGPL-3.0-only" src="https://img.shields.io/badge/license-AGPL--3.0--only-0c2230"></a>
  <img alt="Self-hosted with Docker" src="https://img.shields.io/badge/self--hosted-Docker%20Compose-2496ed">
</p>

<p align="center">
  <a href="docs/install.md"><b>Install</b></a> ·
  <a href="docs/README.md"><b>Documentation</b></a> ·
  <a href="docs/windows-app.md"><b>Windows app</b></a> ·
  <a href="docs/security.md"><b>Security</b></a> ·
  <a href="CHANGELOG.md"><b>Changelog</b></a>
</p>

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/files-browser-dark.png">
    <img src="docs/screenshots/files-browser.png" alt="A project's files in the EasyFTP file browser" width="900">
  </picture>
</p>

---

## What it is

One construction company runs EasyFTP on its own server and brands it as its own. Each client company gets its own projects, where both sides exchange plans, drawings, specifications, submittals and site photos. Clients create projects and invite their own team too, so files flow both ways.

People use the portal from the browser, from the **EasyFTP for Windows** app, as a mapped network drive, or from SFTP and FTPS apps such as WinSCP. One username and password works everywhere, with the same permissions everywhere, and every sign-in, upload, download and change is written to an audit log that can prove it hasn't been altered.

## Highlights

- **A real file manager.** Folders, drag-and-drop uploads, resumable multi-GB transfers, previews for PDFs and images, version history, trash, search, starred and recent files.
- **CAD and BIM preview in the browser.** Open DWG, DGN, RVT and IFC models with no plugins: orbit or fly through the 3D building, isolate a floor or a discipline (architecture, structure, HVAC, plumbing, electrical), X-ray and cut a section plane.
- **Client isolation.** A client only ever sees its own projects. Isolation is enforced in the API, in storage and in every file-transfer protocol.
- **Two-way collaboration.** A client's lead user (the client master) invites colleagues, decides what each of them can open, and creates projects of their own.
- **Fine-grained access.** Grant a client a whole project, give one person access to one folder, or lock a folder down with folder rules. Access levels from upload only and read only up to full access.
- **Share links.** Password, expiry, email verification codes, allowed email domains, download notifications and upload requests for people outside the portal.
- **Tamper-evident audit log.** Append-only events, chained with SHA-256 and sealed with Ed25519-signed checkpoints, with one-click verification, search, filters and export.
- **Virus scanning.** Optional ClamAV scanning holds new uploads until they are checked and quarantines anything infected.
- **Your brand.** Company name, logo, colours, sign-in page and emails. Brand colours are adjusted automatically to keep text readable in light and dark themes.
- **Windows app.** The portal in its own window, with downloads to a chosen folder and **Open in desktop app**: edit a drawing or document in its normal Windows program and every save goes back to the portal as a new version.
- **Runs on your server.** Docker Compose, your own disks, automatic HTTPS with Let's Encrypt, a self-signed or reverse-proxy mode, and a plain-HTTP mode for trusted LANs.

## Tour

<table>
  <tr>
    <td width="50%"><img src="docs/screenshots/cad-reactor.png" alt="A 3D IFC building model open in the EasyFTP CAD viewer"><br><sub><b>CAD and BIM in the browser.</b> Orbit or fly a full IFC/BIM model, filtered by floor and discipline.</sub></td>
    <td width="50%"><img src="docs/screenshots/cad-substation.png" alt="A 3D substation model open in the EasyFTP CAD viewer"><br><sub><b>Any model, no plugins.</b> IFC, plus DWG, DGN and RVT converted on the server.</sub></td>
  </tr>
  <tr>
    <td width="50%"><img src="docs/screenshots/preview-pdf.png" alt="PDF preview with version history"><br><sub><b>Preview and versions.</b> Open drawings in the browser and step through every version.</sub></td>
    <td width="50%"><img src="docs/screenshots/upload-queue.png" alt="Upload queue with large files in progress"><br><sub><b>Big uploads.</b> Resumable uploads keep going after a network drop.</sub></td>
  </tr>
  <tr>
    <td><img src="docs/screenshots/share-dialog.png" alt="Creating a share link"><br><sub><b>Share links.</b> Password, expiry and verification codes for people outside the portal.</sub></td>
    <td><img src="docs/screenshots/public-share.png" alt="What a share link recipient sees"><br><sub><b>What recipients see.</b> Your brand, the files, and nothing else.</sub></td>
  </tr>
  <tr>
    <td><img src="docs/screenshots/project-access.png" alt="Project access settings"><br><sub><b>Project access.</b> Client grants, individual access and folder rules on one page.</sub></td>
    <td><img src="docs/screenshots/team.png" alt="A client's team page"><br><sub><b>Client teams.</b> The client master manages their own colleagues.</sub></td>
  </tr>
  <tr>
    <td><img src="docs/screenshots/admin-dashboard.png" alt="Admin dashboard"><br><sub><b>Dashboard.</b> Services, audit status, storage and who is connected right now.</sub></td>
    <td><img src="docs/screenshots/audit-log.png" alt="Audit log with a verified hash chain"><br><sub><b>Audit log.</b> Every action on every channel, with proof the record is intact.</sub></td>
  </tr>
  <tr>
    <td><img src="docs/screenshots/branding.png" alt="Branding editor with light and dark previews"><br><sub><b>Branding.</b> Your logo and colours, previewed in light and dark.</sub></td>
    <td><img src="docs/screenshots/connect-windows-app.png" alt="Connect page with the EasyFTP for Windows download"><br><sub><b>Connect.</b> The Windows app, network drive and SFTP/FTPS details in one place.</sub></td>
  </tr>
</table>

## EasyFTP for Windows

A small native app (about 4 MB) for Windows 10 and 11 that anyone with a portal account can download from the portal's **Connect** page. It shows the same portal, with the same sign-in and themes, and adds:

- downloads straight to a folder you choose,
- **Open in desktop app** on any drawing or document: edits in AutoCAD, Word, Excel or Acrobat are uploaded back as new versions, with conflict protection and an offline queue,
- **Files open for editing**, to see what has been saved.

Read the [Windows app guide](docs/windows-app.md).

## Quick start

On a Linux server with Docker Engine 24+ and the Compose plugin:

```sh
git clone https://github.com/paulmataruso/EasyFTP.git && cd EasyFTP
make images                                   # build the EasyFTP images
sudo make init DIR=/srv/easyftp INIT_ARGS="--tls-mode acme --public-hostname files.example.com --acme-email ops@example.com"
sudo make up DIR=/srv/easyftp                 # start everything
make ps DIR=/srv/easyftp                      # wait until every service is healthy
sudo make admin DIR=/srv/easyftp              # create the first administrator; prints a one-time password
```

Then sign in at your portal's address. The [install guide](docs/install.md) walks through it, including LAN installs without a public hostname, self-signed certificates, running behind your own reverse proxy, FTP/FTPS and antivirus.

## Documentation

| | |
|---|---|
| **Getting started** | [Install](docs/install.md) · [Configuration](docs/configuration.md) · [Operations, upgrades and backups](docs/operations.md) |
| **Using EasyFTP** | [Admin guide](docs/admin-guide.md) · [User guide](docs/user-guide.md) · [Windows app](docs/windows-app.md) |
| **Reference** | [Security](docs/security.md) · [API](docs/api.md) · [Troubleshooting](docs/troubleshooting.md) |

## How it fits together

```mermaid
flowchart LR
  subgraph People
    B[Browser]
    W[EasyFTP for Windows]
    D[Network drive<br>WebDAV]
    S[SFTP / FTPS apps]
  end
  B & W & D --> C[Caddy<br>HTTPS, web app]
  S --> G[SFTPGo]
  C --> A[EasyFTP API<br>Go]
  C --> G
  G -- sign-in and every file action --> A
  A --> P[(PostgreSQL 18<br>data and audit log)]
  A --> F[(Project files<br>on your disks)]
  G --> F
  K[Worker<br>scans, previews, audit checks] --> P
  K --> V[ClamAV<br>optional]
```

- **Go** API and background worker in one binary; **PostgreSQL 18** holds everything, including the audit log.
- **SFTPGo 2.7.6** serves SFTP, FTPS and WebDAV and asks EasyFTP to approve every sign-in and record every file action, so permissions and auditing are identical on every channel.
- **React + TypeScript** web app, **tus** resumable uploads, **Caddy** for HTTPS, optional **ClamAV**.
- **Tauri 2** Windows app built on Microsoft WebView2.

## Security

EasyFTP is built deny-by-default: every request is checked against the signed-in person's access, sensitive admin actions ask for the password again, secrets live in files that are never put into environment variables or images, and containers run read-only and unprivileged where possible. Read the [security overview](docs/security.md), including its honest list of limitations.

Please report vulnerabilities privately as described in [SECURITY.md](SECURITY.md).

## Contributing

Bug reports and pull requests are welcome. See [CONTRIBUTING.md](CONTRIBUTING.md). Design notes, architecture documents and research from the project's development are kept in [`dev/`](dev/README.md).

## License

EasyFTP is free software under the [GNU Affero General Public License v3.0 only](LICENSE). If you run a modified version for others, the AGPL requires you to offer them its source code. EasyFTP includes [SFTPGo](https://github.com/drakkan/sftpgo) (AGPL-3.0-only); see [NOTICE](NOTICE) and [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
