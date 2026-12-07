// SPDX-License-Identifier: AGPL-3.0-only

import { ApiError } from '../../api/client'

const UNITS = ['B', 'KB', 'MB', 'GB', 'TB']

export function formatBytes(n: number | null | undefined): string {
  if (n == null) return ''
  let v = n
  let i = 0
  while (v >= 1000 && i < UNITS.length - 1) {
    v /= 1000
    i++
  }
  return `${i === 0 ? v : v.toFixed(v >= 100 ? 0 : 1)} ${UNITS[i]}`
}

const DATE = new Intl.DateTimeFormat('en-US', { month: 'short', day: 'numeric', year: 'numeric' })
const DATE_TIME = new Intl.DateTimeFormat('en-US', { month: 'short', day: 'numeric', year: 'numeric', hour: 'numeric', minute: '2-digit' })

export function formatDate(iso: string | null | undefined): string {
  return iso ? DATE.format(new Date(iso)) : ''
}

export function formatDateTime(iso: string | null | undefined): string {
  return iso ? DATE_TIME.format(new Date(iso)) : ''
}

export function messageOf(e: unknown, fallback = 'Something went wrong. Try again.'): string {
  return e instanceof Error && e.message ? e.message : fallback
}

const BY_CODE: Record<string, string> = {
  scan_hold: 'This file is being checked for viruses or was held by the scan, so it cannot be shared yet.',
  sharing_disabled: 'Sharing is turned off for this project.',
}

/** The reason a request was refused: a known code, then the field messages the server sent, then its detail. */
export function reasonOf(e: unknown, fallback = 'Something went wrong. Try again.'): string {
  if (e instanceof ApiError) {
    if (e.code && BY_CODE[e.code]) return BY_CODE[e.code]!
    const fields = [...new Set((e.problem?.errors ?? []).map((f) => f.message).filter(Boolean))]
    if (fields.length > 0) return fields.join(' ')
  }
  return messageOf(e, fallback)
}
