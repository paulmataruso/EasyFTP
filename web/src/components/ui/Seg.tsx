// SPDX-License-Identifier: AGPL-3.0-only

import { Icon } from '../Icon'

export interface SegOption<V extends string = string> {
  value: V
  /** Visible text. Optional when `icon` is set. */
  label?: string
  icon?: string
  /** Accessible name; required for icon-only options. */
  ariaLabel?: string
}

export interface SegProps<V extends string = string> {
  options: SegOption<V>[]
  value: V
  onChange: (value: V) => void
  /** Accessible name of the group. */
  label: string
}

export function Seg<V extends string = string>({ options, value, onChange, label }: SegProps<V>) {
  return (
    <div className="seg" role="group" aria-label={label}>
      {options.map((o) => (
        <button
          key={o.value}
          type="button"
          aria-pressed={o.value === value}
          aria-label={o.ariaLabel ?? (o.label ? undefined : o.value)}
          onClick={() => onChange(o.value)}
        >
          {o.icon && <Icon name={o.icon} />}
          {o.label}
        </button>
      ))}
    </div>
  )
}
