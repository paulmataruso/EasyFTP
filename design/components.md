# Component inventory

Styles live in [`prototype/assets/app.css`](prototype/assets/app.css) and use [tokens](tokens.md) only. The **React** column is the component each one becomes in Phase 6. That is a thin wrapper over the same class names, with headless primitives (Radix or React Aria) for menus, dialogs, tabs and focus management.

| Component | Classes | Variants and states | React (Phase 6) | Used in |
|---|---|---|---|---|
| App shell | `.app` `.main` `.workspace` `.content` `.scroll` | sidebar + main; 100vh, inner scrolling | `AppShell` | all signed-in screens |
| Sidebar | `.sidebar` `__brand` `__actions` `__nav` `__foot` | client / admin item sets by capability | `Sidebar` | all signed-in screens |
| Nav item | `.nav-item` `.nav-label` `.count` | default, hover, active (`.is-active` + `aria-current`) | `NavItem`, `NavGroup` | sidebar |
| Top bar | `.topbar` `.search` `.scope` | search idle, hover, focused (elevated) | `TopBar`, `SearchBox` | all signed-in screens |
| Button | `.btn` `--primary` `--ghost` `--danger` `--danger-quiet` `--sm` `--lg` `--block` `--new` | hover, active, disabled, focus-visible | `Button` | everywhere |
| Icon button | `.icon-btn` `--sm` `.pip` | hover, pressed (`.is-active`), with notification pip | `IconButton` (requires `aria-label`) | toolbars, rows |
| Segmented control | `.seg` | pressed via `aria-pressed` | `SegmentedControl` | view switch, theme preview |
| Breadcrumbs | `.crumbs` `.sep` | links, current page with folder menu | `Breadcrumbs` | file manager |
| Toolbar | `.toolbar` `--selection` `.chip` | filter chips (on/off), selection bar with count | `Toolbar`, `SelectionBar`, `FilterChip` | file manager, lists |
| File table | `.table` `.cell-name` `.row-actions` `.col-check` `.table-foot` `--compact` `--plain` | sortable headers (`aria-sort`), hover, selected, focus-within, compact density | `FileTable` (virtualised for 10k+ rows) | files, recent, trash, admin lists |
| Checkbox | `.check` `.is-mixed` | unchecked, checked, mixed | `Checkbox` | tables, forms |
| File grid | `.tiles` `.tile` `__thumb` `__body` | hover, selected | `FileGrid`, `FileTile` | grid view |
| Details panel | `.details` `__head` `__preview` `__body` `.kv` `.section-title` | file, folder, audit event | `DetailsPanel`, `KeyValueList` | files, audit log |
| Event list | `.events` `.channel` | with avatar, channel tag | `ActivityList`, `ChannelTag` | details, activity |
| Tabs | `.tabs` `--inset` `.tab` `.count` | active (`aria-selected`) | `Tabs` | details, admin detail pages |
| Badge | `.badge` `--success` `--warning` `--danger` `--info` `--accent` `--outline` | with icon | `Badge` | statuses, versions |
| Status dot | `.status` `--ok` `--warn` `--bad` | always with text | `StatusText` | health, sessions |
| Banner | `.banner` `--warning` `--danger` `--success` `--bar` `__actions` | inline or full-width bar | `Banner` | read-only folder, insecure transport, retention |
| Toast | `.toast` | with undo action | `Toast` (live region) | after actions |
| Progress | `.progress` `--warn` `--bad` `--ok` `--indeterminate` `.meter` | determinate, paused, failed, scanning | `Progress`, `Meter` | uploads, storage |
| Upload panel | `.upload-panel` `__head` `__summary` `__list` `.upload-item` | uploading, paused / connection lost, scanning, waiting, uploaded, failed | `UploadQueue` (tus-js-client) | global, persists across routes |
| Drop overlay | `.drop-overlay` `__card` `.dest` | names the exact destination folder | `DropTarget` | file manager |
| Menu | `.menu` `__item` `--danger` `__sep` `__label` `.hint` | hover, focused, disabled | `Menu`, `ContextMenu` | row actions, New, account |
| Dialog | `.dialog-backdrop` `.dialog` `--wide` `__head` `__body` `__foot` | default, destructive | `Dialog`, `ConfirmDialog` | invite, share link, confirm delete |
| Form controls | `.field` `.label` `.help` `.error-text` `.input` `.select` `.textarea` `.input-group` `.radio` `.radio-card` `.switch` `--sm` | hover, focus, invalid, read-only, disabled | `TextField`, `Select`, `RadioCards`, `Switch` | forms |
| Form row | `.form-row` `__text` `__control` | setting with explanation | `SettingRow` | settings, client detail |
| Copy field | `.copy-field` | with copy button | `CopyField` | share links, connection details |
| Panel | `.panel` `__head` `__body` `--flush` | section container (never nested) | `Panel` | admin and account pages |
| Page title | `.page` `--wide` `.page-title` `__actions` | with description and actions | `PageHeader` | non-file pages |
| Pager | `.pager` | | `Pagination` | audit log, long lists |
| Empty state | `.empty` | with primary action | `EmptyState` | empty folder, no results |
| Skeleton | `.skeleton` | shimmer (off under reduced motion) | `Skeleton` | loading tables |
| Avatar | `.avatar` `--sm` `--lg` `--neutral` | initials | `Avatar` | people, activity |
| Keyboard hint | `kbd` `.kbd` | | `Kbd` | menus, search |
| Auth layout | `.auth` `__panel` `__form` `__aside` `__foot` | brand panel uses the brand fill | `AuthLayout` | sign in, invitation |

