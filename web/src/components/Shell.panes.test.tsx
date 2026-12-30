// SPDX-License-Identifier: AGPL-3.0-only

import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { listing, mockApi, node, P1, project, renderAt } from '../test/helpers'
import { fakeSession } from '../test/session'
import { NAV_OVERLAY_QUERY } from './panes'

const plan = node({ id: 'n-plan', name: 'Plan.pdf', path: '/Plan.pdf' })

function api() {
  mockApi(fakeSession(), {
    [`GET /projects/${P1}`]: { body: project() },
    'GET /projects': { body: { items: [project()], next_cursor: null } },
    [`GET /projects/${P1}/nodes`]: { body: listing([plan]) },
  })
}

/** A window of a given width, as far as media queries are concerned. */
const windowOf = (width: number) =>
  vi.stubGlobal('matchMedia', (q: string) => {
    const max = /max-width: (\d+)px/.exec(q)
    return { matches: !!max && width <= Number(max[1]), media: q, addEventListener: () => {}, removeEventListener: () => {} }
  })

afterEach(() => {
  vi.unstubAllGlobals()
  localStorage.clear()
})

describe('resizable layout', () => {
  it('gives the navigation, the folder tree and the details panel their own dividers', async () => {
    api()
    const user = userEvent.setup()
    renderAt(`/p/${P1}/files`)
    expect(await screen.findByRole('separator', { name: 'Resize main navigation' })).toHaveAttribute('aria-valuenow', '248')
    expect(await screen.findByRole('separator', { name: 'Resize folder tree' })).toHaveAttribute('aria-valuenow', '240')
    await user.click(await screen.findByRole('checkbox', { name: /Plan\.pdf/ }))
    expect(await screen.findByRole('separator', { name: 'Resize details panel' })).toHaveAttribute('aria-valuenow', '340')
    expect(screen.queryByRole('button', { name: 'Navigation menu' })).toBeNull()
  })

  it('puts the navigation behind a toggle in a narrow window', async () => {
    windowOf(800)
    expect(window.matchMedia(NAV_OVERLAY_QUERY).matches).toBe(true)
    api()
    const user = userEvent.setup()
    const { router } = renderAt(`/p/${P1}/files`)
    const toggle = await screen.findByRole('button', { name: 'Navigation menu' })
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    await user.click(toggle)
    expect(toggle).toHaveAttribute('aria-expanded', 'true')
    await user.keyboard('{Escape}')
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    expect(toggle).toHaveFocus()
    await user.click(toggle)
    await user.click(screen.getByRole('link', { name: 'Recent' }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/recent'))
    expect(screen.getByRole('button', { name: 'Navigation menu' })).toHaveAttribute('aria-expanded', 'false')
  })

  it('keeps the details panel closed in a narrow window until asked for', async () => {
    windowOf(1000)
    api()
    const user = userEvent.setup()
    renderAt(`/p/${P1}/files`)
    await user.click(await screen.findByRole('checkbox', { name: /Plan\.pdf/ }))
    expect(screen.queryByRole('complementary', { name: /Details for/ })).toBeNull()
    await user.click(screen.getByRole('button', { name: 'Show details' }))
    expect(await screen.findByRole('complementary', { name: /Details for/ })).toBeInTheDocument()
  })
})
