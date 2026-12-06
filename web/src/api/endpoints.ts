import { useQuery } from '@tanstack/react-query'
import { client, setCsrfToken, unwrap } from './client'
import type { components } from './schema'

export type Meta = components['schemas']['Meta']
export type LoginRequest = components['schemas']['LoginRequest']

export const getMeta = async () => unwrap(await client.GET('/meta'))

export async function login(body: LoginRequest) {
  const info = unwrap(await client.POST('/auth/login', { body }))
  setCsrfToken(info.csrf_token)
  return info
}

export function useMeta() {
  return useQuery({ queryKey: ['meta'], queryFn: getMeta, staleTime: 60_000, retry: false })
}
