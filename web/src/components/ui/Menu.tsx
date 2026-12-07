// SPDX-License-Identifier: AGPL-3.0-only

import {
  useCallback,
  useEffect,
  useId,
  useRef,
  useState,
  type CSSProperties,
  type KeyboardEvent as ReactKeyboardEvent,
  type ReactNode,
} from 'react'
import { Icon } from '../Icon'
import { cx } from './cx'

export interface MenuItemDef {
  type?: 'item'
  id: string
  label: string
  icon?: string
  /** Right-aligned hint such as a shortcut. */
  hint?: string
  danger?: boolean
  disabled?: boolean
  onSelect?: () => void
}
export type MenuEntry = MenuItemDef | { type: 'separator'; id?: string } | { type: 'label'; label: string }

export type MenuCloseReason = 'escape' | 'select' | 'tab' | 'outside'

export interface MenuProps {
  items: MenuEntry[]
  /** Accessible name. */
  label?: string
  onClose: (reason: MenuCloseReason) => void
  /** Which item receives focus on mount. */
  initialFocus?: 'first' | 'last'
  className?: string
  style?: CSSProperties
  id?: string
}

const ITEM_SELECTOR = '[role="menuitem"]:not([aria-disabled="true"])'

/** A menu panel with roving focus, typeahead, Escape and Tab handling. Mount it only while open. */
export function Menu({ items, label, onClose, initialFocus = 'first', className, style, id }: MenuProps) {
  const ref = useRef<HTMLDivElement>(null)
  const buffer = useRef({ text: '', timer: 0 })

  const focusables = useCallback(
    () => Array.from(ref.current?.querySelectorAll<HTMLElement>(ITEM_SELECTOR) ?? []),
    [],
  )

  useEffect(() => {
    const list = focusables()
    ;(initialFocus === 'last' ? list[list.length - 1] : list[0])?.focus()
  }, [focusables, initialFocus])

  useEffect(() => {
    const b = buffer.current
    return () => window.clearTimeout(b.timer)
  }, [])

  function move(delta: number | 'first' | 'last') {
    const list = focusables()
    if (list.length === 0) return
    const cur = list.indexOf(document.activeElement as HTMLElement)
    let next: number
    if (delta === 'first') next = 0
    else if (delta === 'last') next = list.length - 1
    else next = cur === -1 ? (delta > 0 ? 0 : list.length - 1) : (cur + delta + list.length) % list.length
    list[next]?.focus()
  }

  function typeahead(ch: string) {
    const b = buffer.current
    window.clearTimeout(b.timer)
    b.text += ch.toLowerCase()
    b.timer = window.setTimeout(() => (b.text = ''), 600)
    const list = focusables()
    const cur = list.indexOf(document.activeElement as HTMLElement)
    // A repeated single letter cycles through matches; a longer buffer matches from the current item.
    const cycle = b.text.length > 1 && b.text.split('').every((c) => c === b.text[0])
    const needle = cycle ? b.text[0]! : b.text
    const order = [...list.slice(cur + (cycle || b.text.length === 1 ? 1 : 0)), ...list.slice(0, cur + 1)]
    const hit = order.find((el) => (el.textContent ?? '').trim().toLowerCase().startsWith(needle))
    hit?.focus()
  }

  function onKeyDown(e: ReactKeyboardEvent<HTMLDivElement>) {
    switch (e.key) {
      case 'ArrowDown':
        e.preventDefault()
        move(1)
        return
      case 'ArrowUp':
        e.preventDefault()
        move(-1)
        return
      case 'Home':
        e.preventDefault()
        move('first')
        return
      case 'End':
        e.preventDefault()
        move('last')
        return
      case 'Escape':
        e.preventDefault()
        e.stopPropagation()
        onClose('escape')
        return
      case 'Tab':
        onClose('tab')
        return
    }
    if (e.key.length === 1 && e.key !== ' ' && !e.ctrlKey && !e.metaKey && !e.altKey) typeahead(e.key)
  }

  function select(item: MenuItemDef) {
    if (item.disabled) return
    item.onSelect?.()
    onClose('select')
  }

  return (
    <div
      ref={ref}
      id={id}
      role="menu"
      aria-label={label}
      className={cx('menu', 'popover-anim', className)}
      style={style}
      onKeyDown={onKeyDown}
    >
      {items.map((entry, i) => {
        if (entry.type === 'separator') return <div key={entry.id ?? `sep-${i}`} className="menu__sep" role="separator" />
        if (entry.type === 'label')
          return (
            <div key={`label-${i}`} className="menu__label" role="presentation">
              {entry.label}
            </div>
          )
        return (
          <div
            key={entry.id}
            role="menuitem"
            tabIndex={-1}
            aria-disabled={entry.disabled ? true : undefined}
            className={cx('menu__item', entry.danger && 'menu__item--danger')}
            onClick={() => select(entry)}
            onKeyDown={(e) => {
              if (e.key === 'Enter' || e.key === ' ') {
                e.preventDefault()
                select(entry)
              }
            }}
            onMouseMove={(e) => {
              if (!entry.disabled && document.activeElement !== e.currentTarget) e.currentTarget.focus()
            }}
          >
            {entry.icon && <Icon name={entry.icon} />}
            <span>{entry.label}</span>
            {entry.hint && <span className="hint">{entry.hint}</span>}
          </div>
        )
      })}
    </div>
  )
}

