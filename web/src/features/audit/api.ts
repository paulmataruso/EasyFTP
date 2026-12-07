// SPDX-License-Identifier: AGPL-3.0-only

import { client, unwrap } from '../../api/client'
import type { components } from '../../api/schema'

export type AuditEventSummary = components['schemas']['AuditEventSummary']
export type AuditEventDetail = components['schemas']['AuditEventDetail']
export type AuditStatus = components['schemas']['AuditStatus']
export type AuditFilter = components['schemas']['AuditFilter']
export type Outcome = components['schemas']['Outcome']

/** The filter state of the page. Dates are ISO strings fixed when the range is chosen, so queries stay stable. */
export interface Filters {
  rangeLabel: string
  from?: string
  to?: string
  username?: string
  clientId?: string
  clientName?: string
  projectId?: string
  projectName?: string
  eventType?: string
  source?: string
  outcome?: Outcome
  q?: string
  sessionRef?: string
  transferId?: string
  correlationId?: string
}

export const toFilter = (f: Filters): AuditFilter => ({
  from: f.from,
  to: f.to,
  username: f.username,
  client_id: f.clientId,
  project_id: f.projectId,
  event_types: f.eventType ? [f.eventType] : undefined,
  sources: f.source ? [f.source] : undefined,
  outcomes: f.outcome ? [f.outcome] : undefined,
  q: f.q,
  session_ref: f.sessionRef,
  transfer_id: f.transferId,
  correlation_id: f.correlationId,
})

/** True when anything besides the date range narrows the log. A verifiable bundle can't be filtered like that. */
export const hasNonDateFilter = (f: Filters): boolean => Object.entries(toFilter(f)).some(([k, v]) => k !== 'from' && k !== 'to' && v != null && v !== '')

export async function fetchEvents(f: Filters, cursor: string | undefined) {
  return unwrap(
    await client.GET('/admin/audit/events', {
      params: {
        query: {
          cursor,
          limit: 50,
          include_total: true,
          from: f.from,
          to: f.to,
          username: f.username,
          client_id: f.clientId,
          project_id: f.projectId,
          event_type: f.eventType ? [f.eventType] : undefined,
          source: f.source ? [f.source] : undefined,
          outcome: f.outcome ? [f.outcome] : undefined,
          q: f.q,
          session_ref: f.sessionRef,
          transfer_id: f.transferId,
          correlation_id: f.correlationId,
        },
      },
    }),
  )
}
