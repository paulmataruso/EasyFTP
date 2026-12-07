// SPDX-License-Identifier: AGPL-3.0-only

import { Fragment } from 'react'
import { Icon } from '../Icon'
import { DropdownMenu, type MenuEntry } from './Menu'

export interface Crumb {
  label: string
  href?: string
  onClick?: () => void
}

export interface BreadcrumbsProps {
  /** Ancestors, root first. */
  items: Crumb[]
  /** The current folder (not a link). */
  current: string
  /** When given, the current folder opens this menu. */
  currentMenu?: MenuEntry[]
  label?: string
}

export function Breadcrumbs({ items, current, currentMenu, label = 'Folder path' }: BreadcrumbsProps) {
  return (
    <nav className="crumbs" aria-label={label}>
      {items.map((c, i) => (
        <Fragment key={`${i}-${c.label}`}>
          <a
            href={c.href ?? '#'}
            onClick={(e) => {
              if (c.onClick) {
                e.preventDefault()
                c.onClick()
              }
            }}
          >
            {c.label}
          </a>
          <Icon name="chevron-right" className="sep" />
        </Fragment>
      ))}
      {currentMenu ? (
        <DropdownMenu
          items={currentMenu}
          label={`${current} actions`}
          trigger={(p) => (
            <span
              aria-current="page"
              role="button"
              tabIndex={0}
              {...p}
              onKeyDown={(e) => {
                if (e.key === 'Enter' || e.key === ' ') {
                  e.preventDefault()
                  p.onClick()
                } else p.onKeyDown(e)
              }}
            >
              {current}
              <Icon name="chevron-down" size="sm" />
            </span>
          )}
        />
      ) : (
        <span aria-current="page">{current}</span>
      )}
    </nav>
  )
}
