// SPDX-License-Identifier: AGPL-3.0-only

import { renderRoute } from '../../test/helpers'
import { fakeSession } from '../../test/session'
import type { SessionInfo } from '../../session'

export type Handler = (req: Request, body: unknown) => Response | object | undefined | Promise<Response | object | undefined>
export interface Call {
  method: string
  path: string
  query: URLSearchParams
  body: unknown
}

export const json = (data: unknown, status = 200) =>
  new Response(JSON.stringify(data), { status, headers: { 'Content-Type': status >= 400 ? 'application/problem+json' : 'application/json' } })
export const problem = (status: number, code: string, detail = 'x') => json({ status, code, title: detail, detail }, status)

/** Stub fetch. Handlers are keyed "METHOD /path" (path without /api/v1). Unmatched requests answer 404. */
export function mockApi(handlers: Record<string, Handler>) {
  const calls: Call[] = []
  const f = vi.fn(async (input: Request) => {
    const url = new URL(input.url)
    const path = url.pathname.replace(/^\/api\/v1/, '')
    const text = input.method === 'GET' ? '' : await input.clone().text()
    const body = text ? JSON.parse(text) : undefined
    calls.push({ method: input.method, path, query: url.searchParams, body })
    const h = handlers[`${input.method} ${path}`]
    if (!h) return problem(404, 'not_found', 'not found')
    const out = await h(input, body)
    if (out instanceof Response) return out
    if (out === undefined) return new Response(null, { status: 204 })
    return json(out)
  })
  vi.stubGlobal('fetch', f)
  return { calls, fetch: f, find: (method: string, path: string) => calls.filter((c) => c.method === method && c.path === path) }
}

export function sessionHandler(over?: Parameters<typeof fakeSession>[0]): Record<string, Handler> {
  const s: SessionInfo = fakeSession(over)
  return { 'GET /auth/session': () => s }
}

export const renderAt = (path: string) => renderRoute(path).router
