// SPDX-License-Identifier: AGPL-3.0-only

import { forwardRef, type ButtonHTMLAttributes } from 'react'
import { Icon } from '../Icon'
import { cx } from './cx'

export type ButtonVariant = 'default' | 'primary' | 'ghost' | 'danger' | 'danger-quiet'
export type ButtonSize = 'sm' | 'md' | 'lg' | 'new'

export interface ButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: ButtonVariant
  size?: ButtonSize
  block?: boolean
  /** Lucide icon id shown before the label. */
  icon?: string
  /** Lucide icon id shown after the label. */
  iconEnd?: string
}

export const Button = forwardRef<HTMLButtonElement, ButtonProps>(function Button(
  { variant = 'default', size = 'md', block, icon, iconEnd, className, type = 'button', children, ...rest },
  ref,
) {
  const cls = cx(
    'btn',
    variant === 'primary' && 'btn--primary',
    variant === 'ghost' && 'btn--ghost',
    variant === 'danger' && 'btn--danger',
    variant === 'danger-quiet' && 'btn--danger-quiet',
    size === 'sm' && 'btn--sm',
    size === 'lg' && 'btn--lg',
    size === 'new' && 'btn--new',
    block && 'btn--block',
    className,
  )
  return (
    <button ref={ref} type={type} className={cls} {...rest}>
      {icon && <Icon name={icon} size={size === 'new' ? 'lg' : undefined} />}
      {icon && typeof children === 'string' ? <span className="btn__label">{children}</span> : children}
      {iconEnd && <Icon name={iconEnd} />}
    </button>
  )
})

export interface IconButtonProps extends Omit<ButtonHTMLAttributes<HTMLButtonElement>, 'aria-label' | 'children'> {
  /** Required: an icon-only control needs an accessible name. */
  'aria-label': string
  icon: string
  size?: 'sm' | 'md'
  /** Pressed look (`.is-active`). Pair with aria-pressed or aria-expanded. */
  active?: boolean
  /** Notification pip. */
  pip?: boolean
}

export const IconButton = forwardRef<HTMLButtonElement, IconButtonProps>(function IconButton(
  { icon, size = 'md', active, pip, className, type = 'button', ...rest },
  ref,
) {
  return (
    <button
      ref={ref}
      type={type}
      className={cx('icon-btn', size === 'sm' && 'icon-btn--sm', active && 'is-active', className)}
      {...rest}
    >
      <Icon name={icon} size={size === 'md' ? 'lg' : undefined} />
      {pip && <span className="pip" />}
    </button>
  )
})