## Added during the screen build

[`app.css`](prototype/assets/app.css) holds reusable components that any screen can use. [`screens.css`](prototype/assets/screens.css) holds composite patterns built from those components for specific screens. Both files use tokens only. When a pattern is needed on a second screen, move it from `screens.css` to `app.css` and add it to the inventory above.

### Added to app.css

| Component | Classes | What it is | Used in |
|---|---|---|---|
| Stack | `.stack` | Vertical flex column with `--space-5` gap | about, account, account-connect, admin-client, admin-project |
| Person | `.person` `__text` `__name` `__sub` | Avatar plus truncating name and secondary line | admin-people, admin-clients, admin-client, admin-dashboard, team |
| Disabled switch | `.switch[disabled]` | Dimmed, not-allowed state for a locked setting | admin-settings, admin-client, shares |
| Menu button | `.topbar__menu` | Hamburger in the top bar, shown at 860px and below; `proto.js` toggles `.is-open` on the sidebar | every signed-in page with a top bar (23 pages) |
| Indeterminate progress | `.progress--indeterminate` | Moving bar for work with no known length | files-upload |
| Responsive block | `@media` 1100px and 860px | Drawer sidebar, overlay details panel, stacked auth and form rows (see below) | all pages |

### Screen patterns (screens.css)

**File browsing**

| Pattern | Purpose | Used on |
|---|---|---|
| `.grid-scroll` `.grid-label` | Scroll area and group label for the grid view | files-grid |
| `.folder-tiles` `.folder-tile` | Compact folder cards above file tiles | files-grid |
| `.banner--inset` | Banner aligned with the table gutter | trash |
| `.viewer` `__bar` `__tools` `__actions` | Full-window file viewer, no sidebar | preview |
| `.viewer__stage` `.paper` | Preview stage and the page-like document surface | preview |
| `.viewer__side` | Side column for details and versions (hidden at 1100px) | preview |
| `.versions` `.version` | Version history list with actions | preview |
| `.state-stack` `.state-well` `.state-note` | Layout for the states reference sheet | states |

**Account, sign-in, sharing, team and activity**

| Pattern | Purpose | Used on |
|---|---|---|
| `.form-stack` | Vertical form layout with consistent gaps | login, invite, account, account-connect |
| `.input-wrap` `__btn` | Password input with show/hide button | login, invite, account, shares, share-public |
| `.reqs` `__item` | Password requirements checklist | invite |
| `.auth__tagline` | Tagline text on the auth brand panel | login, invite |
| `.public` `__head` `__main` `__card` `__foot` | Standalone public share page shell | share-public |
| `.gate` `__form` | Password gate before a protected share opens | share-public |
| `.switch-stack` `.switch-row` | Switch rows inside dialogs | shares |
| `.proj-list` `.proj-pick` | Project picker list with name and role | team |
| `.fieldset` | Grouped form controls with a legend | account, team |
| `.feed` `__day` `__item` `__what` `__where` `__time` | Day-grouped activity feed | activity |
| `.theme-grid` `.theme-card` `.theme-pv` | Light, dark and system appearance cards with mini previews | account |
| `.steps` | Numbered setup steps | account-connect |
| `.conn` `.conn-row` | Connection detail rows (label and value) | account-connect |
| `.prose` `.kv--wide` | Long-form text and wide key-value list | about |

