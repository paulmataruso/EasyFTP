// SPDX-License-Identifier: AGPL-3.0-only

import { useQuery } from '@tanstack/react-query'
import { client, setCsrfToken, unwrap } from './client'
import type { components } from './schema'

export type Meta = components['schemas']['Meta']
export type LoginRequest = components['schemas']['LoginRequest']
export type AboutInfo = components['schemas']['AboutInfo']

export const getMeta = async () => unwrap(await client.GET('/meta'))

export async function login(body: LoginRequest) {
  const info = unwrap(await client.POST('/auth/login', { body }))
  setCsrfToken(info.csrf_token)
  return info
}

export function useMeta() {
  return useQuery({ queryKey: ['meta'], queryFn: getMeta, staleTime: 60_000, retry: false })
}

export const getAbout = async () => unwrap(await client.GET('/about'))

/** Licence, source offer (AGPL section 13) and credits for the running build. */
export function useAbout() {
  return useQuery({ queryKey: ['about'], queryFn: getAbout, staleTime: 5 * 60_000, retry: false })
}
