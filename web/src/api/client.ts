export class ApiError extends Error {
  readonly status: number
  readonly code?: string
  constructor(status: number, message: string, code?: string) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.code = code
  }
}

// TODO(Phase 4): read the CSRF token issued with the session and send it on unsafe methods.
let csrfToken: string | null = null
export function setCsrfToken(token: string | null): void {
  csrfToken = token
}

export async function api<T>(path: string, init: RequestInit & { json?: unknown } = {}): Promise<T> {
  const { json, headers, ...rest } = init
  const h = new Headers(headers)
  h.set('Accept', 'application/json')
  if (json !== undefined) h.set('Content-Type', 'application/json')
  const method = (rest.method ?? (json !== undefined ? 'POST' : 'GET')).toUpperCase()
  if (csrfToken && method !== 'GET' && method !== 'HEAD') h.set('X-CSRF-Token', csrfToken)

  const res = await fetch(path, {
    credentials: 'include',
    ...rest,
    method,
    headers: h,
    body: json !== undefined ? JSON.stringify(json) : rest.body,
  })

  let body: unknown = null
  const text = await res.text()
  if (text) {
    try {
      body = JSON.parse(text)
    } catch {
      body = null
    }
  }
  if (!res.ok) {
    const e = (body as { error?: unknown } | null)?.error
    const msg = typeof e === 'string' ? e : ((e as { message?: string } | undefined)?.message ?? res.statusText)
    const code = typeof e === 'object' && e ? (e as { code?: string }).code : undefined
    throw new ApiError(res.status, msg || `HTTP ${res.status}`, code)
  }
  return body as T
}
