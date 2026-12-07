// SPDX-License-Identifier: AGPL-3.0-only

import { useEffect, useId, useRef, type ReactNode, type RefObject } from 'react'
import { Button, IconButton } from './Button'
import { cx } from './cx'

export interface DialogProps {
  open: boolean
  onClose: () => void
  title: string
  wide?: boolean
  /** Footer content; usually Buttons. */
  footer?: ReactNode
  children?: ReactNode
  /** Close when the backdrop is clicked. Default true. */
  dismissOnBackdrop?: boolean
  /** Element to focus first. Defaults to the first focusable element in the body. */
  initialFocusRef?: RefObject<HTMLElement | null>
}

/**
 * Native <dialog> opened with showModal(): the browser supplies the focus trap, inert page and
 * Escape-to-close. We return focus to the previously focused element on close.
 */
export function Dialog({ open, onClose, title, wide, footer, children, dismissOnBackdrop = true, initialFocusRef }: DialogProps) {
  const ref = useRef<HTMLDialogElement>(null)
  const returnTo = useRef<HTMLElement | null>(null)
  const titleId = useId()

  useEffect(() => {
    const d = ref.current
    if (!d) return
    if (open && !d.open) {
      returnTo.current = document.activeElement as HTMLElement | null
      d.showModal()
      const target =
        initialFocusRef?.current ??
        d.querySelector<HTMLElement>('.dialog__body input, .dialog__body select, .dialog__body textarea, .dialog__body button')
      target?.focus()
    } else if (!open && d.open) {
      d.close()
    }
  }, [open, initialFocusRef])

  // Restore focus when the dialog closes by any route (Escape, button, prop).
  useEffect(() => {
    const d = ref.current
    if (!d) return
    const onCloseEvent = () => {
      const el = returnTo.current
      returnTo.current = null
      if (el && el.isConnected) el.focus()
    }
    d.addEventListener('close', onCloseEvent)
    return () => d.removeEventListener('close', onCloseEvent)
  }, [])

  return (
    <dialog
      ref={ref}
      className="dialog-backdrop"
      aria-labelledby={titleId}
      // Neutralise the user-agent dialog box so the backdrop class can fill the viewport.
      style={{
        border: 0,
        margin: 0,
        width: '100%',
        height: '100%',
        maxWidth: 'none',
        maxHeight: 'none',
        display: open ? undefined : 'none',
      }}
      onCancel={(e) => {
        e.preventDefault() // let the parent own state; it will set open=false
        onClose()
      }}
      onMouseDown={(e) => {
        if (dismissOnBackdrop && e.target === e.currentTarget) onClose()
      }}
    >
      {open && (
        <div className={cx('dialog', wide && 'dialog--wide')}>
          <div className="dialog__head">
            <h2 id={titleId}>{title}</h2>
            <IconButton icon="x" size="sm" aria-label="Close" onClick={onClose} />
          </div>
          <div className="dialog__body">{children}</div>
          {footer && <div className="dialog__foot">{footer}</div>}
        </div>
      )}
    </dialog>
  )
}

export interface ConfirmDialogProps {
  open: boolean
  onClose: () => void
  onConfirm: () => void
  title: string
  children?: ReactNode
  confirmLabel: string
  cancelLabel?: string
  /** Destructive confirm uses the danger button. */
  destructive?: boolean
}

export function ConfirmDialog({ open, onClose, onConfirm, title, children, confirmLabel, cancelLabel = 'Cancel', destructive }: ConfirmDialogProps) {
  const cancel = useRef<HTMLButtonElement>(null)
  return (
    <Dialog
      open={open}
      onClose={onClose}
      title={title}
      initialFocusRef={destructive ? cancel : undefined}
      footer={
        <>
          <Button ref={cancel} onClick={onClose}>
            {cancelLabel}
          </Button>
          <Button variant={destructive ? 'danger' : 'primary'} onClick={onConfirm}>
            {confirmLabel}
          </Button>
        </>
      }
    >
      {children}
    </Dialog>
  )
}
