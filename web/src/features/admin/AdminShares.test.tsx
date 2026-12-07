// SPDX-License-Identifier: AGPL-3.0-only

import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mockApi, problem, renderAt, staffSession } from '../../test/helpers'

const share = (over = {}) => ({
  id: 's1',
  kind: 'download',
  status: 'active',
  project: { id: 'p1', name: 'Riverside Clinic Expansion' },
  node: { id: 'n1', name: 'A-101 Ground Floor Plan.pdf', kind: 'file' },
  created_by: { id: 'u1', display_name: 'Omar Haddad' },
  created_at: '2026-12-02T10:00:00Z',
  expires_at: null,
  password_protected: true,
  download_count: 3,
  ...over,
})
const session = () => staffSession(['shares.manage_all'])
afterEach(() => vi.unstubAllGlobals())

describe('admin shared links', () => {
  it('lists links', async () => {
    mockApi(session(), { 'GET /admin/shares': { body: { items: [share()] } } })
    renderAt('/admin/shares')
    expect((await screen.findAllByText('A-101 Ground Floor Plan.pdf')).length).toBeGreaterThan(0)
    expect(screen.getByText('Omar Haddad')).toBeInTheDocument()
    expect(screen.getByText('Required')).toBeInTheDocument()
  })

  it('shows the empty state', async () => {
    mockApi(session(), { 'GET /admin/shares': { body: { items: [] } } })
    renderAt('/admin/shares')
    expect(await screen.findByText('No shared links yet')).toBeInTheDocument()
  })

  it('shows an error', async () => {
    mockApi(session(), { 'GET /admin/shares': problem(500, 'internal', 'Could not load links.') })
    renderAt('/admin/shares')
    expect(await screen.findByText('Could not load links.', {}, { timeout: 5000 })).toBeInTheDocument()
  })

  it('revokes a link with a reason', async () => {
    const calls = mockApi(session(), {
      'GET /admin/shares': { body: { items: [share()] } },
      'POST /admin/shares/s1/revoke': { body: share({ status: 'revoked' }) },
    })
    const user = userEvent.setup()
    renderAt('/admin/shares')
    await user.click(await screen.findByRole('button', { name: /Revoke/ }))
    const dlg = await screen.findByRole('dialog', { name: 'Revoke this link', hidden: true })
    await user.type(within(dlg).getByLabelText('Reason (optional)'), 'Sent in error')
    await user.click(within(dlg).getByRole('button', { name: 'Revoke link' }))
    await waitFor(() => expect(calls.some((c) => c.path === '/admin/shares/s1/revoke')).toBe(true))
    expect(calls.find((c) => c.path === '/admin/shares/s1/revoke')!.body).toEqual({ reason: 'Sent in error' })
    expect(await screen.findByText('The link was revoked.')).toBeInTheDocument()
  })

  it('is not found without shares.manage_all', async () => {
    mockApi(staffSession(['clients.view']), {})
    renderAt('/admin/shares')
    expect(await screen.findByText("This page isn't available")).toBeInTheDocument()
  })
})
