// SPDX-License-Identifier: AGPL-3.0-only

import { ApiError } from '../../api/client'

const dateTime = new Intl.DateTimeFormat('en-US', { month: 'short', day: 'numeric', year: 'numeric', hour: 'numeric', minute: '2-digit' })
const time = new Intl.DateTimeFormat('en-US', { hour: 'numeric', minute: '2-digit' })
const dayFmt = new Intl.DateTimeFormat('en-US', { weekday: 'short', month: 'short', day: 'numeric' })

export const formatDateTime = (iso?: string | null) => (iso ? dateTime.format(new Date(iso)) : '')
export const formatTime = (iso: string) => time.format(new Date(iso))

const startOfDay = (d: Date) => new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime()

/** "Today", "Yesterday" or "Wed Dec 2". */
export function dayLabel(iso: string, now = new Date()): string {
  const d = new Date(iso)
  const diff = Math.round((startOfDay(now) - startOfDay(d)) / 86_400_000)
  if (diff === 0) return 'Today'
  if (diff === 1) return 'Yesterday'
  return dayFmt.format(d).replace(',', '')
}

/** "Active now", "Active 12 min ago", "Active 2 hours ago", then a date. */
export function activeAgo(iso: string, now = Date.now()): string {
  const mins = Math.floor((now - new Date(iso).getTime()) / 60_000)
  if (mins < 2) return 'Active now'
  if (mins < 60) return `Active ${mins} min ago`
  const hours = Math.floor(mins / 60)
  if (hours < 24) return `Active ${hours} ${hours === 1 ? 'hour' : 'hours'} ago`
  return `Active ${formatDateTime(iso)}`
}

/** A short, user-facing message for a failed request. Never exposes raw server detail for 5xx. */
export function errorMessage(err: unknown, fallback = 'Something went wrong. Try again.'): string {
  if (err instanceof ApiError) {
    if (err.status === 429) return 'Too many attempts. Wait a few minutes before trying again.'
    if (err.code === 'audit_unavailable' || err.status === 503) return 'This is temporarily unavailable. Try again in a moment.'
    const first = err.problem?.errors?.[0]?.message
    if ((err.status === 400 || err.status === 409 || err.status === 422) && (first || err.message)) return first ?? err.message
    return fallback
  }
  return "Couldn't reach the server. Check your connection and try again."
}
