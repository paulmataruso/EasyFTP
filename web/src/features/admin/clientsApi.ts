// SPDX-License-Identifier: AGPL-3.0-only

import { client, unwrap } from '../../api/client'
import type { components } from '../../api/schema'

export type ClientSummary = components['schemas']['ClientSummary']
export type ClientDetail = components['schemas']['ClientDetail']
export type UserSummary = components['schemas']['UserSummary']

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