**Admin: dashboard, clients, projects, access**

| Pattern | Purpose | Used on |
|---|---|---|
| `.status-strip` `__seg` `__label` `__value` `__note` | One panel of inline health segments divided by rules | admin-dashboard |
| `.split` `.split--even` | Two-column main and side layout (stacks at 1100px) | admin-dashboard, admin-client, admin-project |
| `.attn` `__title` `__body` `__actions` | Needs-attention list items | admin-dashboard |
| `.bars` | Horizontal bars for storage by project | admin-dashboard |
| `.detail-head` | Detail page header with breadcrumb and badge | admin-client, admin-project |
| `.tabs--page` | Page-level tab row under the header | admin-client, admin-project |
| `.setting` `__text` `__state` | Setting row with label, help and switch | admin-client, admin-project |
| `.master` | Master toggle card inside a panel | admin-client |
| `.panel-filters` | Filter bar above a table inside a panel | admin-clients, admin-projects |
| `.check-who` `.check-list` `.check-group` | Effective-access check | admin-project |
| `.panel__intro` | Intro text at the top of a panel | admin-client, admin-project |
| `.table--tight` | Denser table rows for admin lists | admin-dashboard, admin-clients, admin-projects, admin-client, admin-project |

**Admin: people, audit log, settings, branding**

| Pattern | Purpose | Used on |
|---|---|---|
| `.savebar` `__text` | Unsaved-changes bar | admin-settings, admin-branding |
| `.page-tabs` | Top-level tabs for the people page | admin-people |
| `.matrix` `__group` | Permission matrix grid | admin-people |
| `.locked-tag` | Marker for a locked or system-managed item | admin-people, admin-settings |
| `.integrity` `.seal` | Audit chain integrity status | admin-audit |
| `.audit-filters` `.table--audit` | Audit filters and table | admin-audit |
| `.hash` `.audit-detail-head` | Hash display and details panel header for an event | admin-audit |
| `.settings-layout` `.subnav` `.settings-section` | Settings page with sticky section nav | admin-settings |
| `.tls-grid` `.cert` | TLS options and certificate summary | admin-settings |
| `.proto-row` `.form-row--locked` `.example` | Protocol rows, locked setting rows, example values | admin-settings |
| `.note--danger` | Danger note inside a settings section | admin-settings |
| `.brand-layout` `.brand-form` | Form beside live preview | admin-branding |
| `.logo-slot` `.color-field` `.swatch` `.tones` | Logo upload, color entry and derived tone strip | admin-branding |
| `.preview-col` `.preview-frame` `.mini` | Live mini-app preview of the branding | admin-branding |

### Responsive behaviour

- Desktop and laptop are the primary target. Phone is a supported fallback, not a separate design.
- 1100px and below: the details panel becomes a fixed overlay; page padding reduces; `.split`, settings and branding layouts become one column; the viewer side column is hidden; the status strip drops to three columns.
- 860px and below: the sidebar becomes an off-canvas drawer opened by `.topbar__menu`; the search drops its scope and shortcut hint; toolbars wrap; tiles use a 150px minimum; the upload panel spans the width; form rows stack; the auth brand panel is hidden; dialogs align to the bottom.
- 720px and below: status strip, TLS grid and theme grid become one column; connection rows stack.
- Tables scroll horizontally inside their panel instead of reflowing.

### Conventions

- Tokens only. `screens.css` contains no raw hex values (checked with grep); colors, spacing, type and radii come from [tokens](tokens.md).
- The prototype still has 322 inline `style=` attributes across the HTML. The worst files are files.html (22), files-upload.html (20), home.html (15), admin-audit.html (11), admin-branding.html (11), share-public.html (10) and states.html (10). Each one becomes a class (or a component prop) when this is ported to React.
- A pattern used on one screen stays in `screens.css`. Once a second screen needs it, promote it to `app.css`.
