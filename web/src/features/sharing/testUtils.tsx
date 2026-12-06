import { QueryClientProvider } from '@tanstack/react-query'
import { RouterProvider, createMemoryHistory, createRouter } from '@tanstack/react-router'
import { render } from '@testing-library/react'
import { vi } from 'vitest'
import { queryClient } from '../../queryClient'
import { routeTree } from '../../router'
import type { SessionInfo } from '../../session'
import { fakeSession } from '../../test/session'

// jsdom does not implement the modal <dialog> API; provide a minimal version for every admin test.
const dialogProto = HTMLDialogElement.prototype
dialogProto.showModal = function (this: HTMLDialogElement) {
  this.setAttribute('open', '')
}
dialogProto.close = function (this: HTMLDialogElement) {
  this.removeAttribute('open')
  this.dispatchEvent(new Event('close'))
}

export interface Call {
  method: string
  path: string
  query: URLSearchParams
  body: unknown
}
export type Reply = { status?: number; body?: unknown } | ((c: Call) => { status?: number; body?: unknown })

/** Companyside session helper: staff with the given capabilities, or the portal admin. */
export function staffSession(capabilities: SessionInfo['capabilities'], over: Parameters<typeof fakeSession>[0] = {}) {
  return fakeSession({
    user: { kind: 'staff', username: 'jordan', display_name: 'Jordan Price', client: null, client_role: null, staff_role: { id: 'r1', name: 'Project Manager' } },
    capabilities,
    ...over,
  })
}
export const adminSession = (over: Parameters<typeof fakeSession>[0] = {}) =>
  fakeSession({ user: { kind: 'admin', username: 'admin', display_name: 'Admin', client: null, client_role: null, staff_role: null }, capabilities: [], ...over })

/**
 * Stubs fetch. Keys are 'METHOD /path' relative to /api/v1 (a trailing `*` matches a prefix).
 * Unmatched requests answer 404 problem+json. Returns the recorded calls.
 */
export function mockApi(session: SessionInfo, routes: Record<string, Reply>) {
  const calls: Call[] = []
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: Request | string, init?: RequestInit) => {
      const req = typeof input === 'string' ? new Request(input, init) : input
      const url = new URL(req.url)
      const path = url.pathname.replace(/^\/api\/v1/, '')
      let body: unknown
      if (req.method !== 'GET' && req.method !== 'HEAD') {
        const t = await req.clone().text()
        try {
          body = t ? JSON.parse(t) : undefined
        } catch {
          body = t // multipart and other non-JSON bodies
        }
      }
      const call: Call = { method: req.method, path, query: url.searchParams, body }
      calls.push(call)
      const all: Record<string, Reply> = { 'GET /auth/session': { body: session }, ...routes }
      const key = `${req.method} ${path}`
      let reply = all[key]
      if (!reply) {
        const k = Object.keys(all).find((x) => x.endsWith('*') && key.startsWith(x.slice(0, -1)))
        if (k) reply = all[k]
      }
      const r = reply ? (typeof reply === 'function' ? reply(call) : reply) : { status: 404, body: { type: 'about:blank', title: 'Not found', status: 404, code: 'not_found' } }
      const status = r.status ?? 200
      if (status === 204 || r.body === undefined) return new Response(null, { status })
      return new Response(JSON.stringify(r.body), {
        status,
        headers: { 'Content-Type': status >= 400 ? 'application/problem+json' : 'application/json' },
      })
    }),
  )
  return calls
}

export const problem = (status: number, code: string, detail = code) => ({ status, body: { type: 'about:blank', title: detail, status, detail, code } })

/** Render the real router (so the shell guard runs) at a path. */
export function renderAt(path: string) {
  queryClient.clear()
  const router = createRouter({ routeTree, history: createMemoryHistory({ initialEntries: [path] }) })
  return render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  )
}
