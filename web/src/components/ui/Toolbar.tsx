// SPDX-License-Identifier: AGPL-3.0-only

import type { ButtonHTMLAttributes, HTMLAttributes, ReactNode, Ref } from 'react'
import { Icon } from '../Icon'
import { cx } from './cx'
import { IconButton } from './Button'
import { DropdownMenu, type MenuEntry } from './Menu'

export function Toolbar({ label, className, children, ...rest }: HTMLAttributes<HTMLDivElement> & { label: string }) {
  return (
    <div role="toolbar" aria-label={label} className={cx('toolbar', className)} {...rest}>
      {children}
    </div>
  )
}

export function ToolbarSpacer() {
  return <div className="toolbar__spacer" />
}

export interface SelectionBarProps {
  count: number
  onClear: () => void
  /** Action buttons, usually `<Button variant="ghost" size="sm">`. */
  children: ReactNode
}

export function SelectionBar({ count, onClear, children }: SelectionBarProps) {
  return (
    <div role="toolbar" aria-label="Selection" className="toolbar toolbar--selection">
      <IconButton icon="x" size="sm" aria-label="Clear selection" onClick={onClear} />
      <span className="count" role="status">
        {count} selected
      </span>
      {children}
    </div>
  )
}

export interface ChipProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  ref?: Ref<HTMLButtonElement>
  /** Filter is applied. */
  on?: boolean
  icon?: string
  /** Current value shown in bold, e.g. "Last 24 hours". */
  value?: string
  /** Show a chevron. */
  menu?: boolean
}

export function Chip({ on, icon, value, menu, className, type = 'button', children, ...rest }: ChipProps) {
  return (
    <button type={type} className={cx('chip', on && 'is-on', className)} aria-pressed={menu ? undefined : on} {...rest}>
      {icon && <Icon name={icon} />}
      {children}
      {value && (
        <>
          {' '}
          <span className="val">{value}</span>
        </>
      )}
      {menu && <Icon name="chevron-down" size="sm" />}
    </button>
  )
}

export interface FilterChipProps {
  label: string
  icon?: string
  /** Selected option label; chip shows as on when set. */
  value?: string
  options: MenuEntry[]
}

/** A chip that opens a dropdown of filter options. */
export function FilterChip({ label, icon, value, options }: FilterChipProps) {
  return (
    <DropdownMenu
      items={options}
      label={`${label} filter`}
      trigger={(p) => (
        <Chip menu on={value != null} icon={icon} value={value} {...p}>
          {label}
        </Chip>
      )}
    />
  )
}
