// SPDX-License-Identifier: AGPL-3.0-only

import { client, unwrap } from '../../api/client'
import type { components } from '../../api/schema'

export type ClientSummary = components['schemas']['ClientSummary']
export type ClientDetail = components['schemas']['ClientDetail']
export type UserSummary = components['schemas']['UserSummary']

/** Every client, following next_cursor so a picker never silently stops at the first page. Stops after `maxPages` pages. */
export async function fetchAllClients(maxPages = 25): Promise<ClientSummary[]> {
  const out: ClientSummary[] = []
  let cursor: string | undefined
  for (let i = 0; i < maxPages; i++) {
    const page = unwrap(await client.GET('/admin/clients', { params: { query: { limit: 200, cursor } } }))
    out.push(...page.items)
    if (!page.next_cursor) break
    cursor = page.next_cursor
  }
  return out
}

export type UserAction = 'suspend' | 'reactivate' | 'password-reset' | 'unlock' | 'invitation'

/** One-call wrapper for the per-user admin actions. */
export async function runUserAction(action: UserAction, userId: string): Promise<void> {
  const params = { path: { user_id: userId } }
  switch (action) {
    case 'suspend':
      unwrap(await client.POST('/admin/users/{user_id}/suspend', { params, body: {} }))
      return
    case 'reactivate':
      unwrap(await client.POST('/admin/users/{user_id}/reactivate', { params }))
      return
    case 'password-reset':
      unwrap(await client.POST('/admin/users/{user_id}/password-reset', { params }))
      return
    case 'unlock':
      unwrap(await client.POST('/admin/users/{user_id}/unlock', { params }))
      return
    case 'invitation':
      unwrap(await client.POST('/admin/users/{user_id}/invitation', { params }))
      return
  }
}

export const USER_ACTION_DONE: Record<UserAction, string> = {
  suspend: 'Person suspended',
  reactivate: 'Person reactivated',
  'password-reset': 'Password reset email sent',
  unlock: 'Account unlocked',
  invitation: 'Invitation sent',
}
