// SPDX-License-Identifier: AGPL-3.0-only

import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { fakeSession } from '../../test/session'
import { mockApi, problem, renderAt } from '../../test/helpers'

const share = (over = {}) => ({
  id: 's1',
  kind: 'download',
  status: 'active',
  project: { id: 'p1', name: 'Riverside Clinic Expansion' },
  node: { id: 'n1', name: 'Structural Steel Shop Drawings', kind: 'dir' },
  created_by: { id: 'u1', display_name: 'Dana Whitfield' },
  created_at: '2026-12-02T10:00:00Z',
  expires_at: '2036-12-11T10:00:00Z',
  password_protected: true,
  download_count: 4,
  ...over,
})
afterEach(() => vi.unstubAllGlobals())

describe('shared links page', () => {
  it('lists my links', async () => {
    mockApi(fakeSession(), { 'GET /shares': { body: { items: [share()] } } })
    renderAt('/shares')
    expect(await screen.findByText('Structural Steel Shop Drawings')).toBeInTheDocument()
    expect(screen.getByText('Dana Whitfield')).toBeInTheDocument()
    expect(screen.getByText('Password')).toBeInTheDocument()
    expect(screen.getByText('Active')).toBeInTheDocument()
  })

  it('shows the empty state', async () => {
    mockApi(fakeSession(), { 'GET /shares': { body: { items: [] } } })
    renderAt('/shares')
    expect(await screen.findByText('No shared links yet')).toBeInTheDocument()
  })

  it('shows an error with retry', async () => {
    mockApi(fakeSession(), { 'GET /shares': problem(500, 'internal', 'Boom.') })
    renderAt('/shares')
    expect(await screen.findByText(/could not be loaded/i, {}, { timeout: 5000 })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Try again' })).toBeInTheDocument()
  })

  it('explains when sharing is off, without calling the API', async () => {
    const calls = mockApi(fakeSession({ features: { sharing_enabled: false, upload_requests_enabled: false, protocols_available: [], clamav_enabled: false, insecure_transport: false } }), {})
    renderAt('/shares')
    expect(await screen.findByText('Sharing is turned off')).toBeInTheDocument()
    expect(calls.some((c) => c.path === '/shares')).toBe(false)
  })

  it('turns a link off', async () => {
    const user = userEvent.setup()
    const calls = mockApi(fakeSession(), {
      'GET /shares': { body: { items: [share()] } },
      'POST /shares/s1/revoke': { body: share({ status: 'revoked' }) },
    })
    renderAt('/shares')
    await user.click(await screen.findByRole('button', { name: 'More actions for Structural Steel Shop Drawings' }))
    await user.click(await screen.findByRole('menuitem', { name: /Turn off link/ }))
    const dialog = await screen.findByRole('dialog', { name: 'Turn off this link?' })
    await user.type(within(dialog).getByLabelText('Reason (optional)'), 'Sent to wrong person')
    await user.click(within(dialog).getByRole('button', { name: 'Turn off link' }))
    await waitFor(() => expect(calls.find((c) => c.path === '/shares/s1/revoke')?.body).toEqual({ reason: 'Sent to wrong person' }))
    expect(await screen.findByText(/turned off/i, { selector: '.toast span' })).toBeInTheDocument()
  })

  it('creates a link for the node in the search params and shows the link once', async () => {
    const user = userEvent.setup()
    const calls = mockApi(fakeSession(), {
      'GET /shares': { body: { items: [] } },
      'GET /nodes/n9': { body: { id: 'n9', kind: 'dir', name: '06 Site Photos', path: '/06 Site Photos' } },
      'POST /shares': { status: 201, body: { share: share({ id: 's9' }), token: 'tok', url: 'https://files.example/s/tok' } },
    })
    renderAt('/shares?node=n9&name=06%20Site%20Photos&project=p1')
    const dialog = await screen.findByRole('dialog', { name: 'Create share link' })
    await user.click(within(dialog).getByLabelText('Require a password'))
    await user.type(within(dialog).getByLabelText('Password'), 'steel-erect-2026')
    await user.click(within(dialog).getByLabelText('Notify me when someone downloads'))
    await user.click(within(dialog).getByRole('button', { name: 'Create link' }))
    expect(await within(dialog).findByText('https://files.example/s/tok')).toBeInTheDocument()
    const post = calls.find((c) => c.method === 'POST' && c.path === '/shares')
    expect(post?.body).toMatchObject({ node_id: 'n9', kind: 'download', password: 'steel-erect-2026', notify_on_download: true })
  })

  it('shows a clear error when creation fails', async () => {
    const user = userEvent.setup()
    mockApi(fakeSession(), {
      'GET /shares': { body: { items: [] } },
      'GET /nodes/n9': { body: { id: 'n9', kind: 'file', name: 'a.pdf', path: '/a.pdf' } },
      'POST /shares': problem(409, 'sharing_disabled', 'Switched off.'),
    })
    renderAt('/shares?node=n9&name=a.pdf')
    const dialog = await screen.findByRole('dialog', { name: 'Create share link' })
    await user.click(within(dialog).getByRole('button', { name: 'Create link' }))
    expect(await within(dialog).findByText('Sharing is turned off for this project.')).toBeInTheDocument()
  })
})

describe('create link with a sharing policy', () => {
  const open = async (session: ReturnType<typeof fakeSession>, extra: Record<string, unknown> = {}) => {
    mockApi(session, {
      'GET /shares': { body: { items: [] } },
      'GET /nodes/n9': { body: { id: 'n9', kind: 'file', name: 'a.pdf', path: '/a.pdf' } },
      ...extra,
    } as never)
    renderAt('/shares?node=n9&name=a.pdf')
    return screen.findByRole('dialog', { name: 'Create share link' })
  }
  const admin = () => fakeSession({ user: { kind: 'admin' }, capabilities: [] })
  const policy = { section: 'sharing', version: 1, enabled: true, require_expiry: true, max_expiry_days: 10, require_password: true }

  it('hides Never, caps the expiry choices and requires a password', async () => {
    const dialog = await open(admin(), { 'GET /admin/settings/sharing': { body: policy } })
    await waitFor(() => expect(within(dialog).queryByRole('option', { name: 'Never' })).toBeNull())
    expect(within(dialog).queryByRole('option', { name: 'In 30 days' })).toBeNull()
    expect(within(dialog).getByRole('option', { name: 'In 7 days' })).toBeInTheDocument()
    expect(within(dialog).getByLabelText('Require a password')).toBeDisabled()
    expect(within(dialog).getByLabelText('Require a password')).toBeChecked()
    expect(within(dialog).getByRole('button', { name: 'Create link' })).toBeDisabled()
    await userEvent.type(within(dialog).getByLabelText('Password'), 'steel-erect-2026')
    expect(within(dialog).getByRole('button', { name: 'Create link' })).toBeEnabled()
  })

  it('shows the server reason for a policy failure, not the bare status', async () => {
    const user = userEvent.setup()
    const dialog = await open(fakeSession(), {
      'POST /shares': {
        status: 400,
        body: { type: 'about:blank', title: 'Bad Request', status: 400, code: 'validation_failed', errors: [{ field: 'expires_at', code: 'too_far', message: 'Links can last at most 10 days.' }] },
      },
    })
    await user.click(within(dialog).getByRole('button', { name: 'Create link' }))
    expect(await within(dialog).findByText('Links can last at most 10 days.')).toBeInTheDocument()
    expect(within(dialog).queryByText('Bad Request')).toBeNull()
  })

  it('explains a scan hold in plain words', async () => {
    const user = userEvent.setup()
    const dialog = await open(fakeSession(), { 'POST /shares': problem(409, 'scan_hold', 'Conflict') })
    await user.click(within(dialog).getByRole('button', { name: 'Create link' }))
    expect(await within(dialog).findByText(/checked for viruses or was held/)).toBeInTheDocument()
  })
})

describe('create link when email is not set up', () => {
  it('disables the email code switch and explains why', async () => {
    mockApi(fakeSession({ features: { ...fakeSession().features, email_configured: false } }), {
      'GET /shares': { body: { items: [] } },
      'GET /nodes/n9': { body: { id: 'n9', kind: 'file', name: 'a.pdf', path: '/a.pdf' } },
    })
    renderAt('/shares?node=n9&name=a.pdf')
    const dialog = await screen.findByRole('dialog', { name: 'Create share link' })
    expect(within(dialog).getByLabelText('Require an email code')).toBeDisabled()
    expect(within(dialog).getByText(/Email isn't set up yet, so codes can't be sent/)).toBeInTheDocument()
  })

  it('sends no expiry when Never is chosen', async () => {
    const user = userEvent.setup()
    const calls = mockApi(fakeSession(), {
      'GET /shares': { body: { items: [] } },
      'GET /nodes/n9': { body: { id: 'n9', kind: 'file', name: 'a.pdf', path: '/a.pdf' } },
      'POST /shares': { status: 201, body: { share: share({ id: 's9', expires_at: null }), token: 'tok', url: 'https://files.example/s/tok' } },
    })
    renderAt('/shares?node=n9&name=a.pdf')
    const dialog = await screen.findByRole('dialog', { name: 'Create share link' })
    await user.selectOptions(within(dialog).getByLabelText('Expires'), 'never')
    await user.click(within(dialog).getByRole('button', { name: 'Create link' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path === '/shares')).toBe(true))
    expect((calls.find((c) => c.path === '/shares' && c.method === 'POST')!.body as { expires_at: unknown }).expires_at).toBeNull()
  })
})
