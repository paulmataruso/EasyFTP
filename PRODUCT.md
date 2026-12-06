# Product

<!-- impeccable:product-schema 1 -->

## Platform

web

## Stack

React + TypeScript + Vite single-page app, specified in the owner's brief. It is served by Caddy in front of a Go API. Architecture: [docs/architecture/overview.md](docs/architecture/overview.md).

## Users

- **Company side (the operator).** One construction company runs the portal. It has exactly **one portal admin** and any number of **company staff** (project managers, document controllers, office administrators) with configurable capabilities. They set up clients and projects, push drawings and documents out, collect files coming in, and answer for what happened to every file.
- **Client side.** Each client is an organisation with **one client master** and their **team members**. Client users are **professionals**: developers, owners' representatives, architects, engineers and facility managers. They are comfortable with file tools, and many also use WinSCP, FileZilla or a mapped network drive alongside the browser.
- **Usage scene.** Mostly **desktop and laptop** in an office: large drawing sets, document packages and long folder trees, often on Windows. Desktop and laptop only: no phone or tablet layout (owner decision 2026-12-06). The minimum supported window is 1024px wide.
- **External recipients** (optional): people outside any client who receive a share link or an upload-request link.

## Product Purpose

A private, company-branded portal for exchanging project files between a construction company and its clients. It works in the browser and over SFTP, FTPS and WebDAV with one set of credentials. Each client sees only its own projects and gets a full file manager inside them. The company sees and controls everything. Every operation on every channel is recorded in a tamper-evident audit trail.

Success means:

- clients find, upload and organise files without help;
- the company can answer "who did what to which file, when, and from where" for any file, on any channel;
- no client ever sees another client's data.

## Positioning

- Self-hosted and owned by the construction company itself: its brand, its server, its data. It is not a third-party SaaS.
- One account works the same in the browser, in Windows Explorer (WebDAV) and in SFTP/FTPS clients, with the same permissions everywhere.
- Accountability is built in, not bolted on: an append-only, hash-chained audit trail covering web, protocols, share links and background jobs.

## Operating Context

- **Files:** drawing sets (PDF), CAD and engineering formats (download-only, never fake-previewed), specifications, submittals, RFIs, contracts, site photos, archives. Files are often large: hundreds of MB to several GB.
- **Structure:** projects contain deep folder trees and folders with thousands of files.
- **Ways in:** web file manager, mapped drives via WebDAV in Windows Explorer, WinSCP/FileZilla over SFTP or FTPS, share links for outsiders.
- **Admin work:** creating clients and appointing their masters, creating projects and granting them to clients, tightening folder rules, reviewing activity and the audit log, managing storage, branding the portal.
- **Client-master work:** inviting team members and choosing which of the client's projects each one can use.

## Capabilities and Constraints

- Roles: portal admin (single), company staff (capability roles), client master, client team member. Clients have full file management inside granted projects: upload, download, create folders, rename, move, copy, delete to trash, restore.
- Large-file uploads are resumable (tus): pause, resume, retry, cancel, concurrency, speed and ETA, and a queue that persists while navigating.
- Trash and version history. Antivirus scanning with quarantine (optional). Share links and upload requests (on by default for clients; admins can turn sharing off per project or globally).
- Audit viewer with search and filters, CSV/JSON export, integrity status, and user, project and client timelines. Client masters see their own team's activity only.
- Full white-label branding: name, logo of any aspect ratio, favicon, colours, light and dark themes, typography from a curated set, login page, email branding, footer, support contact. Delivered through a central design-token system; no hard-coded colours.
- Previews: PDF, images and text. Office formats are deferred. CAD formats are download-only.
- No MFA in v1 (owner decision D3).
- Transport: automatic HTTPS on a public hostname by default. An optional plain-HTTP mode for IP-only LAN installs must visibly warn admins.
- License: AGPL-3.0-only. The About page must carry SFTPGo attribution and source links (owner decision D1).

## Brand Commitments

- The **default is a neutral white-label look**. It is not built around any particular company. Every construction company's own logo and colours must drop in cleanly, in both light and dark themes.
- The product is **EasyFTP** (owner decision, 2026-12-06). Each company can rename and rebrand its portal, so the product name must never be hard-coded into UI copy.
- **EasyFTP's own identity** follows the owner's Easy* family: a dark navy ring badge with an aqua-gradient glyph and a green-gradient accent (see `web/public/logo.svg`). It appears only where no company branding is set, and on the About page.
- "SFTPGo" must not appear in product naming. It appears only as attribution on the About/legal page.
- **Visual direction (owner decision, 2026-12-06):** the category standard, played straight. EasyFTP should look like a familiar, first-class file portal, not a themed or "construction-styled" world. The craft bar is **Google Drive, Egnyte and Dropbox (web)**. Distinctiveness comes from the company's own branding and from execution quality, not from novelty.

## Evidence on Hand

None yet: no customers, testimonials, screenshots or real project data. Design work uses realistic but clearly fictional construction content (project names, drawing numbers, file names) and must not present it as real customers or claims.

## Product Principles

1. **Isolation is felt, not just enforced.** A client should never glimpse that other clients exist: no counts, names or empty slots that hint at them.
2. **The file manager is the product.** Navigation, listing, upload and search come before dashboard decoration.
3. **Every action is accountable.** Who did what, where and when is always one step away for the company, and never an afterthought.
4. **Same truth on every channel.** What a user can do in the browser matches what they can do in Explorer or WinSCP. The UI explains the protocols plainly.
5. **The company's brand, not ours.** Product chrome stays quiet enough for any company's identity to own it.

## Accessibility & Inclusion

No product-specific requirement has been set by the owner. The working floor is WCAG 2.2 AA: full keyboard operation of the file manager (multi-select, context menus, drag-and-drop alternatives), sufficient contrast in light and dark themes *including under customer brand colours*, and respect for reduced-motion preferences. Treat AA as a design assumption until the owner confirms it.
