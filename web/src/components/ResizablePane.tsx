// SPDX-License-Identifier: AGPL-3.0-only

import { useCallback, useEffect, useLayoutEffect, useRef, useState, type CSSProperties, type HTMLAttributes, type KeyboardEvent, type PointerEvent } from 'react'
import type { PaneConfig } from './panes'
import { cx } from './ui/cx'

const STEP = 16
const BIG_STEP = 64
/** What the content keeps when the stylesheet does not say (panes.css sets `min-width` on `.pane-center`'s). */
const CENTER_MIN = 360
/** Left uncovered beside a pane that overlays the content, so there is something to click back to. */
const OVERLAY_GAP = 48

const clamp = (v: number, lo: number, hi: number) => Math.min(hi, Math.max(lo, v))

function stored({ storageKey, defaultWidth, min, max }: PaneConfig): number {
  try {
    const v = Number.parseFloat(localStorage.getItem(storageKey) ?? '')
    if (Number.isFinite(v)) return clamp(Math.round(v), min, max)
  } catch {
    /* storage unavailable */
  }
  return defaultWidth
}

function remember(key: string, width: number | null) {
  try {
    if (width === null) localStorage.removeItem(key)
    else localStorage.setItem(key, String(width))
  } catch {
    /* storage unavailable */
  }
}

/** The widest the pane can be right now without taking the content below its minimum. */
function widestFit(el: HTMLElement, current: number, { min, max }: PaneConfig): number {
  const parent = el.parentElement
  if (!parent) return max
  const position = getComputedStyle(el).position
  if (position === 'fixed' || position === 'absolute') return parent.clientWidth ? clamp(parent.clientWidth - OVERLAY_GAP, min, max) : max
  const center = parent.querySelector<HTMLElement>(':scope > .pane-center')
  if (!center?.offsetWidth) return max
  const floor = Number.parseFloat(getComputedStyle(center).minWidth) || CENTER_MIN
  return clamp(current + Math.max(0, center.offsetWidth - floor), min, max)
}

export type ResizablePaneProps = PaneConfig & HTMLAttributes<HTMLDivElement>

/**
 * A side pane with a draggable, keyboard-operable divider. Its parent is a flex row whose content
 * child has the class `pane-center`. The chosen width is remembered in this browser; flexbox shrinks
 * the pane (never below `min`) when the window can't hold it, without touching the remembered value.
 */
export function ResizablePane({ name, side, storageKey, defaultWidth, min, max, label, className, style, children, ...rest }: ResizablePaneProps) {
  const config: PaneConfig = { name, side, storageKey, defaultWidth, min, max, label }
  const [width, setWidth] = useState(() => stored(config))
  /** What is on screen: the rendered width (0 before layout) and the widest that fits. */
  const [fit, setFit] = useState({ now: 0, max })
  const [dragging, setDragging] = useState(false)
  const ref = useRef<HTMLDivElement>(null)
  const drag = useRef<{ pointer: number; x: number; from: number; limit: number; to: number | null } | null>(null)

  const current = () => ref.current?.offsetWidth || width
  const limit = () => (ref.current ? widestFit(ref.current, current(), config) : max)

  const measure = useCallback(() => {
    const el = ref.current
    if (!el) return
    const now = el.offsetWidth
    const widest = widestFit(el, now || width, { name, side, storageKey, defaultWidth, min, max, label })
    setFit((f) => (f.now === now && f.max === widest ? f : { now, max: widest }))
  }, [width, name, side, storageKey, defaultWidth, min, max, label])

  useLayoutEffect(() => {
    measure()
    const el = ref.current
    if (!el || typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(measure)
    for (const target of [el, el.parentElement, el.parentElement?.querySelector(':scope > .pane-center')]) if (target) observer.observe(target)
    return () => observer.disconnect()
  }, [measure])

  useEffect(() => {
    if (!dragging) return
    document.body.classList.add('is-resizing')
    return () => document.body.classList.remove('is-resizing')
  }, [dragging])

  /** Dragging or arrowing towards the content widens the pane. */
  const towardsContent = side === 'start' ? 1 : -1
  const commit = (next: number) => {
    setWidth(next)
    remember(storageKey, next)
  }

  const onPointerDown = (e: PointerEvent<HTMLDivElement>) => {
    if (e.button !== 0) return
    e.preventDefault()
    e.currentTarget.focus()
    e.currentTarget.setPointerCapture?.(e.pointerId)
    drag.current = { pointer: e.pointerId, x: e.clientX, from: current(), limit: limit(), to: null }
    setDragging(true)
  }
  const onPointerMove = (e: PointerEvent) => {
    const d = drag.current
    if (!d || d.pointer !== e.pointerId || (d.to === null && e.clientX === d.x)) return
    d.to = clamp(Math.round(d.from + (e.clientX - d.x) * towardsContent), min, d.limit)
    setWidth(d.to)
  }
  const endDrag = (e: PointerEvent) => {
    const d = drag.current
    if (!d || d.pointer !== e.pointerId) return
    drag.current = null
    setDragging(false)
    // A plain click must not replace the remembered width with a shrunken on-screen one.
    if (d.to !== null) remember(storageKey, d.to)
  }

  const onKeyDown = (e: KeyboardEvent) => {
    const step = (e.shiftKey ? BIG_STEP : STEP) * towardsContent
    const next = e.key === 'ArrowRight' ? current() + step : e.key === 'ArrowLeft' ? current() - step : e.key === 'Home' ? min : e.key === 'End' ? max : null
    if (next === null) return
    e.preventDefault()
    commit(clamp(next, min, limit()))
  }

  const reset = () => {
    setWidth(defaultWidth)
    remember(storageKey, null)
  }

  return (
    <div
      {...rest}
      ref={ref}
      className={cx('pane', `pane--${name}`, `pane--${side}`, className)}
      style={{ ...style, '--pane-w': `${width}px`, '--pane-min': `${min}px`, '--pane-max': `${max}px` } as CSSProperties}
    >
      {children}
      <div
        className={cx('splitter', dragging && 'is-active')}
        role="separator"
        tabIndex={0}
        aria-label={label}
        aria-orientation="vertical"
        aria-valuemin={min}
        aria-valuemax={fit.max}
        aria-valuenow={clamp(fit.now || width, min, max)}
        onPointerDown={onPointerDown}
        onPointerMove={onPointerMove}
        onPointerUp={endDrag}
        onPointerCancel={endDrag}
        onLostPointerCapture={endDrag}
        onKeyDown={onKeyDown}
        onDoubleClick={reset}
      />
    </div>
  )
}
