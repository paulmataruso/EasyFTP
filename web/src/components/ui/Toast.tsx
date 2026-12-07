// SPDX-License-Identifier: AGPL-3.0-only

import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { Icon } from '../Icon'

export interface ToastOptions {
  message: string
  icon?: string
  /** Label of an inline action such as "Undo". */
  actionLabel?: string
  onAction?: () => void
  /** Milliseconds before it disappears. Default 6000; 0 keeps it until dismissed. */
  duration?: number
}

interface ToastItem extends ToastOptions {
  id: number
}

export interface ToastApi {
  show: (options: ToastOptions) => number
  dismiss: (id: number) => void
}

const ToastContext = createContext<ToastApi | null>(null)

export function useToast(): ToastApi {
  const ctx = useContext(ToastContext)
  if (!ctx) throw new Error('useToast must be used inside <ToastProvider>')
  return ctx
}

export function Toast({ message, icon = 'circle-check', actionLabel, onAction }: Pick<ToastOptions, 'message' | 'icon' | 'actionLabel' | 'onAction'>) {
  return (
    <div className="toast">
      <Icon name={icon} />
      <span>{message}</span>
      {actionLabel && (
        <button type="button" className="link" onClick={onAction}>
          {actionLabel}
        </button>
      )}
    </div>
  )
}

/** Provides `useToast()` and renders the always-present polite live region. */
export function ToastProvider({ children }: { children: ReactNode }) {
  const [items, setItems] = useState<ToastItem[]>([])
  const nextId = useRef(1)
  const timers = useRef(new Map<number, number>())

  const dismiss = useCallback((id: number) => {
    window.clearTimeout(timers.current.get(id))
    timers.current.delete(id)
    setItems((list) => list.filter((t) => t.id !== id))
  }, [])

  const show = useCallback(
    (options: ToastOptions) => {
      const id = nextId.current++
      setItems((list) => [...list, { ...options, id }])
      const duration = options.duration ?? 6000
      if (duration > 0) timers.current.set(id, window.setTimeout(() => dismiss(id), duration))
      return id
    },
    [dismiss],
  )

  useEffect(() => {
    const t = timers.current
    return () => t.forEach((h) => window.clearTimeout(h))
  }, [])

  const api = useMemo(() => ({ show, dismiss }), [show, dismiss])

  return (
    <ToastContext.Provider value={api}>
      {children}
      <div
        role="status"
        aria-live="polite"
        aria-atomic="false"
        style={{
          position: 'fixed',
          left: '50%',
          bottom: 'var(--space-6)',
          transform: 'translateX(-50%)',
          display: 'flex',
          flexDirection: 'column',
          gap: 'var(--space-2)',
          zIndex: 60,
        }}
      >
        {items.map((t) => (
          <Toast
            key={t.id}
            message={t.message}
            icon={t.icon}
            actionLabel={t.actionLabel}
            onAction={() => {
              t.onAction?.()
              dismiss(t.id)
            }}
          />
        ))}
      </div>
    </ToastContext.Provider>
  )
}
