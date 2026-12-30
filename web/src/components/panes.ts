// SPDX-License-Identifier: AGPL-3.0-only

export interface PaneConfig {
  name: 'nav' | 'tree' | 'details' | 'versions'
  /** Which side of the content the pane sits on; its divider is on the content side. */
  side: 'start' | 'end'
  storageKey: string
  defaultWidth: number
  min: number
  max: number
  /** Accessible name of the divider. */
  label: string
}

export const PANES = {
  nav: { name: 'nav', side: 'start', storageKey: 'ef-nav-w', defaultWidth: 248, min: 200, max: 420, label: 'Resize main navigation' },
  tree: { name: 'tree', side: 'start', storageKey: 'ef-tree-w', defaultWidth: 240, min: 180, max: 480, label: 'Resize folder tree' },
  details: { name: 'details', side: 'end', storageKey: 'ef-details-w', defaultWidth: 340, min: 280, max: 560, label: 'Resize details panel' },
  // The preview's side panel shares the details width.
  versions: { name: 'versions', side: 'end', storageKey: 'ef-details-w', defaultWidth: 340, min: 280, max: 560, label: 'Resize versions panel' },
} satisfies Record<string, PaneConfig>

/** At or below this width the main navigation is hidden behind a toggle (the same query as panes.css). */
export const NAV_OVERLAY_QUERY = '(max-width: 900px)'
