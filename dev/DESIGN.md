---
name: EasyFTP
description: A quiet cool-neutral file-manager shell that a construction company's own logo and brand colour take over.
colors:
  brand-default: "#2563eb"
  brand-fill: "#2563eb"
  brand-fill-hover: "#1d4fd0"
  brand-on-fill: "#ffffff"
  brand-text: "#1f5ad6"
  brand-subtle: "#ebf2ff"
  brand-subtle-hover: "#dde8fe"
  brand-border: "#9dbaf7"
  brand-fill-dark: "#2f6cf0"
  brand-text-dark: "#86adff"
  brand-subtle-dark: "#17264a"
  canvas: "#ffffff"
  sidebar: "#fafbfc"
  subtle: "#f4f6f8"
  muted: "#edf0f3"
  rule: "#e3e7eb"
  rule-strong: "#d5dae0"
  input-border: "#858d99"
  ink: "#171a20"
  ink-secondary: "#4e5663"
  ink-tertiary: "#5f6774"
  ink-disabled: "#858d99"
  canvas-dark: "#131619"
  sidebar-dark: "#0e1114"
  subtle-dark: "#171a20"
  elevated-dark: "#1e2229"
  rule-dark: "#252a32"
  ink-dark: "#e8ebef"
  ink-secondary-dark: "#b3bbc6"
  ink-tertiary-dark: "#949daa"
  success: "#147843"
  success-wash: "#e8f6ed"
  warning: "#a65b00"
  warning-wash: "#fff4dc"
  danger: "#c4291f"
  danger-solid-hover: "#a3221a"
  danger-wash: "#fdeceb"
  info: "#2563eb"
  info-wash: "#ebf2ff"
  filetype-pdf: "#d1372d"
  filetype-image: "#7b4fd6"
  filetype-sheet: "#17804a"
  filetype-doc: "#2b66d1"
  filetype-slides: "#d2691b"
  filetype-archive: "#a8741a"
  filetype-cad: "#0e8a8a"
  filetype-video: "#c03578"
typography:
  page-title:
    fontFamily: "Inter, ui-sans-serif, system-ui, sans-serif"
    fontSize: "20px"
    fontWeight: 600
    lineHeight: "28px"
    letterSpacing: "-0.019em"
  display:
    fontFamily: "Inter, ui-sans-serif, system-ui, sans-serif"
    fontSize: "30px"
    fontWeight: 600
    lineHeight: "38px"
    letterSpacing: "-0.019em"
  headline:
    fontFamily: "Inter, ui-sans-serif, system-ui, sans-serif"
    fontSize: "24px"
    fontWeight: 600
    lineHeight: "32px"
    letterSpacing: "-0.019em"
  title:
    fontFamily: "Inter, ui-sans-serif, system-ui, sans-serif"
    fontSize: "16px"
    fontWeight: 600
    lineHeight: "24px"
    letterSpacing: "-0.019em"
  body:
    fontFamily: "Inter, ui-sans-serif, system-ui, sans-serif"
    fontSize: "14px"
    fontWeight: 400
    lineHeight: "20px"
    letterSpacing: "-0.011em"
  body-strong:
    fontFamily: "Inter, ui-sans-serif, system-ui, sans-serif"
    fontSize: "14px"
    fontWeight: 500
    lineHeight: "20px"
    letterSpacing: "-0.011em"
  label:
    fontFamily: "Inter, ui-sans-serif, system-ui, sans-serif"
    fontSize: "13px"
    fontWeight: 500
    lineHeight: "18px"
    letterSpacing: "-0.011em"
  caption:
    fontFamily: "Inter, ui-sans-serif, system-ui, sans-serif"
    fontSize: "12px"
    fontWeight: 400
    lineHeight: "16px"
    letterSpacing: "-0.011em"
  mono:
    fontFamily: "ui-monospace, SFMono-Regular, Cascadia Mono, Menlo, Consolas, monospace"
    fontSize: "13px"
    fontWeight: 400
    lineHeight: "18px"
    letterSpacing: "0em"
rounded:
  xs: "4px"
  sm: "6px"
  md: "8px"
  lg: "12px"
  full: "999px"
spacing:
  "0-5": "2px"
  "1": "4px"
  "1-5": "6px"
  "2": "8px"
  "2-5": "10px"
  "3": "12px"
  "4": "16px"
  "5": "20px"
  "6": "24px"
  "8": "32px"
  "10": "40px"
  "12": "48px"
  "16": "64px"
