// SPDX-License-Identifier: AGPL-3.0-only
import { act, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { adminSession, mockApi, renderAt, P1, problem } from '../test/helpers'

afterEach(() => vi.unstubAllGlobals())

const ROUTES = [
  '/', '/recent', '/starred', '/trash', '/shares', '/about', '/account', '/account/connect', '/team', '/activity',
  `/p/${P1}/files`, `/p/${P1}/files/Sub`, `/p/${P1}/preview/a.pdf`,
  '/admin', '/admin/clients', '/admin/clients/c1', '/admin/projects', `/admin/projects/${P1}/access`, '/admin/people',
  '/admin/shares', '/admin/audit', '/admin/branding', '/admin/settings/protocols', '/admin/settings/security',
]
const page = { items: [], next_cursor: null }

async function sweep(replies: Parameters<typeof mockApi>[1]) {
  mockApi(adminSession(), replies)
  const r = renderAt('/')
  await screen.findByRole('heading', { name: 'Home' })
  for (const p of ROUTES) {
    await act(async () => { await r.router.navigate({ to: p as never }) })
    await new Promise((res) => setTimeout(res, 60))
    const crashed = screen.queryByText(/Something went wrong|This page couldn.t be shown/)
    expect(crashed, `crash at ${p}`).toBeNull()
  }
  // and back through the data pages a second time (cache now populated by the other shape)
  for (const p of ['/', '/recent', '/', '/starred', '/trash', '/recent', '/']) {
    await act(async () => { await r.router.navigate({ to: p as never }) })
    await new Promise((res) => setTimeout(res, 60))
    expect(screen.queryByText(/Something went wrong|This page couldn.t be shown/), `crash at ${p} (2nd)`).toBeNull()
  }
}

describe('navigation sweep', () => {
  it('survives every route when the API answers 404 everywhere', async () => {
    await sweep({})
  }, 60000)
  it('survives every route when the API answers 500 everywhere', async () => {
    await sweep({ 'GET /*': problem(500, 'internal') })
  }, 120000)
  it('survives every route with empty pages', async () => {
    await sweep({ 'GET /projects': { body: page }, 'GET /recent': { body: page }, 'GET /starred': { body: page }, 'GET /trash': { body: page } })
  }, 60000)
})
