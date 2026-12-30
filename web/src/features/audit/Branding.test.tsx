// SPDX-License-Identifier: AGPL-3.0-only

import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { fakeSession } from '../../test/session'
import { mockApi, problem, renderAt, staffSession } from '../../test/helpers'
import { checksFor, contrastRatio, levelOf, normalizeHex } from './contrast'

const tokens = {
  light: { action_bg: '#C2470A', action_fg: '#FFFFFF', link: '#B3420A', selection_bg: '#FDEEE5', selection_fg: '#1A1A1A' },
  dark: { action_bg: '#E8590C', action_fg: '#131619', link: '#FF9A5C', selection_bg: '#3A2417', selection_fg: '#FFFFFF' },
}
const published = {
  company_name: 'Northgate Construction',
  tagline: 'Project files for Northgate clients',
  support_email: 'support@northgate.example',
  support_phone: null,
  logo_url: '/api/v1/branding/assets/logo?v=1',
  brand_color: '#E8590C',
  tokens,
  version: 'v1',
}
const admin = (over = {}) => ({ published, has_unpublished_changes: false, email_footer: 'Footer', ...over })
const session = () => staffSession(['branding.manage'])
const preview = { 'POST /admin/branding/preview': { body: { tokens, contrast_checks: [], adjustments: [{ token: 'action_bg', from: '#E8590C', to: '#C2470A', message: 'Your colour is too light for white text, so buttons use a deeper shade.' }] } } }
afterEach(() => vi.unstubAllGlobals())

describe('contrast maths', () => {
  it('matches WCAG reference values', () => {
    expect(contrastRatio('#000000', '#FFFFFF')).toBeCloseTo(21, 0)
    expect(contrastRatio('#767676', '#FFFFFF')).toBeGreaterThan(4.5)
    expect(levelOf(7.1)).toBe('AAA')
    expect(levelOf(4.6)).toBe('AA')
    expect(levelOf(3)).toBe('fail')
    expect(normalizeHex('e8590c')).toBe('#E8590C')
    expect(normalizeHex('nope')).toBeNull()
    expect(checksFor('light', tokens.light)).toHaveLength(3)
  })
})

