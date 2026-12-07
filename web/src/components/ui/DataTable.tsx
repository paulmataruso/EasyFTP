// SPDX-License-Identifier: AGPL-3.0-only

import { useRef, useState, type KeyboardEvent, type MouseEvent, type ReactNode } from 'react'
import { Icon } from '../Icon'
import { cx } from './cx'

export type SortDirection = 'ascending' | 'descending'
export interface SortState {
  columnId: string
  direction: SortDirection
}

export interface Column<T> {
  id: string
  header: ReactNode
  /** Accessible header text when `header` is not plain text. */
  headerLabel?: string
  cell: (row: T) => ReactNode
  sortable?: boolean
  /** Right-aligned tabular numbers. */
  numeric?: boolean
  /** CSS width, e.g. "180px". */
  width?: string
}

export interface DataTableProps<T> {
  /** Accessible name of the table. */
  label: string
  columns: Column<T>[]
  /**
   * The rows to render. For virtualisation pass only the visible window here and set
   * `allRowIds`, `rowOffset`, `rowCount`, `spacerBefore` and `spacerAfter`.
   */
  rows: readonly T[]
  getRowId: (row: T) => string
  /** Row name used in checkbox labels ("Select <name>"). */
  getRowLabel?: (row: T) => string
  selectable?: boolean
  selectedIds?: ReadonlySet<string>
  onSelectionChange?: (ids: Set<string>) => void
  sort?: SortState
  onSortChange?: (sort: SortState) => void
  /** Hover/focus actions shown in the last column. */
  rowActions?: (row: T) => ReactNode
  /** Enter key or double click on a row. */
  onRowActivate?: (row: T) => void
  density?: 'default' | 'compact' | 'tight'
  plain?: boolean
  busy?: boolean
  /** Ordered ids of ALL rows (for select-all and shift ranges). Defaults to the ids of `rows`. */
  allRowIds?: readonly string[]
  /** Index of rows[0] within the full list, for aria-rowindex. */
  rowOffset?: number
  /** Total row count, for aria-rowcount. */
  rowCount?: number
  /** Height in px of the rows scrolled above / below the window. */
  spacerBefore?: number
  spacerAfter?: number
  /** Class on the table-wrap element. */
  wrapClassName?: string
  footer?: ReactNode
}

const EMPTY: ReadonlySet<string> = new Set()

