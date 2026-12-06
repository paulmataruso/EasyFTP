# Information architecture

Status: **Phase 2 proposal**. Visual direction: the category standard (owner decision, 2026-12-06), with Google Drive, Egnyte and Dropbox web as the craft bar. See [PRODUCT.md](../PRODUCT.md) and [docs/architecture/permissions.md](../docs/architecture/permissions.md).

## 1. Principles

1. **One shell for everyone.** Sidebar plus top bar plus work area. The sidebar shows only what the signed-in user may use; nothing hints that other clients exist (Product Principle 1).
2. **The file manager is home base.** Projects are first-class navigation items in the sidebar. Every other page is one click from the files.
3. **Admin is a section, not a separate app.** The portal admin and staff see an **Administration** group under the workspace in the same sidebar. Capabilities decide which items appear.
4. **Accountability one step away.** Every file has an Activity tab. Every person, client and project has an activity view. Admins have the full audit log.
5. **Same truth on every channel.** Activity rows always name the channel (Web, SFTP, FTPS, WebDAV, Share link). The Connect page explains protocols in plain language.

## 2. Navigation by role

| Sidebar item | Client member | Client master | Company staff | Portal admin |
|---|:-:|:-:|:-:|:-:|
| **New** button (upload files, upload folder, new folder) | if the project allows | if the project allows | ✓ | ✓ |
| Home | ✓ | ✓ | ✓ | ✓ |
| Recent · Starred | ✓ | ✓ | ✓ | ✓ |
| Shared links | if sharing is enabled for the client | same | ✓ | ✓ |
| Trash | ✓ (own deletions in their projects) | ✓ | ✓ | ✓ |
| **Projects** group: the user's projects | granted via member access | the client's projects | granted, or **Browse all projects** with `files.access_all` | Browse all projects |
| **Client name** group: Team, Activity | Activity (own) | Team, Activity (team) | – | – |
| **Administration** group: Dashboard, Clients, Projects, People, Shared links (all), Audit log, Settings, Branding | – | – | per capability | ✓ |
| Footer: Connect a drive or FTP app | ✓ | ✓ | if protocol access is on | if protocol access is on |

Top bar: scoped search (this project / all my projects), help, notifications, account menu (Profile and password, Connect a drive or FTP app, Theme: Light / Dark / System, About, Sign out).

An admin with hundreds of projects sees **Pinned** projects (up to 8) plus "Browse all projects" in the sidebar, never the full list.

## 3. Screen inventory

Prototype files live in `design/prototype/`. Every screen exists in light and dark (`?theme=dark`) and under the brand presets (`?brand=ember|fernhill|ashworth`).

### Public and auth
| ID | Screen | File | Route |
|---|---|---|---|
| P1 | Sign in (branded) | `login.html` | `/login` |
| P2 | Accept invitation and set password | `invite.html` | `/invite/:token` |
| P3 | Public share page (external recipient) | `share-public.html` | `/s/:token` |
| P4 | About and source code (AGPL notice, SFTPGo attribution) | `about.html` | `/about` |

### Client portal (and workspace for staff)
| ID | Screen | File | Route |
|---|---|---|---|
| C1 | Home: my projects and recent files | `home.html` | `/` |
| C2 | Recent | `recent.html` | `/recent` |
| C3 | File manager: list view, selection, details panel | `files.html` | `/p/:project/files/*path` |
| C4 | Drag-and-drop upload and upload queue | `files-upload.html` | same |
| C5 | File manager: grid view | `files-grid.html` | same, `?view=grid` |
| C6 | File preview (PDF) with versions | `preview.html` | `/p/:project/preview/*path` |
| C7 | Starred | `starred.html` | `/starred` |
| C8 | Trash | `trash.html` | `/trash` |
| C9 | Shared links and the create-link dialog | `shares.html` | `/shares` |
| C10 | Team (client master): members, invite, project access | `team.html` | `/team` |
| C11 | Activity (client) | `activity.html` | `/activity` |
| C12 | Profile, password, appearance | `account.html` | `/account` |
| C13 | Connect a drive or FTP app (SFTP, FTPS, WebDAV) | `account-connect.html` | `/account/connect` |
| C14 | State sheet: empty folder, no results, not found, offline, quarantined file, toasts, loading | `states.html` | – |

