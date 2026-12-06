# UI components

Typed React components that port the static prototype (`design/prototype`) onto the existing
classes in `src/styles/app.css` and `screens.css`. They add markup, state, keyboard and ARIA
behaviour only; there is no styling here beyond layout offsets for popovers and toasts. React only, no dependencies.

Import from `components/ui` (`index.ts`). `Gallery.tsx` renders everything for visual checks and is not routed.

| Area | Components |
|---|---|
| Actions | `Button` (primary, default, ghost, danger, danger-quiet; sm, md, lg, new; `icon`, `iconEnd`), `IconButton` (`aria-label` required), `Seg` |
| Indicators | `Badge`, `Status`, `Avatar`, `ChannelTag` (Web, SFTP, FTPS, WebDAV) |
| Navigation | `Breadcrumbs` (current folder can open a menu), `Tabs` and `TabPanel` (roving tabindex, automatic activation), `Pager` |
| Toolbars | `Toolbar`, `ToolbarSpacer`, `SelectionBar`, `Chip`, `FilterChip` |
| Data | `DataTable`, `Tiles`, `DetailsPanel`, `KeyValue` |
| Overlays | `Menu`, `DropdownMenu`, `Dialog`, `ConfirmDialog`, `ToastProvider`, `useToast`, `Toast` |
| Feedback | `Banner`, `Progress` (determinate, indeterminate, line, meter), `EmptyState`, `Skeleton` |
| Uploads | `UploadPanel` (expanded and collapsed, per-file pause, resume, retry, remove), `DropOverlay` |
| Forms | `TextField`, `PasswordField`, `Select`, `Checkbox`, `Radio`, `RadioCard`, `Switch`, `FieldError`, `HelpText`, `FormRow`, `CopyField` |

## Behaviour notes

- **DataTable** is generic and controlled: you pass `rows`, `selectedIds`, `sort` and callbacks. It
  renders a `role="grid"` table with `aria-sort` headers, a select-all checkbox with the mixed state,
  click, ctrl/cmd-click and shift-click (range) selection, and a roving-tabindex row model:
  Arrow keys, Home and End move, Shift extends, Space toggles, Ctrl+A selects all, Enter activates, Escape clears.
  Virtualisation: pass only the visible window as `rows`, plus `allRowIds` (ordered ids of every row, for
  select-all and ranges), `rowCount`, `rowOffset`, and `spacerBefore` / `spacerAfter` (pixel heights). Sorting is yours to apply.
- **Menu / DropdownMenu**: arrows, Home, End, typeahead, Enter and Space select, Escape closes and returns focus to
  the trigger, Tab closes, outside click closes. `trigger` is a render prop; spread the props onto any element.
- **Dialog** uses native `<dialog>` and `showModal()` (browser focus trap, inert page, Escape). Focus returns to the opener.
  Control it with `open` and `onClose`. It uses the `.dialog-backdrop` and `.dialog` classes.
- **Toast**: wrap the app in `ToastProvider`; call `useToast().show({ message, actionLabel, onAction })`. The polite
  live region is mounted before any toast so announcements are reliable.
- **UploadPanel** is presentational: statuses are `uploading`, `paused`, `connection-lost`, `waiting`, `scanning`, `done`, `failed`.

## Gaps in the stylesheets

See the report from the build: `.tab` has no `cursor: pointer`; `.radio-card .body/.title/.desc` are only styled inside `.tls-grid`;
`dialog.dialog-backdrop::backdrop` needs a transparent background; the details action row has no class.
