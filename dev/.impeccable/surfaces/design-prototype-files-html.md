---
version: 1
slug: "design-prototype-files-html"
primary_target: "design/prototype/files.html"
related_targets: ["design/prototype"]
---

# Surface brief: EasyFTP web app (client portal + admin area)

Scope: every screen of the web SPA (client portal, file manager, upload queue, preview, team, activity, account; admin dashboard, clients, projects, staff, audit viewer, settings, branding; public share page). Visitor mode: **Operate**.

Audience and job: professional client users (desktop, office) find, upload and organise project files; company staff administer clients, projects and the audit trail. See PRODUCT.md.

Constraints: desktop and laptop only, minimum window 1024px, no phone layout (owner decision 2026-12-06); white-label (company logo + brand colour own the shell; never hard-code the product name); light and dark themes; WCAG 2.2 AA including under customer brand colours; self-hosted fonts and icons (no CDNs).

## Direction contract

THESIS: The category standard, executed at the craft of Google Drive, Egnyte and Dropbox web. A quiet neutral shell the company's brand owns. Refuses dashboard card grids, decorative colour, and any "construction" costume.

OWN-WORLD: White ground, cool-neutral greys for surfaces and 1px rules, near-black ink. One brand accent (default blue, replaced by the company colour) for primary actions, selection and focus only. Green, amber and red only for state. Inter (self-hosted) with tabular numerals. 6–8px control radius. Soft offset shadows only on floating layers (menus, upload panel, dialogs). Lucide line icons at 1.75 stroke. Dark theme from the same tokens.

STORY: A client opens the portal, sees only their own projects, finds the latest drawing within seconds, uploads a multi-GB package with visible progress that survives navigation, and trusts that the company knows who did what.

FIRST VIEWPORT: Left sidebar of 248px: company logo, primary Upload/New button, the user's projects, Shared, Trash and Activity, and Team for client masters. Top bar with global search and account menu. Breadcrumb and folder actions above a sortable file table (checkbox, type icon + name, modified, modified by, size). Toggleable details panel on the right. Upload panel docked bottom-right.

SIGNATURE INTERACTION: Drag files anywhere onto a folder to get a full-pane drop target naming the exact destination, then a docked upload queue with per-file progress, speed and ETA, pause, resume and retry, which persists across navigation. Motion: 160–200ms ease-out on menus and panels only; no content entrance animation; reduced motion respected.

FORM: The category standard (the standing exit, chosen by the owner over the rolled direction; not on the grounded list). Craft bar: Google Drive, Egnyte, Dropbox web. seed:e9e3825fdd8c4b49

FINISH: unreviewed and undocumented is unfinished; this build ends with the finish review, the verdict, DESIGN.md, and every shipping raster carrying its provenance

## Open decisions
- Grid view and preview layouts beyond PDF and images (Office preview deferred).
