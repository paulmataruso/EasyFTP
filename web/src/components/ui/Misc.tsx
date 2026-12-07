// SPDX-License-Identifier: AGPL-3.0-only

import { useEffect, useRef, useState, type ReactNode } from 'react'
import { Button, IconButton } from './Button'

export interface CopyFieldProps {
  value: string
  /** Names the copy button: "Copy <label>". */
  label: string
  /** Called after a successful copy (e.g. to show a toast). */
  onCopied?: () => void
}

export function CopyField({ value, label, onCopied }: CopyFieldProps) {
  const [copied, setCopied] = useState(false)
  const timer = useRef(0)
  useEffect(() => () => window.clearTimeout(timer.current), [])

  async function copy() {
    try {
      await navigator.clipboard.writeText(value)
    } catch {
      return // clipboard unavailable or denied; leave the value selectable
    }
    setCopied(true)
    onCopied?.()
    window.clearTimeout(timer.current)
    timer.current = window.setTimeout(() => setCopied(false), 2000)
  }

  return (
    <div className="copy-field">
      <span>{value}</span>
      <IconButton icon={copied ? 'check' : 'copy'} size="sm" aria-label={`Copy ${label}`} onClick={copy} />
      <span className="visually-hidden" role="status">
        {copied ? 'Copied' : ''}
      </span>
    </div>
  )
}

export interface PagerProps {
  /** Summary text, e.g. "1–14 of 1,284 events today". */
  summary: ReactNode
  onPrevious?: () => void
  onNext?: () => void
  hasPrevious: boolean
  hasNext: boolean
  previousLabel?: string
  nextLabel?: string
}

export function Pager({ summary, onPrevious, onNext, hasPrevious, hasNext, previousLabel = 'Newer', nextLabel = 'Older' }: PagerProps) {
  return (
    <nav className="pager" aria-label="Pagination">
      <span>{summary}</span>
      <Button size="sm" icon="chevron-left" disabled={!hasPrevious} onClick={onPrevious}>
        {previousLabel}
      </Button>
      <Button size="sm" iconEnd="chevron-right" disabled={!hasNext} onClick={onNext}>
        {nextLabel}
      </Button>
    </nav>
  )
}
