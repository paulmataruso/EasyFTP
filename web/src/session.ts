// SPDX-License-Identifier: AGPL-3.0-only

import { queryOptions, useQuery } from '@tanstack/react-query'
import { ApiError, client, setCsrfToken, unwrap } from './api/client'
import type { components } from './api/schema'

export type SessionInfo = components['schemas']['SessionInfo']
export type Capability = components['schemas']['Capability']
export type ClientCapability = components['schemas']['ClientCapability']

export const sessionQuery = queryOptions({
  queryKey: ['session'],
  queryFn: async () => {
    const info = unwrap(await client.GET('/auth/session'))
    setCsrfToken(info.csrf_token)
    return info
  },
  staleTime: 60_000,
  retry: false,
})

/** The signed-in session. Only call inside the signed-in shell, where the guard has loaded it. */
export function useSession(): SessionInfo {
  const { data } = useQuery(sessionQuery)
  if (!data) throw new Error('useSession used outside the signed-in shell')
  return data
}

export const isCompanySide = (s: SessionInfo) => s.user.kind === 'admin' || s.user.kind === 'staff'
export const isAdmin = (s: SessionInfo) => s.user.kind === 'admin'
export const can = (s: SessionInfo, c: Capability) => s.user.kind === 'admin' || s.capabilities.includes(c)
export const canTeam = (s: SessionInfo, c: ClientCapability) => (s.client_capabilities ?? []).includes(c)

export const isUnauthenticated = (e: unknown) => e instanceof ApiError && e.status === 401
