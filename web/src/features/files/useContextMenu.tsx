// SPDX-License-Identifier: AGPL-3.0-only

import { useCallback, useEffect, useState, type MouseEvent, type ReactNode } from 'react'
import { Menu, type MenuEntry } from '../../components/ui'

/**
 * A right-click context menu that can be dropped onto any list or link: call `open(event, items)` from an
 * `onContextMenu` handler, and render `node` in the component. The menu closes on outside click, scroll, resize or
 * Escape, matching the file browser's own menu. Opening with no items is a no-op (the native menu is suppressed only
 * when there is something to show).
 */
export function useContextMenu() {
  const [menu, setMenu] = useState<{ x: number; y: number; items: MenuEntry[] } | null>(null)

  useEffect(() => {
    if (!menu) return
    const close = (e: Event) => {
      if (e.type === 'mousedown' && (e.target as HTMLElement | null)?.closest('[role="menu"]')) return
      setMenu(null)
    }
    window.addEventListener('mousedown', close)
    window.addEventListener('scroll', close, true)
    window.addEventListener('resize', close)
    return () => {
      window.removeEventListener('mousedown', close)
      window.removeEventListener('scroll', close, true)
      window.removeEventListener('resize', close)
    }
  }, [menu])

  const open = useCallback((e: MouseEvent, items: MenuEntry[]) => {
    if (items.length === 0) return
    e.preventDefault()
    e.stopPropagation()
    setMenu({ x: e.clientX, y: e.clientY, items })
  }, [])

  const node: ReactNode = menu ? (
    <Menu key={`${menu.x}:${menu.y}`} items={menu.items} onClose={() => setMenu(null)} style={{ position: 'fixed', left: menu.x, top: menu.y, zIndex: 50 }} />
  ) : null

  return { open, close: () => setMenu(null), node, isOpen: menu !== null }
}

/** The row a right-click landed on: resolves the `data-row-id` of the nearest DataTable row or grid tile to its item. */
export function rowFromEvent<T>(e: MouseEvent, rows: readonly T[], getId: (row: T) => string): T | undefined {
  const el = (e.target as HTMLElement).closest<HTMLElement>('[data-row-id]')
  const id = el?.dataset.rowId
  if (id === undefined) return undefined
  return rows.find((r) => getId(r) === id)
}
