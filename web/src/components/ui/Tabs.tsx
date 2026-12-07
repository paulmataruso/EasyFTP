// SPDX-License-Identifier: AGPL-3.0-only

import { useId, useRef, type KeyboardEvent, type ReactNode } from 'react'
import { cx } from './cx'

export interface TabDef {
  id: string
  label: string
  count?: number
}

export interface TabsProps {
  tabs: TabDef[]
  value: string
  onChange: (id: string) => void
  /** Accessible name of the tab list. */
  label: string
  variant?: 'default' | 'inset' | 'page'
  /** Shared id prefix so TabPanel can be linked. Generated if omitted. */
  idPrefix?: string
}

/** Automatic-activation tabs with a roving tabindex. Arrow keys, Home and End move and select. */
export function Tabs({ tabs, value, onChange, label, variant = 'default', idPrefix }: TabsProps) {
  const generated = useId()
  const prefix = idPrefix ?? generated
  const list = useRef<HTMLDivElement>(null)

  function onKeyDown(e: KeyboardEvent<HTMLDivElement>) {
    const i = tabs.findIndex((t) => t.id === value)
    let next = -1
    if (e.key === 'ArrowRight') next = (i + 1) % tabs.length
    else if (e.key === 'ArrowLeft') next = (i - 1 + tabs.length) % tabs.length
    else if (e.key === 'Home') next = 0
    else if (e.key === 'End') next = tabs.length - 1
    if (next < 0) return
    e.preventDefault()
    const t = tabs[next]!
    onChange(t.id)
    list.current?.querySelectorAll<HTMLElement>('[role="tab"]')[next]?.focus()
  }

  return (
    <div
      ref={list}
      role="tablist"
      aria-label={label}
      className={cx('tabs', variant === 'inset' && 'tabs--inset', variant === 'page' && 'tabs--page')}
      onKeyDown={onKeyDown}
    >
      {tabs.map((t) => {
        const selected = t.id === value
        return (
          <a
            key={t.id}
            role="tab"
            id={`${prefix}-tab-${t.id}`}
            aria-selected={selected}
            aria-controls={`${prefix}-panel-${t.id}`}
            tabIndex={selected ? 0 : -1}
            className={cx('tab', selected && 'is-active')}
            onClick={() => onChange(t.id)}
          >
            {t.label}
            {t.count != null && <span className="count">{t.count}</span>}
          </a>
        )
      })}
    </div>
  )
}

export interface TabPanelProps {
  idPrefix: string
  tabId: string
  /** Currently selected tab id; the panel is hidden unless it matches. */
  value: string
  children: ReactNode
  className?: string
}

export function TabPanel({ idPrefix, tabId, value, children, className }: TabPanelProps) {
  return (
    <div
      role="tabpanel"
      id={`${idPrefix}-panel-${tabId}`}
      aria-labelledby={`${idPrefix}-tab-${tabId}`}
      hidden={value !== tabId}
      tabIndex={0}
      className={className}
    >
      {value === tabId ? children : null}
    </div>
  )
}