components:
  button-default:
    backgroundColor: "{colors.canvas}"
    textColor: "{colors.ink}"
    rounded: "{rounded.sm}"
    height: "32px"
    padding: "0 12px"
  button-primary:
    backgroundColor: "{colors.brand-fill}"
    textColor: "{colors.brand-on-fill}"
    rounded: "{rounded.sm}"
    height: "32px"
    padding: "0 12px"
  button-primary-hover:
    backgroundColor: "{colors.brand-fill-hover}"
  button-new:
    backgroundColor: "{colors.canvas}"
    textColor: "{colors.ink}"
    rounded: "{rounded.md}"
    height: "40px"
    padding: "0 16px 0 12px"
  button-danger:
    backgroundColor: "{colors.danger}"
    textColor: "{colors.canvas}"
    rounded: "{rounded.sm}"
    height: "32px"
    padding: "0 12px"
  input:
    backgroundColor: "{colors.canvas}"
    textColor: "{colors.ink}"
    rounded: "{rounded.sm}"
    height: "40px"
    padding: "0 12px"
  search:
    backgroundColor: "{colors.subtle}"
    textColor: "{colors.ink}"
    rounded: "{rounded.md}"
    height: "40px"
    padding: "0 8px 0 12px"
  nav-item:
    textColor: "{colors.ink-secondary}"
    rounded: "{rounded.sm}"
    height: "32px"
  nav-item-active:
    backgroundColor: "{colors.brand-subtle}"
    textColor: "{colors.brand-text}"
  table-row-selected:
    backgroundColor: "{colors.brand-subtle}"
    height: "40px"
  chip:
    backgroundColor: "{colors.canvas}"
    textColor: "{colors.ink-secondary}"
    rounded: "{rounded.sm}"
    height: "28px"
  chip-on:
    backgroundColor: "{colors.brand-subtle}"
    textColor: "{colors.brand-text}"
  badge-success:
    backgroundColor: "{colors.success-wash}"
    textColor: "{colors.success}"
    rounded: "{rounded.full}"
    height: "20px"
  badge-warning:
    backgroundColor: "{colors.warning-wash}"
    textColor: "{colors.warning}"
    rounded: "{rounded.full}"
    height: "20px"
  badge-danger:
    backgroundColor: "{colors.danger-wash}"
    textColor: "{colors.danger}"
    rounded: "{rounded.full}"
    height: "20px"
  menu:
    backgroundColor: "{colors.canvas}"
    rounded: "{rounded.md}"
    padding: "4px"
  dialog:
    backgroundColor: "{colors.canvas}"
    rounded: "{rounded.lg}"
    width: "520px"
  upload-panel:
    backgroundColor: "{colors.canvas}"
    rounded: "{rounded.lg}"
    width: "400px"
  panel:
    backgroundColor: "{colors.canvas}"
    rounded: "{rounded.md}"
---

# Design System: EasyFTP

## Overview

**Creative North Star: "The Neutral Shell"**

The interface is a quiet, cool-grey file manager built to the craft of Google Drive, Egnyte and Dropbox on the web, and it is deliberately the category standard. It is a shell that belongs to whichever construction company deploys it: the company's logo and one brand colour own the identity, and everything else steps back. A client opens it to find the latest drawing within seconds, so density, legibility and predictable rows matter more than character.

Ground is white, structure is 1px cool-grey rules, ink is near-black. There is one accent, the brand colour, and it appears only on primary actions, selection and focus. Green, amber and red exist only to report state. Depth appears only on layers that float. Light is the default theme (office desktops in daylight, white-page documents); the dark theme is built from the same tokens.

