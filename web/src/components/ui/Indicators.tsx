// SPDX-License-Identifier: AGPL-3.0-only

import type { HTMLAttributes, ReactNode } from 'react'
import { Icon } from '../Icon'
import { cx } from './cx'

export type BadgeVariant = 'neutral' | 'success' | 'warning' | 'danger' | 'info' | 'accent' | 'outline'

export interface BadgeProps extends HTMLAttributes<HTMLSpanElement> {
  variant?: BadgeVariant
  icon?: string
}

export function Badge({ variant = 'neutral', icon, className, children, ...rest }: BadgeProps) {
  return (
    <span className={cx('badge', variant !== 'neutral' && `badge--${variant}`, className)} {...rest}>
      {icon && <Icon name={icon} />}
      {children}
    </span>
  )
}

export type StatusTone = 'neutral' | 'ok' | 'warn' | 'bad'

/** A coloured dot is never used alone: it always sits beside text. */
export function Status({ tone = 'neutral', children }: { tone?: StatusTone; children: ReactNode }) {
  return <span className={cx('status', tone !== 'neutral' && `status--${tone}`)}>{children}</span>
}

export function initialsOf(name: string): string {
  const parts = name.trim().split(/\s+/).filter(Boolean)
  if (parts.length === 0) return ''
  const first = parts[0]![0]!
  const last = parts.length > 1 ? parts[parts.length - 1]![0]! : ''
  return (first + last).toUpperCase()
}

export interface AvatarProps {
  /** Full name; initials are derived from it. */
  name: string
  size?: 'sm' | 'md' | 'lg'
  /** Neutral fill for non-brand contexts. */
  neutral?: boolean
  /** Hide from assistive tech when the name is shown next to it. Default true. */
  decorative?: boolean
  /** Draw the initials with CSS so they are not counted as the visible label of a button that wraps the avatar. */
  cssInitials?: boolean
}

export function Avatar({ name, size = 'md', neutral, decorative = true, cssInitials }: AvatarProps) {
  return (
    <span
      className={cx('avatar', size !== 'md' && `avatar--${size}`, neutral && 'avatar--neutral')}
      aria-hidden={decorative ? true : undefined}
      role={decorative ? undefined : 'img'}
      aria-label={decorative ? undefined : name}
      data-initials={cssInitials ? initialsOf(name) : undefined}
    >
      {cssInitials ? null : initialsOf(name)}
    </span>
  )
}

export type Channel = 'Web' | 'SFTP' | 'FTPS' | 'WebDAV'

export function ChannelTag({ channel }: { channel: Channel }) {
  return <span className="channel">{channel}</span>
}