export function DataTable<T>({
  label,
  columns,
  rows,
  getRowId,
  getRowLabel,
  selectable = true,
  selectedIds = EMPTY,
  onSelectionChange,
  sort,
  onSortChange,
  rowActions,
  onRowActivate,
  density = 'default',
  plain,
  busy,
  allRowIds,
  rowOffset = 0,
  rowCount,
  spacerBefore = 0,
  spacerAfter = 0,
  wrapClassName,
  footer,
}: DataTableProps<T>) {
  const ids = allRowIds ?? rows.map(getRowId)
  const anchor = useRef<string | null>(null)
  const [focusId, setFocusId] = useState<string | null>(null)
  const body = useRef<HTMLTableSectionElement>(null)
  const hasActions = rowActions != null
  const colSpan = columns.length + (selectable ? 1 : 0) + (hasActions ? 1 : 0)

  const selectedCount = ids.filter((id) => selectedIds.has(id)).length
  const allSelected = ids.length > 0 && selectedCount === ids.length
  const mixed = selectedCount > 0 && !allSelected

  // Roving tabindex: the focused row if still present, else the first selected, else the first row.
  const rowIds = rows.map(getRowId)
  const tabbableId =
    focusId && rowIds.includes(focusId) ? focusId : (rowIds.find((id) => selectedIds.has(id)) ?? rowIds[0])

  function emit(next: Set<string>) {
    onSelectionChange?.(next)
  }

  function range(fromId: string, toId: string): string[] {
    const a = ids.indexOf(fromId)
    const b = ids.indexOf(toId)
    if (a < 0 || b < 0) return [toId]
    return ids.slice(Math.min(a, b), Math.max(a, b) + 1)
  }

  /** Shared by checkbox clicks, row clicks and keyboard. */
  function select(id: string, mode: 'replace' | 'toggle' | 'range') {
    if (!selectable) return
    if (mode === 'range' && anchor.current) {
      const next = new Set(selectedIds)
      for (const r of range(anchor.current, id)) next.add(r)
      emit(next)
      return
    }
    anchor.current = id
    if (mode === 'toggle') {
      const next = new Set(selectedIds)
      if (next.has(id)) next.delete(id)
      else next.add(id)
      emit(next)
    } else emit(new Set([id]))
  }

  function toggleAll() {
    emit(allSelected || mixed ? new Set() : new Set(ids))
  }

  function onSort(col: Column<T>) {
    if (!col.sortable || !onSortChange) return
    const dir: SortDirection = sort?.columnId === col.id && sort.direction === 'ascending' ? 'descending' : 'ascending'
    onSortChange({ columnId: col.id, direction: dir })
  }

  function focusRow(id: string) {
    setFocusId(id)
    const el = Array.from(body.current?.querySelectorAll<HTMLElement>('tr[data-row-id]') ?? []).find(
      (r) => r.dataset.rowId === id,
    )
    el?.focus()
  }

  function onRowKeyDown(e: KeyboardEvent<HTMLTableRowElement>, row: T, index: number) {
    if (e.target !== e.currentTarget) return // keys inside buttons and inputs are theirs
    const id = getRowId(row)
    const go = (i: number) => {
      const target = rows[Math.max(0, Math.min(rows.length - 1, i))]
      if (!target) return
      const tid = getRowId(target)
      e.preventDefault()
      if (e.shiftKey && selectable) {
        if (!anchor.current) anchor.current = id
        const next = new Set(range(anchor.current, tid))
        emit(next)
      }
      focusRow(tid)
    }
    switch (e.key) {
      case 'ArrowDown':
        go(index + 1)
        break
      case 'ArrowUp':
        go(index - 1)
        break
      case 'Home':
        go(0)
        break
      case 'End':
        go(rows.length - 1)
        break
      case ' ':
        e.preventDefault()
        select(id, 'toggle')
        break
      case 'Enter':
        if (onRowActivate) {
          e.preventDefault()
          onRowActivate(row)
        }
        break
      case 'a':
      case 'A':
        if (e.ctrlKey || e.metaKey) {
          e.preventDefault()
          emit(new Set(ids))
        }
        break
      case 'Escape':
        if (selectedCount > 0) emit(new Set())
        break
    }
  }

  function onRowClick(e: MouseEvent<HTMLTableRowElement>, id: string) {
    if ((e.target as HTMLElement).closest('button, a, input, [role="button"], [role="menu"]')) return
    setFocusId(id)
    select(id, e.shiftKey ? 'range' : e.ctrlKey || e.metaKey ? 'toggle' : 'replace')
  }

  return (
    <div className={cx('table-wrap', wrapClassName)}>
      <table
        className={cx(
          'table',
          density === 'compact' && 'table--compact',
          density === 'tight' && 'table--tight',
          plain && 'table--plain',
        )}
        role="grid"
        aria-label={label}
        aria-multiselectable={selectable || undefined}
        aria-busy={busy || undefined}
        aria-rowcount={rowCount != null ? rowCount + 1 : undefined}
      >
        <thead>
          <tr aria-rowindex={rowCount != null ? 1 : undefined}>
            {selectable && (
              <th className="col-check">
                <input
                  type="checkbox"
                  className={cx('check', mixed && 'is-mixed')}
                  aria-label="Select all"
                  aria-checked={mixed ? 'mixed' : allSelected}
                  checked={allSelected}
                  onChange={toggleAll}
                  ref={(el) => {
                    if (el) el.indeterminate = mixed
                  }}
                />
              </th>
            )}
            {columns.map((c) => {
              const sorted = sort?.columnId === c.id ? sort.direction : undefined
              const sortable = c.sortable && onSortChange
              return (
                <th
                  key={c.id}
                  className={cx(sortable && 'sortable', c.numeric && 'num')}
                  style={{ width: c.width, textAlign: c.numeric ? 'right' : undefined }}
                  aria-sort={c.sortable ? (sorted ?? 'none') : undefined}
                  scope="col"
                >
                  {sortable ? (
                    <span
                      className="sort"
                      role="button"
                      tabIndex={0}
                      aria-label={c.headerLabel ? `Sort by ${c.headerLabel}` : undefined}
                      onClick={() => onSort(c)}
                      onKeyDown={(e) => {
                        if (e.key === 'Enter' || e.key === ' ') {
                          e.preventDefault()
                          onSort(c)
                        }
                      }}
                    >
                      {c.header}
                      {sorted && <Icon name={sorted === 'ascending' ? 'arrow-up' : 'arrow-down'} size="sm" />}
                    </span>
                  ) : (
                    c.header
                  )}
                </th>
              )
            })}
            {hasActions && (
              <th className="col-actions">
                <span className="visually-hidden">Actions</span>
              </th>
            )}
          </tr>
        </thead>
        <tbody ref={body}>
          {spacerBefore > 0 && (
            <tr aria-hidden="true">
              <td colSpan={colSpan} style={{ height: spacerBefore, padding: 0, border: 0 }} />
            </tr>
          )}
          {rows.map((row, i) => {
            const id = getRowId(row)
            const selected = selectedIds.has(id)
            const name = getRowLabel?.(row) ?? id
            return (
              <tr
                key={id}
                data-row-id={id}
                tabIndex={id === tabbableId ? 0 : -1}
                aria-selected={selectable ? selected : undefined}
                aria-rowindex={rowCount != null ? rowOffset + i + 2 : undefined}
                className={cx(selected && 'is-selected')}
                onKeyDown={(e) => onRowKeyDown(e, row, i)}
                onFocus={(e) => {
                  if (e.target === e.currentTarget) setFocusId(id)
                }}
                onClick={(e) => onRowClick(e, id)}
                onDoubleClick={onRowActivate ? () => onRowActivate(row) : undefined}
              >
                {selectable && (
                  <td>
                    <input
                      type="checkbox"
                      className="check"
                      aria-label={`Select ${name}`}
                      checked={selected}
                      tabIndex={-1}
                      onChange={() => undefined}
                      onClick={(e) => select(id, e.shiftKey ? 'range' : 'toggle')}
                    />
                  </td>
                )}
                {columns.map((c) => (
                  <td key={c.id} className={cx(c.numeric && 'num')} style={c.numeric ? { textAlign: 'right' } : undefined}>
                    {c.cell(row)}
                  </td>
                ))}
                {hasActions && (
                  <td className="col-actions">
                    <span className="row-actions">{rowActions(row)}</span>
                  </td>
                )}
              </tr>
            )
          })}
          {spacerAfter > 0 && (
            <tr aria-hidden="true">
              <td colSpan={colSpan} style={{ height: spacerAfter, padding: 0, border: 0 }} />
            </tr>
          )}
        </tbody>
      </table>
      {footer && <div className="table-foot">{footer}</div>}
    </div>
  )
}