describe('branding page', () => {
  it('shows the published values, checks and previews', async () => {
    mockApi(session(), { 'GET /admin/branding': { body: admin() }, ...preview })
    renderAt('/admin/branding')
    expect(await screen.findByDisplayValue('Northgate Construction')).toBeInTheDocument()
    expect(screen.getByDisplayValue('#E8590C')).toBeInTheDocument()
    expect((await screen.findAllByText('Buttons', {}, { timeout: 3000 })).length).toBe(2)
    expect(screen.getAllByRole('img', { name: /Preview of the sign-in page/ })).toHaveLength(2)
    expect(await screen.findByText(/too light for white text/)).toBeInTheDocument()
  })

  it('shows an error with retry', async () => {
    mockApi(session(), { 'GET /admin/branding': problem(500, 'internal') })
    renderAt('/admin/branding')
    expect(await screen.findByText(/Branding could not be loaded/, {}, { timeout: 5000 })).toBeInTheDocument()
  })

  it('rejects a bad colour and disables publishing', async () => {
    const user = userEvent.setup()
    mockApi(session(), { 'GET /admin/branding': { body: admin() }, ...preview })
    renderAt('/admin/branding')
    const hex = await screen.findByLabelText('Colour')
    await user.clear(hex)
    await user.type(hex, '#12')
    expect(screen.getByText(/six-digit hex/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Publish' })).toBeDisabled()
  })

  it('saves a draft, then publishes after confirming', async () => {
    const user = userEvent.setup()
    const calls = mockApi(session(), {
      'GET /admin/branding': { body: admin() },
      ...preview,
      'PUT /admin/branding/draft': { body: { ...published, company_name: 'Northgate Files' } },
      'POST /admin/branding/publish': { body: admin() },
    })
    renderAt('/admin/branding')
    const name = await screen.findByLabelText('Company name')
    await user.clear(name)
    await user.type(name, 'Northgate Files')
    await user.click(screen.getByRole('button', { name: 'Save draft' }))
    await waitFor(() => expect(calls.find((c) => c.method === 'PUT' && c.path === '/admin/branding/draft')?.body).toMatchObject({ company_name: 'Northgate Files', brand_color: '#E8590C' }))
    expect(await screen.findByText('Draft saved')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Publish' }))
    const dialog = await screen.findByRole('dialog', { name: 'Publish branding?' })
    await user.click(within(dialog).getByRole('button', { name: 'Publish' }))
    await waitFor(() => expect(calls.some((c) => c.path === '/admin/branding/publish')).toBe(true))
    expect(await screen.findByText('Branding published')).toBeInTheDocument()
  })

  it('discards the draft after confirming', async () => {
    const user = userEvent.setup()
    const calls = mockApi(session(), {
      'GET /admin/branding': { body: admin({ has_unpublished_changes: true, draft: { ...published, company_name: 'Draft Co', version: 'd1' } }) },
      ...preview,
      'DELETE /admin/branding/draft': { status: 204 },
    })
    renderAt('/admin/branding')
    expect(await screen.findByDisplayValue('Draft Co')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Discard draft' }))
    const dialog = await screen.findByRole('dialog', { name: 'Discard the draft?' })
    await user.click(within(dialog).getByRole('button', { name: 'Discard draft' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'DELETE' && c.path === '/admin/branding/draft')).toBe(true))
    expect(await screen.findByText('Draft discarded')).toBeInTheDocument()
  })

  it('uploads a logo as multipart', async () => {
    const user = userEvent.setup()
    const calls: Request[] = []
    mockApi(session(), { 'GET /admin/branding': { body: admin() }, ...preview, 'PUT /admin/branding/assets/logo': { body: published } })
    const real = globalThis.fetch
    vi.stubGlobal('fetch', (req: Request) => {
      calls.push(req.clone())
      return real(req)
    })
    renderAt('/admin/branding')
    await screen.findByDisplayValue('Northgate Construction')
    await user.upload(screen.getByLabelText('Logo for light backgrounds file'), new File(['<svg/>'], 'logo.svg', { type: 'image/svg+xml' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'PUT' && c.url.endsWith('/admin/branding/assets/logo'))).toBe(true))
    const put = calls.find((c) => c.method === 'PUT' && c.url.endsWith('/assets/logo'))!
    expect(put.headers.get('content-type')).toMatch(/multipart\/form-data/)
    expect(await screen.findByText('Logo for light backgrounds updated')).toBeInTheDocument()
  })

  it('sets the header wordmark and clears it back to the default', async () => {
    const user = userEvent.setup()
    let custom = false
    const draft = () => ({ ...published, version: 'draft', wordmark_url: custom ? '/api/v1/admin/branding/assets/wordmark?v=abc' : null })
    const calls = mockApi(session(), {
      'GET /admin/branding': () => ({ body: admin({ draft: draft(), has_unpublished_changes: true }) }),
      ...preview,
      'PUT /admin/branding/assets/wordmark': () => {
        custom = true
        return { body: draft() }
      },
      'DELETE /admin/branding/assets/wordmark': () => {
        custom = false
        return { status: 204 }
      },
    })
    renderAt('/admin/branding')
    const title = 'header wordmark for light backgrounds'
    const current = () => screen.getByRole('img', { name: `Current ${title}` })
    await screen.findByDisplayValue('Northgate Construction')
    // Nothing uploaded and no dark logo: the header falls back to the company logo.
    expect(current()).toHaveAttribute('src', published.logo_url)
    expect(screen.queryByRole('button', { name: `Remove Header wordmark for light backgrounds` })).not.toBeInTheDocument()
    await user.upload(screen.getByLabelText('Header wordmark for light backgrounds file'), new File(['<svg/>'], 'w.svg', { type: 'image/svg+xml' }))
    expect(await screen.findByText('Header wordmark for light backgrounds updated')).toBeInTheDocument()
    await waitFor(() => expect(current()).toHaveAttribute('src', '/api/v1/admin/branding/assets/wordmark?v=abc'))
    await user.click(screen.getByRole('button', { name: 'Remove Header wordmark for light backgrounds' }))
    expect(await screen.findByText('Header wordmark for light backgrounds removed')).toBeInTheDocument()
    await waitFor(() => expect(current()).not.toHaveAttribute('src', '/api/v1/admin/branding/assets/wordmark?v=abc'))
    expect(calls.some((c) => c.method === 'DELETE' && c.path === '/admin/branding/assets/wordmark')).toBe(true)
  })

  it('previews the default EasyFTP wordmark when there is no logo or wordmark', async () => {
    mockApi(session(), { 'GET /admin/branding': { body: admin({ published: { ...published, logo_url: null } }) }, ...preview })
    renderAt('/admin/branding')
    expect(await screen.findByRole('img', { name: 'Current header wordmark for light backgrounds' })).toHaveAttribute('src', '/wordmark.svg')
    expect(screen.getByRole('img', { name: 'Current header wordmark for dark backgrounds' })).toHaveAttribute('src', '/wordmark-dark.svg')
  })

  it('rejects a non-image logo', async () => {
    const user = userEvent.setup({ applyAccept: false })
    mockApi(session(), { 'GET /admin/branding': { body: admin() }, ...preview })
    renderAt('/admin/branding')
    await screen.findByDisplayValue('Northgate Construction')
    await user.upload(screen.getByLabelText('Favicon file'), new File(['x'], 'a.pdf', { type: 'application/pdf' }))
    expect(await screen.findByText('Use an SVG or PNG file.')).toBeInTheDocument()
  })

  it('is not found without branding.manage', async () => {
    mockApi(fakeSession(), {})
    renderAt('/admin/branding')
    expect(await screen.findByText("This page isn't available")).toBeInTheDocument()
  })
})

describe('branding unsaved edits', () => {
  it('keeps unsaved text edits when the first logo upload creates a draft', async () => {
    const user = userEvent.setup()
    let uploaded = false
    const draft = { ...published, company_name: 'Northgate Construction', tagline: 'Project files for Northgate clients', version: 'd1' }
    const calls = mockApi(session(), {
      'GET /admin/branding': () => ({ body: uploaded ? admin({ draft, has_unpublished_changes: true }) : admin() }),
      ...preview,
      'PUT /admin/branding/assets/logo': () => {
        uploaded = true
        return { body: draft }
      },
    })
    renderAt('/admin/branding')
    const name = await screen.findByDisplayValue('Northgate Construction')
    await user.clear(name)
    await user.type(name, 'Northgate Builders')
    await user.upload(screen.getByLabelText('Logo for light backgrounds file'), new File(['<svg/>'], 'logo.svg', { type: 'image/svg+xml' }))
    expect(await screen.findByText('Logo for light backgrounds updated')).toBeInTheDocument()
    await waitFor(() => expect(calls.filter((c) => c.method === 'GET' && c.path === '/admin/branding').length).toBeGreaterThan(1))
    await new Promise((r) => setTimeout(r, 50))
    expect(screen.getByDisplayValue('Northgate Builders')).toBeInTheDocument()
    expect(screen.getByDisplayValue('Project files for Northgate clients')).toBeInTheDocument()
  }, 20000)
})
