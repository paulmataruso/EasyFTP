// SPDX-License-Identifier: AGPL-3.0-only

import { act, screen, within } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { reloadBranding } from '../branding'
import { mockApi, renderAt, staffSession } from '../test/helpers'

const tone = { action_bg: '#111111', action_fg: '#ffffff', link: '#222222', selection_bg: '#333333', selection_fg: '#444444' }
const branding = (over = {}) => ({
  company_name: 'EasyFTP',
  brand_color: '#2563EB',
  tokens: { light: tone, dark: tone },
  version: '1',
  ...over,
})

/** Renders the app shell with the given public branding and returns the header images (light, dark). */
async function header(over = {}) {
  mockApi(staffSession([]), { 'GET /branding': { body: branding(over) } })
  renderAt('/')
  const sidebar = await screen.findByRole('complementary', { name: 'Main' })
  await act(() => reloadBranding())
  const name = (over as { company_name?: string }).company_name ?? 'EasyFTP'
  return within(sidebar)
    .getAllByRole('img', { name })
    .map((i) => i.getAttribute('src'))
}

afterEach(() => vi.unstubAllGlobals())

describe('app header wordmark', () => {
  it('shows the EasyFTP wordmark when nothing is customised', async () => {
    expect(await header()).toEqual(['/wordmark.svg', '/wordmark-dark.svg'])
  })

  it('shows the custom wordmark for each theme, ahead of the logo', async () => {
    const got = await header({ company_name: 'Acme', logo_url: '/logo?v=1', wordmark_url: '/word?v=1', wordmark_dark_url: '/word-dark?v=1' })
    expect(got).toEqual(['/word?v=1', '/word-dark?v=1'])
  })

  it('uses a single custom wordmark in both themes', async () => {
    expect(await header({ company_name: 'Acme', logo_dark_url: '/logo-dark?v=1', wordmark_url: '/word?v=1' })).toEqual(['/word?v=1'])
  })

  it('falls back to the uploaded logo when there is no wordmark', async () => {
    expect(await header({ company_name: 'Acme', logo_url: '/logo?v=1' })).toEqual(['/logo?v=1'])
  })
})