### Administration
| ID | Screen | File | Route |
|---|---|---|---|
| A1 | Dashboard: health, audit integrity, live sessions, storage, security events | `admin-dashboard.html` | `/admin` |
| A2 | Clients list | `admin-clients.html` | `/admin/clients` |
| A3 | Client detail: people, projects, protocols, activity | `admin-client.html` | `/admin/clients/:id` |
| A4 | Projects list | `admin-projects.html` | `/admin/projects` |
| A5 | Project detail: access (client grants, direct grants, folder rules, effective-access check) | `admin-project.html` | `/admin/projects/:id/access` |
| A6 | People: company staff, client users, roles | `admin-people.html` | `/admin/people` |
| A7 | Audit log: filters, integrity status, event detail, export | `admin-audit.html` | `/admin/audit` |
| A8 | Settings: protocols and transport (TLS modes) | `admin-settings.html` | `/admin/settings/protocols` |
| A9 | Branding with live preview and contrast checks | `admin-branding.html` | `/admin/branding` |

`index.html` links every screen and variant.

## 4. Key flows

- **Client finds and downloads the latest drawing:** Home → project → folder → select → Download. Or search ("A-101") from anywhere.
- **Client uploads a large package:** drag onto a folder → the drop target names the destination → upload queue (pause, resume, retry; survives navigation) → files appear with "Checking for viruses…" then become available.
- **Client master adds a colleague:** Team → Invite → email + project access (all of the client's projects, or selected projects with a profile no higher than the client's) → invitation email → P2.
- **Admin onboards a client:** Clients → New client → name + client master's email → grant projects (profile per project) → the invitation is sent.
- **Admin investigates "who deleted this?":** file → Activity tab, or Audit log filtered by project + `file.deleted` → event detail with actor, channel, IP, hash-chain position.
- **Admin rebrands:** Branding → logo, colour (the system adjusts tones to keep AA contrast and explains the adjustment) → preview light and dark → Publish.

## 5. Content conventions

- **Sentence case** everywhere. Buttons name their action ("Upload files", "Invite member", "Restore"). No exclamation marks.
- **Dates:** "Today, 9:42 AM", "Yesterday", then "Dec 2, 2026". Absolute timestamp with time zone in tooltips and the audit log.
- **Sizes:** binary units with one decimal (2.4 GB). Speeds in MB/s. Counts with thin grouping (1,284).
- **Channels:** Web, SFTP, FTPS, WebDAV, Share link, System.
- **Errors** say what happened and what to do next ("Connection lost. Resuming in 8 s from 34%.").
- **The product name is configurable.** UI copy refers to the company ("Northgate Construction") or to nothing. "EasyFTP" appears only in the About page and default titles.
- **Demo content is fictional.** Northgate Construction and every person, client and project below are invented. They are labelled as such in the prototype README.

## 6. Demo cast (keep consistent across screens)

- **Company:** Northgate Construction (portal `files.northgate.example`). Portal admin **Jordan Price**. Staff: **Marcus Lee** (Project Manager role), **Sofia Alvarez** (Document Controller), **Ben Carter** (Accounts, view-only role).
- **Clients:**
  - **Harbor Health Group**: master **Dana Whitfield**; members **Omar Haddad**, **Grace Kim**, **Tom Reyes** (suspended).
  - **Ridgeway School District**: master **Priya Natarajan**; member **Luis Ortega**.
  - **Westgate Logistics**: master **Kevin O'Brien**.
  - **Martin and Ellen Shaw** (homeowners): master **Ellen Shaw**.
- **Projects:**
  - Riverside Clinic Expansion (Harbor Health, 3.2 GB) and Harbor Annex Fit-Out (Harbor Health).
  - Ridgeway Gymnasium and Ridgeway Elementary Roof Replacement (Ridgeway SD).
  - Westgate Distribution Center Phase 2 (Westgate).
  - Shaw Residence Addition (Shaws).
  - Direct grant: **Leah Park** (Park Structural Engineers), contributor on Riverside Clinic Expansion.
- **Folder template:** 01 Contracts, 02 Drawings, 03 Specifications, 04 Submittals, 05 RFIs, 06 Site Photos, 07 Closeout.
- **"Today" in the prototype** is Friday Dec 4, 2026.
