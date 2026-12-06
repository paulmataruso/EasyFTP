import { useQuery } from '@tanstack/react-query'
import { api } from './client'
import type { LoginRequest, Meta } from './types'

export const getMeta = () => api<Meta>('/api/v1/meta')
export const login = (req: LoginRequest) => api<unknown>('/api/v1/auth/login', { method: 'POST', json: req })

export function useMeta() {
  return useQuery({ queryKey: ['meta'], queryFn: getMeta, staleTime: 60_000, retry: false })
}
