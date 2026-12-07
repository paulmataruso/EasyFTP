// SPDX-License-Identifier: AGPL-3.0-only

import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { RouterProvider, createMemoryHistory, createRouter } from '@tanstack/react-router'
import { routeTree } from '../router'

function renderLogin() {
  const router = createRouter({ routeTree, history: createMemoryHistory({ initialEntries: ['/login'] }) })
  render(<RouterProvider router={router} />)
  return router
}

function mockFetch(status: number) {
  const f = vi.fn().mockResolvedValue(new Response(status === 200 ? '{}' : '{"error":"x"}', { status }))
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
    expect(f).not.toHaveBeenCalled()
  })

  it('posts credentials as JSON and shows the 401 message', async () => {
    const f = mockFetch(401)
    const user = userEvent.setup()
    renderLogin()
    await fill(user)
    expect(await screen.findByRole('alert')).toHaveTextContent("That username or password didn't work.")
    const req = f.mock.calls[0][0] as Request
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
