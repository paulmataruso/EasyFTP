// SPDX-License-Identifier: AGPL-3.0-only

import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { RouterProvider, createMemoryHistory, createRouter } from '@tanstack/react-router'
import { QueryClientProvider } from '@tanstack/react-query'
import { queryClient } from '../queryClient'
import { routeTree } from '../router'
import { reloadBranding } from '../branding'
import { mockApi, renderAt } from '../test/helpers'
import { fakeSession } from '../test/session'

function renderLogin() {
  const router = createRouter({ routeTree, history: createMemoryHistory({ initialEntries: ['/login'] }) })
  render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  )
  return router
}

function mockFetch(status: number) {
  const f = vi.fn<(r: Request) => Promise<Response>>(async () => new Response(status === 200 ? '{}' : '{"error":"x"}', { status }))
  vi.stubGlobal('fetch', f)
  return f
}

afterEach(() => vi.unstubAllGlobals())

async function fill(user: ReturnType<typeof userEvent.setup>) {
  await user.type(await screen.findByLabelText('Email or username'), 'dana')
  await user.type(screen.getByLabelText('Password'), 'secret')
  await user.click(screen.getByRole('button', { name: 'Sign in' }))
}

describe('login', () => {
  it('validates empty fields without calling the API', async () => {
    const f = mockFetch(200)
    const user = userEvent.setup()
    renderLogin()
    await user.click(await screen.findByRole('button', { name: 'Sign in' }))
    expect(screen.getByText('Enter your email or username.')).toBeInTheDocument()
    expect(screen.getByText('Enter your password.')).toBeInTheDocument()
    expect(screen.getByLabelText('Email or username')).toHaveAttribute('aria-invalid', 'true')
    expect(f.mock.calls.some((c) => new URL((c[0] as Request).url).pathname === '/api/v1/auth/login')).toBe(false)
  })

  it('posts credentials as JSON and shows the 401 message', async () => {
    const f = mockFetch(401)
    const user = userEvent.setup()
    renderLogin()
    await fill(user)
    expect(await screen.findByRole('alert')).toHaveTextContent("That username or password didn't work.")
    const req = f.mock.calls.map((c) => c[0] as Request).find((r) => new URL(r.url).pathname === '/api/v1/auth/login')!
    expect(new URL(req.url).pathname).toBe('/api/v1/auth/login')
    expect(req.method).toBe('POST')
    expect(req.credentials).toBe('include')
    expect(await req.json()).toEqual({ username: 'dana', password: 'secret' })
  })

  it.each([404, 501])('shows "isn\'t available yet" on %i', async (status) => {
    mockFetch(status)
    const user = userEvent.setup()
    renderLogin()
    await fill(user)
    expect(await screen.findByRole('alert')).toHaveTextContent("Sign-in isn't available yet.")
  })

  it('shows a lockout message on 429', async () => {
    mockFetch(429)
    const user = userEvent.setup()
    renderLogin()
    await fill(user)
    expect(await screen.findByRole('alert')).toHaveTextContent(/too many attempts/i)
  })

  it('toggles password visibility', async () => {
    const user = userEvent.setup()
    renderLogin()
    const pw = await screen.findByLabelText('Password')
    expect(pw).toHaveAttribute('type', 'password')
    await user.click(screen.getByRole('button', { name: 'Show password' }))
    await waitFor(() => expect(pw).toHaveAttribute('type', 'text'))
  })
})

const tok = { action_bg: '#111111', action_fg: '#ffffff', link: '#222222', selection_bg: '#333333', selection_fg: '#444444' }
const brandingBody = (tagline: string | null) => ({ company_name: 'Acme Builders', tagline, brand_color: '#123456', tokens: { light: tok, dark: tok }, logo_url: null, logo_dark_url: null, support_email: null, support_phone: null })

describe('login page extras', () => {
  it('sends a signed-in user home instead of showing the form', async () => {
    mockApi(fakeSession(), { 'GET /projects': { body: { items: [], next_cursor: null } }, 'GET /recent': { body: { items: [], next_cursor: null } } })
    const r = renderAt('/login')
    await waitFor(() => expect(r.router.state.location.pathname).toBe('/'))
    expect(screen.queryByLabelText('Password')).toBeNull()
  })

  it('shows the tagline only when one is set', async () => {
    mockApi(fakeSession(), { 'GET /auth/session': { status: 401, body: { status: 401, code: 'unauthenticated' } }, 'GET /branding': { body: brandingBody('Built on trust') } })
    await reloadBranding()
    const { unmount } = renderAt('/login')
    expect(await screen.findByText('Built on trust')).toBeInTheDocument()
    unmount()
    mockApi(fakeSession(), { 'GET /auth/session': { status: 401, body: { status: 401, code: 'unauthenticated' } }, 'GET /branding': { body: brandingBody('') } })
    await reloadBranding()
    renderAt('/login')
    await screen.findByLabelText('Password')
    expect(screen.queryByText('Built on trust')).toBeNull()
  })

  it('titles the tab with the company name', async () => {
    mockApi(fakeSession(), { 'GET /auth/session': { status: 401, body: { status: 401, code: 'unauthenticated' } }, 'GET /branding': { body: brandingBody(null) } })
    await reloadBranding()
    renderAt('/login')
    await waitFor(() => expect(document.title).toBe('Sign in · Acme Builders'))
  })

  it('tells people to ask an administrator when email is not set up', async () => {
    mockApi(fakeSession(), { 'GET /auth/session': { status: 401, body: { status: 401, code: 'unauthenticated' } }, 'GET /meta': { body: { version: '1', tls_mode: 'http', insecure_transport: true, password_reset_available: false } } })
    renderAt('/login')
    expect(await screen.findByText('Forgot your password? Ask your administrator to reset it.')).toBeInTheDocument()
    expect(screen.queryByRole('link', { name: 'Forgot password?' })).toBeNull()
  })

  it('keeps the forgot-password link when email works', async () => {
    mockApi(fakeSession(), { 'GET /auth/session': { status: 401, body: { status: 401, code: 'unauthenticated' } }, 'GET /meta': { body: { version: '1', tls_mode: 'http', insecure_transport: true, password_reset_available: true } } })
    renderAt('/login')
    expect(await screen.findByRole('link', { name: 'Forgot password?' })).toBeInTheDocument()
  })

  it('forgot-password page says to ask an administrator instead of "on its way"', async () => {
    mockApi(fakeSession(), { 'GET /meta': { body: { version: '1', tls_mode: 'http', insecure_transport: true, password_reset_available: false } } })
    renderAt('/forgot')
    expect(await screen.findByText('Forgot your password? Ask your administrator to reset it.')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Send reset link' })).toBeNull()
  })
})
