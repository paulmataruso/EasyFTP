// SPDX-License-Identifier: AGPL-3.0-only

import { useRef, useState, type KeyboardEvent, type MouseEvent, type ReactNode } from 'react'
import { Icon } from '../Icon'
import { cx } from './cx'

export interface TileItem {
  id: string
  name: string
  sub?: string
  /** Lucide icon id and optional file-type class such as "ft-pdf". */
  icon: string
  iconClassName?: string
  /** Thumbnail content (usually an img). Without it the icon is shown large. */
  thumb?: ReactNode
  /** Small outline badge next to the name, e.g. "v3". */
  tag?: string
}

export interface TilesProps {
  items: readonly TileItem[]
  label: string
  selectedIds?: ReadonlySet<string>
  onSelectionChange?: (ids: Set<string>) => void
  onActivate?: (item: TileItem) => void
}

/** Grid view. Arrow keys move between tiles, Space toggles, Enter opens. */
export function Tiles({ items, label, selectedIds, onSelectionChange, onActivate }: TilesProps) {
  const selected = selectedIds ?? new Set<string>()
  const [focusId, setFocusId] = useState<string | null>(null)
  const root = useRef<HTMLDivElement>(null)
  const anchor = useRef<string | null>(null)
  const tabbable = focusId && items.some((i) => i.id === focusId) ? focusId : (items.find((i) => selected.has(i.id)) ?? items[0])?.id

  function pick(id: string, mode: 'replace' | 'toggle' | 'range') {
    if (!onSelectionChange) return
    if (mode === 'range' && anchor.current) {
      const a = items.findIndex((i) => i.id === anchor.current)
      const b = items.findIndex((i) => i.id === id)
      if (a >= 0 && b >= 0) {
        const next = new Set(selected)
        for (const it of items.slice(Math.min(a, b), Math.max(a, b) + 1)) next.add(it.id)
        onSelectionChange(next)
        return
      }
    }
    anchor.current = id
    if (mode === 'toggle') {
      const next = new Set(selected)
      if (!next.delete(id)) next.add(id)
      onSelectionChange(next)
    } else onSelectionChange(new Set([id]))
  }

  function columns(): number {
    const els = Array.from(root.current?.querySelectorAll<HTMLElement>('.tile') ?? [])
    if (els.length === 0) return 1
    const top = els[0]!.offsetTop
    return Math.max(1, els.filter((e) => e.offsetTop === top).length)
  }

  function onKeyDown(e: KeyboardEvent<HTMLDivElement>, index: number, id: string, item: TileItem) {
    if (e.target !== e.currentTarget) return
    const cols = columns()
    const deltas: Record<string, number> = { ArrowRight: 1, ArrowLeft: -1, ArrowDown: cols, ArrowUp: -cols }
    let next: number | null = null
    if (e.key in deltas) next = index + deltas[e.key]!
    else if (e.key === 'Home') next = 0
    else if (e.key === 'End') next = items.length - 1
    if (next != null) {
      e.preventDefault()
      const t = items[Math.max(0, Math.min(items.length - 1, next))]!
      if (e.shiftKey) {
        anchor.current ??= id
        pick(t.id, 'range')
      }
      setFocusId(t.id)
      root.current?.querySelectorAll<HTMLElement>('.tile')[items.indexOf(t)]?.focus()
    } else if (e.key === ' ') {
      e.preventDefault()
      pick(id, 'toggle')
    } else if (e.key === 'Enter') {
      e.preventDefault()
      onActivate?.(item)
    }
  }

  function onClick(e: MouseEvent, id: string) {
    if ((e.target as HTMLElement).closest('input')) return
    setFocusId(id)
    pick(id, e.shiftKey ? 'range' : e.ctrlKey || e.metaKey ? 'toggle' : 'replace')
  }

  return (
    <div className="tiles" ref={root} role="group" aria-label={label}>
      {items.map((it, i) => {
        const isSel = selected.has(it.id)
        return (
          <div
            key={it.id}
            className={cx('tile', isSel && 'is-selected')}
            role="group"
            aria-label={it.name}
            aria-selected={isSel}
            tabIndex={it.id === tabbable ? 0 : -1}
            onKeyDown={(e) => onKeyDown(e, i, it.id, it)}
            onFocus={(e) => {
              if (e.target === e.currentTarget) setFocusId(it.id)
            }}
            onClick={(e) => onClick(e, it.id)}
            onDoubleClick={() => onActivate?.(it)}
          >
            <input
              type="checkbox"
              className="check tile__check"
              aria-label={`Select ${it.name}`}
              tabIndex={-1}
              checked={isSel}
              onChange={() => undefined}
              onClick={(e) => pick(it.id, e.shiftKey ? 'range' : 'toggle')}
            />
            <div className={cx('tile__thumb', !it.thumb && 'tile__thumb--icon')}>
              {it.thumb ?? <Icon name={it.icon} className={it.iconClassName} />}
            </div>
            <div className="tile__body">
              <Icon name={it.icon} className={it.iconClassName} />
              <span className="name">{it.name}</span>
              {it.tag && <span className="badge badge--outline tag">{it.tag}</span>}
              {it.sub && <span className="sub">{it.sub}</span>}
            </div>
          </div>
        )
      })}
    </div>
  )
}
