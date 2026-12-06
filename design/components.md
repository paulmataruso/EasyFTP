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

See the section below, merged from the screen groups' extension stylesheets.
