// SPDX-License-Identifier: AGPL-3.0-only

import type { CSSProperties, HTMLAttributes, ReactNode } from 'react'
import { Icon } from '../Icon'
import { cx } from './cx'

export type BannerTone = 'info' | 'warning' | 'danger' | 'success'

export interface BannerProps {
  tone?: BannerTone
  /** Full-width bar rather than an inline card. */
  bar?: boolean
  icon?: string
  /** Buttons on the right. */
  actions?: ReactNode
  children: ReactNode
  className?: string
}

const TONE_ICON: Record<BannerTone, string> = {
  info: 'info',
  warning: 'triangle-alert',
  danger: 'shield-alert',
  success: 'circle-check',
}

export function Banner({ tone = 'info', bar, icon, actions, children, className }: BannerProps) {
  // Danger interrupts; the others are polite notes.
  const role = tone === 'danger' ? 'alert' : tone === 'info' ? 'note' : 'status'
  return (
    <div role={role} className={cx('banner', tone !== 'info' && `banner--${tone}`, bar && 'banner--bar', className)}>
      <Icon name={icon ?? TONE_ICON[tone]} />
      <div>{children}</div>
      {actions && <div className="banner__actions">{actions}</div>}
    </div>
  )
}

export type ProgressTone = 'default' | 'warn' | 'bad' | 'ok'

export interface ProgressProps {
  /** 0 to 100. Omit for indeterminate. */
  value?: number
  tone?: ProgressTone
  /** 2px line variant (collapsed upload panel). */
  line?: boolean
  /** Thicker meter bar. */
  meter?: boolean
  /** Accessible name. */
  label: string
  className?: string
}

export function Progress({ value, tone = 'default', line, meter, label, className }: ProgressProps) {
  const indeterminate = value == null
  const pct = indeterminate ? undefined : Math.max(0, Math.min(100, value))
  return (
    <div
      role="progressbar"
      aria-label={label}
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuenow={pct}
      className={cx(
        'progress',
        tone !== 'default' && `progress--${tone}`,
        indeterminate && 'progress--indeterminate',
        line && 'progress--line',
        meter && 'meter',
        className,
      )}
    >
      <span style={pct != null ? { width: `${pct}%` } : undefined} />
    </div>
  )
}

export interface EmptyStateProps {
  icon: string
  title: string
  children?: ReactNode
  /** Buttons under the text. */
  actions?: ReactNode
  tight?: boolean
}

export function EmptyState({ icon, title, children, actions, tight = true }: EmptyStateProps) {
  return (
    <div className={cx('empty', tight && 'empty--tight')}>
      <Icon name={icon} />
      <h2>{title}</h2>
      {children && <p>{children}</p>}
      {actions && <div className="empty__actions">{actions}</div>}
    </div>
  )
}

export interface SkeletonProps extends HTMLAttributes<HTMLSpanElement> {
  width?: number | string
  height?: number | string
}

/** Decorative placeholder; mark the loading region aria-busy instead. */
export function Skeleton({ width, height, className, style, ...rest }: SkeletonProps) {
  const s: CSSProperties = { width, height, ...style }
  return <span className={cx('skeleton', className)} style={s} aria-hidden="true" {...rest} />
}
