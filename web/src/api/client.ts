// SPDX-License-Identifier: AGPL-3.0-only

import createClient, { type Middleware } from 'openapi-fetch'
import type { paths } from './schema'

/** Raised for every non-2xx response. `code` is the stable problem+json `code`; branch on it, not on `message`. */
export class ApiError extends Error {
  readonly status: number
  readonly code?: string
  readonly problem?: Problem
  constructor(status: number, message: string, code?: string, problem?: Problem) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.code = code
    this.problem = problem
  }
}

export interface Problem {
  type?: string
  title?: string
  status?: number
  detail?: string
  code?: string
  request_id?: string
  errors?: { field: string; code: string; message: string }[]
  metadata?: Record<string, unknown>
  retry_after_seconds?: number
}

// The CSRF token comes with the session (login response or GET /auth/session).
let csrfToken: string | null = null
export function setCsrfToken(token: string | null): void {
  csrfToken = token
}

const SAFE = new Set(['GET', 'HEAD', 'OPTIONS'])

const session: Middleware = {
  onRequest({ request }) {
    request.headers.set('Accept', 'application/json, application/problem+json')
    if (csrfToken && !SAFE.has(request.method)) request.headers.set('X-CSRF-Token', csrfToken)
    return request
  },
}

/**
 * Typed client for the contract in api/openapi.yaml (paths are relative to /api/v1).
 * Always sends the session cookie. Prefer `unwrap` to turn failures into ApiError.
 */
export const client = createClient<paths>({
  baseUrl: new URL('/api/v1', window.location.origin).href,
  credentials: 'include',
  // Resolved per call so tests and polyfills can replace the global.
  fetch: (req) => fetch(req),
})
client.use(session)

interface Result<T> {
  data?: T
  error?: unknown
  response: Response
}

/** Returns `data` of a 2xx result or throws ApiError built from the problem+json body. */
export function unwrap<T>(res: Result<T>): T {
  if (res.response.ok) return res.data as T
  const p = (res.error && typeof res.error === 'object' ? res.error : undefined) as Problem | undefined
  const legacy = (res.error as { error?: unknown } | undefined)?.error
  const msg = p?.detail ?? p?.title ?? (typeof legacy === 'string' ? legacy : undefined) ?? res.response.statusText
  throw new ApiError(res.response.status, msg || `HTTP ${res.response.status}`, p?.code, p)
}
