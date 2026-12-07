// SPDX-License-Identifier: AGPL-3.0-only
import { screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { fakeSession } from '../../test/session'
import { mockApi, problem, renderAt } from '../../test/helpers'

afterEach(() => vi.unstubAllGlobals())

// A data request answered 401 (session expired/revoked server-side) should send the user to /login; today the page just shows an error banner.
it('redirects to /login when a data request answers 401', async () => {
  mockApi(fakeSession(), { 'GET /recent': problem(401, 'unauthenticated', 'Sign in required'), 'GET /projects': problem(401, 'unauthenticated') })
  const r = renderAt('/recent')
  await screen.findByRole('heading', { name: 'Recent' })
  await new Promise((res) => setTimeout(res, 300))
  expect(r.router.state.location.pathname).toBe('/login')
})

it('clears cached data and the upload queue when the session expires', async () => {
  const { queryClient } = await import('../../queryClient')
  const { uploads } = await import('../files/uploadStore')
  const cancel = vi.fn()
  uploads.setDriverFactory(() => ({ start: () => undefined, pause: () => undefined, cancel }))
  mockApi(fakeSession(), { 'GET /recent': problem(401, 'unauthenticated', 'Sign in required'), 'GET /projects': { body: { items: [], next_cursor: null } } })
  const r = renderAt('/')
  await screen.findByRole('heading', { name: 'Home' })
  uploads.add([{ file: new File(['x'], 'a.txt') }], { projectId: 'p', parentId: null, label: 'L' }, 'keep_both')
  await r.router.navigate({ to: '/recent' })
  await waitFor(() => expect(r.router.state.location.pathname).toBe('/login'))
  expect(cancel).toHaveBeenCalled()
  expect(uploads.getSnapshot().items).toHaveLength(0)
  await waitFor(() => expect(queryClient.getQueryData(['session'])).toBeUndefined())
})

it('does not treat a wrong-password 401 as an expired session', async () => {
  const { notifySessionExpired, registerSessionExpiryHandler } = await import('../../sessionExpiry')
  const { ApiError } = await import('../../api/client')
  const fn = vi.fn()
  const off = registerSessionExpiryHandler(fn)
  notifySessionExpired(new ApiError(401, 'bad', 'invalid_credentials'))
  expect(fn).not.toHaveBeenCalled()
  notifySessionExpired(new ApiError(401, 'gone', 'unauthenticated'))
  expect(fn).toHaveBeenCalledTimes(1)
  off()
})