The product is desktop and laptop only, with a 1024px minimum window and no phone or tablet layout. The product name "EasyFTP" never appears in the shell; the company logo and name do. The name appears only on the About/licence page (and the prototype's own screen index).

**Key Characteristics:**
- Cool-neutral greys (hue about 255) for every surface and rule; no decorative colour.
- One brand accent, server-derived per company, limited to primary action, selection and focus.
- Inter (self-hosted, optical sizing) at a 14/20 base with tabular numerals on numeric columns.
- 6-8px control radius; 12px on dialogs and the upload panel.
- Flat at rest; soft shadows only on menus, dialogs, the upload panel and toasts.
- Lucide line icons at 1.75 stroke, inline SVG sprite, always `currentColor`.
- Three token layers: primitives, semantic (light/dark), component. Application CSS holds no raw colours.

## Colors

A white-and-cool-grey field with a single replaceable accent and four state hues. Hex values are in the frontmatter; they describe the default blue brand in the light theme unless suffixed `-dark`.

### Primary (brand, replaceable)
- **Company Brand Blue** (`brand-default` #2563eb): the default, neutral white-label blue. It is the colour the company entered. In a deployment the server replaces the whole `--brand-*` set.
- **Brand Fill** (`brand-fill`, hover `brand-fill-hover`, text on it `brand-on-fill`): primary buttons, checkbox fill, active markers. Always at least 4.5:1 against its on-colour.
- **Brand Text** (`brand-text` #1f5ad6): brand-coloured text, links, active nav label, tab underline, focus ring, progress fill, checkbox border on the canvas. At least 4.5:1.
- **Brand Subtle** (`brand-subtle`, hover `brand-subtle-hover`): selected rows, active nav item, selected chips, selection toolbar, drop-target wash.
- **Brand Border** (`brand-border`): selected-item borders and the drop-target outline.
- Dark counterparts (`brand-fill-dark`, `brand-text-dark`, `brand-subtle-dark`) are derived separately; the dark fill must reach 3:1 against the dark canvas.

### Neutral
- **Canvas** (`canvas` #ffffff; dark #131619): the main work area, inputs, panels.
- **Sidebar** (`sidebar` #fafbfc; dark #0e1114): the left rail.
- **Subtle / Muted** (`subtle` #f4f6f8, `muted` #edf0f3): wells, search field, code blocks, segmented-control track, neutral badges, progress track. The dialog/menu surface is canvas in light and #1e2229 (`elevated-dark`) in dark.
- **Rule / Rule Strong** (`rule` #e3e7eb, `rule-strong` #d5dae0): the 1px structural dividers and button/chip borders.
- **Input Border** (`input-border` #858d99; dark #6b7480): form-control boundaries, at least 3:1.
- **Ink** (`ink` #171a20), **Ink Secondary** (#4e5663), **Ink Tertiary** (#5f6774, meta text, at least 4.5:1 on canvas, sidebar and subtle), **Ink Disabled** (#858d99). Dark: #e8ebef, #b3bbc6, #949daa.

### State (never brand, never decoration)
- **Success** green `success` / `success-wash`, **Warning** amber `warning` / `warning-wash`, **Danger** red `danger` / `danger-wash` (solid and hover for destructive buttons), **Info** `info` / `info-wash` (banners). Each always appears with text or an icon; colour never carries meaning alone. Dark theme uses lighter text tones on near-black washes.

### File-type identifiers
- Eight tints (`filetype-pdf`, `-image`, `-sheet`, `-doc`, `-slides`, `-archive`, `-cad`, `-video`) plus a neutral text tone. They colour file-type icons only, always beside the filename, and are independent of the brand. Each is re-tuned lighter in dark.

### Brand derivation (server-side, OKLCH)
The admin enters one colour; the server derives the brand set once at save time and injects it. Hue is preserved; only lightness and chroma move. If white text on the colour fails 4.5:1: a light colour (L at or above 0.70) keeps its fill and flips the on-colour to a same-hue near-black; any other colour lowers L in 0.01 steps until white passes. Brand text lowers L until 4.5:1 on canvas, sidebar and subtle. Subtle is L 0.965 / 0.94 (chroma capped 0.03 / 0.045); border is L 0.78 (chroma capped 0.12). The logo is never recoloured. Prototype presets `ember` (fill #c2470a), `fernhill` (#1f5c3a) and `ashworth` (fill #f2c200, on-colour #1d1a0e) simulate this. Contrast check: 0 required failures; one advisory, the ashworth fill against white is 1.68:1, accepted because its dark label carries the identity.

### Named Rules
**The Three-Jobs Rule.** The brand accent does exactly three jobs: primary action, selection, focus. It never decorates headings, icons, cards or backgrounds.
**The State-Only Rule.** Green, amber and red mean state and nothing else. A brand that is itself green or red still keeps state colours separate in role.
**The Token-Only Rule.** Application CSS uses semantic and component tokens; it never contains a raw colour or a primitive.

## Typography

**Display / Body / Label Font:** Inter (variable, optical sizing, self-hosted woff2; fallback ui-sans-serif, system-ui, Segoe UI, Roboto)
**Mono Font:** the system monospace stack, for hashes and technical values.

**Character:** One family at a tight, utilitarian scale. Hierarchy comes from weight (400/500/600) and size, with slight negative tracking on all text and a little more on titles. The brand setting may swap in Public Sans, Source Sans 3 or Atkinson Hyperlegible via the font variable.

### Hierarchy
- **Display** (600, 30/38): reserved large heading, not used in the file manager chrome.
- **Headline** (600, 24/32): rare page-level headings on sparse pages.
- **Page title / breadcrumb** (600, 20/28): the page head h1 and the file-manager breadcrumb.
- **Title** (600, 16/24): dialog titles, empty-state headings, drop-target destination.
- **Body** (400, 14/20): default text and table cells. 500 for names and emphasis.
- **Label** (500, 13/18): field labels, table headers, section titles, meta lines (13/18 tertiary).
- **Caption** (12/16): counts, hints, badge text (500), menu group labels.

### Named Rules
**The Tabular Rule.** Every number column and counter uses tabular figures (`.num`).
**The Sentence-Case Rule.** Labels, headers and nav groups use sentence case at normal tracking; no uppercase transforms.

## Layout

A fixed app shell: a 248px sidebar (company logo in a 56px brand row, primary New/Upload button, project list, Shared, Trash, Activity, Team) beside a main column with a 56px top bar (global search up to 640px, account menu). Below it sit the page head or breadcrumb, a toolbar, and a sortable table. A 340px details panel docks on the right and a 400px upload panel docks bottom-right. Settings and admin pages use a content column capped at 1200px with 32px side padding; settings put a 208px sub-nav beside the form, branding puts a 468px live preview beside it, and the dashboard uses a 300px side column.

Spacing is a 4px-based scale (2, 4, 6, 8, 10, 12, 16, 20, 24, 32, 40, 48, 64). Rows are 40px by default and 32px compact (a user preference, also used in the audit log); standard controls are 32px, large and form controls 40px.

Desktop and laptop only, minimum window 1024px (`body { min-width: 1024px }`); narrower windows scroll sideways rather than reflow. At 1100px and below the details panel becomes a fixed overlay, page padding reduces and two-column layouts stack. There is no phone or tablet layout.

**The Login Rule.** Sign-in is the company logo centred at form width (form is 380px; logo max height 120px), then the form, then a support footer. There is no visible heading and no marketing copy; an off-screen h1 names the page for assistive tech.

## Elevation & Depth

Flat by default. Structure is carried by 1px rules and tonal steps (canvas, sidebar, subtle, muted), not shadows. Shadows appear only on layers that float above the page, and in dark they gain a 1px light ring.

### Shadow Vocabulary
- **Control** (`0 1px 2px rgba(16,24,40,0.06)`): the default button and the active segmented option only.
- **Menu** (`0 6px 16px -4px rgba(16,24,40,0.14), 0 2px 4px -2px rgba(16,24,40,0.08)`): menus, focused search field, sticky save bar.
- **Panel** (`0 18px 40px -10px rgba(16,24,40,0.24), 0 4px 10px -4px rgba(16,24,40,0.10)`): dialogs, upload panel, toasts, overlay details panel, drop-target card.
- **Hairline** (`0 0 0 1px rgba(16,24,40,0.06)`): the edge on menus and segmented options.

### Named Rules
**The Floating-Only Rule.** If a surface does not float above the page, it has no shadow.

## Shapes

Softly squared controls. Radius steps: 4px (checkbox, badge-like small marks, menu items), 6px (buttons, inputs, nav items, table row ends, chips), 8px (menus, panels, search, banners, tiles), 12px (dialogs, upload panel, drop target), full (badges, progress, avatars). Borders are 1px; the table row selected state fills with brand subtle rather than outlining. Dashed borders are for drop targets and empty logo/example slots only. Icons are Lucide line icons (16px default, 1.75 stroke, rounded caps), file icons 20px.

## Components

Motion: 120ms ease-out (`cubic-bezier(0.16,1,0.3,1)`) for hover and press on buttons, rows, chips; 180ms for menus and panels; 240ms for progress. No content entrance animation; `prefers-reduced-motion` collapses all transitions.

### Buttons
- **Shape:** 6px radius, 32px high (`sm` 28px, `lg` 40px), 12px side padding, 500 weight, 14px.
- **Default:** canvas fill, strong rule border, control shadow, grey icon. Hover is a grey wash.
- **Primary:** brand fill, on-colour text and icon, hover to brand-fill-hover. One per view region.
- **Ghost / Danger:** ghost is borderless secondary-ink; danger is solid red with white text; danger-quiet is red text on the default button.
- **New:** the sidebar's 40px, 8px-radius, 600-weight button.
- **Focus:** 2px brand-text outline, 2px offset, on every focusable element.

### Inputs / Fields
- **Style:** 40px high, 6px radius, 1px input-border (at least 3:1), canvas fill; 13px/500 label above, 6px gap.
- **Focus:** border and 1px ring in the brand focus colour. **Error:** danger border and ring plus an error line. Password field carries an inline show/hide icon button.
- **Search:** 40px, 8px radius, subtle fill, no border at rest; on focus goes to canvas with a rule and menu shadow.

### Navigation
- **Sidebar item:** 32px, 6px radius, secondary ink with grey icon; hover grey wash; active takes brand subtle fill and brand-text ink; counts are tabular 12px tertiary. Group labels are 12px 500 tertiary.
- **Tabs:** 40px, secondary ink; active is primary ink with a 2px brand-text underline.
- **Breadcrumb:** 20px/600 crumbs with 6px-radius hover wash.

### Tables and rows
- 36px sticky header (13px/500 secondary ink), 40px rows (32px compact), 1px row rules, 6px-rounded row ends. Hover is a grey wash; selected is brand subtle (hover deeper). Checkbox is 16px, 4px radius, brand fill when checked.

### Chips, Badges, Segmented control
- Chips: 28px, 6px radius, bordered; on-state takes brand subtle, brand border, brand-text. Badges: 20px pills with state wash and state ink, 12px text with a 12px icon. Segmented control: muted track, canvas thumb with control shadow.

### Panels, Banners, Toasts
- Panel: 1px rule, 8px radius, canvas. Banner: info/success/warning/danger wash, 8px radius, state icon. Toast: inverse surface, panel shadow.

### Menus and Dialogs
- Menu: 220px minimum, 8px radius, 32px items with 4px radius, danger items in red, separators and 12px/500 group labels. Dialog: 520px (720px wide), 12px radius, 24px side padding, title 16/24, footer right-aligned actions on an overlay scrim.

### Upload panel (signature)
- Docked bottom-right, 400px, top corners 12px, panel shadow, max height 440px. Each item is a 20px type icon, name, tabular speed/ETA/state line, a 4px progress bar (brand-text fill; state ink for paused/failed/done) and per-file actions. It persists across navigation.

### Drop target (signature)
- Dragging files shows a full-pane overlay inset 8px with a 2px dashed brand-border outline over a brand-subtle wash, and a centred panel-shadow card naming the exact destination folder in 16px/600.

### Details panel, Avatars, Empty states
- Details: 340px right column, left rule. Avatars: round, 24/32/40px, brand-subtle fill with brand-text initials (neutral variant for non-brand). Empty states: centred 420px, 40px muted icon at 1.4 stroke, 16/24 heading, secondary text, one action.

## Do's and Don'ts

### Do:
- **Do** let the company logo and brand colour own the shell; use the company name, never the product name, in titles and copy.
- **Do** use brand tokens only for primary actions, selection and focus; use brand-text (not brand fill) for coloured text and small graphics.
- **Do** read colour, radius, space and type from the semantic and component tokens in `tokens.css`.
- **Do** pair every state colour and file-type tint with text or an icon.
- **Do** keep every pair at AA (4.5:1 text, 3:1 boundaries and icons) in both themes and under every derived brand.
- **Do** give floating layers (menus, dialogs, upload panel, toasts) the shadow vocabulary above, and nothing else.
- **Do** use tabular figures on numbers and 40px rows by default.

### Don't:
- **Don't** use the brand accent decoratively (headings, icon tints, card backgrounds, illustration).
- **Don't** use green, amber or red for anything but state.
- **Don't** build dashboard card grids or any "construction" costume (hard hats, hazard stripes, blueprint textures).
- **Don't** put a heading, tagline or marketing copy on the login screen.
- **Don't** design a phone or tablet layout; the floor is a 1024px window.
- **Don't** add shadows to surfaces that do not float.
- **Don't** hard-code the product name or a raw colour in application CSS.
- **Don't** pull in CDN fonts or icons; Inter and Lucide are self-hosted.