export interface MenuTriggerProps {
  ref: (el: HTMLElement | null) => void
  onClick: () => void
  onKeyDown: (e: ReactKeyboardEvent<HTMLElement>) => void
  'aria-haspopup': 'menu'
  'aria-expanded': boolean
  'aria-controls': string | undefined
}

export interface DropdownMenuProps {
  items: MenuEntry[]
  /** Render the trigger; spread the given props onto the element. */
  trigger: (props: MenuTriggerProps, open: boolean) => ReactNode
  /** Accessible name of the menu. */
  label?: string
  align?: 'start' | 'end'
  onOpenChange?: (open: boolean) => void
}

/** Trigger plus Menu. Positioned with plain CSS under the trigger; focus returns to the trigger on Escape and select. */
export function DropdownMenu({ items, trigger, label, align = 'start', onOpenChange }: DropdownMenuProps) {
  const [open, setOpen] = useState<false | 'first' | 'last'>(false)
  const [triggerEl, setTriggerEl] = useState<HTMLElement | null>(null)
  const wrap = useRef<HTMLSpanElement>(null)
  const menuId = useId()

  const setState = useCallback(
    (v: false | 'first' | 'last') => {
      setOpen(v)
      onOpenChange?.(v !== false)
    },
    [onOpenChange],
  )

  useEffect(() => {
    if (!open) return
    function onDown(e: PointerEvent) {
      if (wrap.current && !wrap.current.contains(e.target as Node)) setState(false)
    }
    document.addEventListener('pointerdown', onDown)
    return () => document.removeEventListener('pointerdown', onDown)
  }, [open, setState])

  const props: MenuTriggerProps = {
    ref: setTriggerEl,
    onClick: () => setState(open ? false : 'first'),
    onKeyDown: (e) => {
      if (e.key === 'ArrowDown') {
        e.preventDefault()
        setState('first')
      } else if (e.key === 'ArrowUp') {
        e.preventDefault()
        setState('last')
      }
    },
    'aria-haspopup': 'menu',
    'aria-expanded': open !== false,
    'aria-controls': open ? menuId : undefined,
  }

  return (
    <span ref={wrap} style={{ position: 'relative', display: 'inline-flex' }}>
      {trigger(props, open !== false)}
      {open && (
        <Menu
          id={menuId}
          items={items}
          label={label}
          initialFocus={open}
          style={{ position: 'absolute', top: '100%', marginTop: 4, [align === 'end' ? 'right' : 'left']: 0 }}
          onClose={(reason) => {
            setState(false)
            if (reason === 'escape' || reason === 'select') triggerEl?.focus()
          }}
        />
      )}
    </span>
  )
}
