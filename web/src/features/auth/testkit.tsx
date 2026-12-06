import { render } from '@testing-library/react'
import { QueryClientProvider } from '@tanstack/react-query'
import { RouterProvider, createMemoryHistory, createRoute, createRouter } from '@tanstack/react-router'
import { queryClient } from '../../queryClient'
import { LoginPage } from '../../routes/Login'
import { rootRoute, shellRoute } from '../../routes/tree'
import * as account from '../account/routes'
import * as auth from './routes'
import * as team from '../team/routes'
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

// Only this agent's areas plus a login page and a stub home, so tests don't depend on sibling areas.
const areas = [auth, account, team]
const routeTree = rootRoute.addChildren([
  createRoute({ getParentRoute: () => rootRoute, path: '/login', component: LoginPage }),
  ...areas.flatMap((a) => a.publicRoutes),
  shellRoute.addChildren([createRoute({ getParentRoute: () => shellRoute, path: '/', component: () => <h1>Home</h1> }), ...areas.flatMap((a) => a.shellRoutes)]),
])

export function renderAt(path: string) {
  queryClient.clear()
  const router = createRouter({ routeTree, history: createMemoryHistory({ initialEntries: [path] }) })
  render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  )
  return router
}

// jsdom does not implement the modal <dialog> API; provide a minimal version.
HTMLDialogElement.prototype.showModal = function (this: HTMLDialogElement) {
  this.setAttribute('open', '')
}
HTMLDialogElement.prototype.close = function (this: HTMLDialogElement) {
  this.removeAttribute('open')
  this.dispatchEvent(new Event('close'))
}
