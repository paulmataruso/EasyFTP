// SPDX-License-Identifier: AGPL-3.0-only

import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { adminSession, mockApi, problem, renderAt, staffSession } from '../../test/helpers'

const detail = {
  id: 'c1',
  name: 'Harbor Health Group',
  code: 'HHG',
  status: 'active',
  master: { id: 'u1', display_name: 'Dana Whitfield', email: 'dana@harbor.test' },
  invitation_pending: false,
  people_count: 1,
  project_count: 0,
  storage_bytes: 0,
  created_at: '2026-10-01T00:00:00Z',
  allowed_protocols: ['sftp'],
  sharing: { links_enabled: true, upload_requests_enabled: false },
}

afterEach(() => vi.unstubAllGlobals())

describe('Client detail', { timeout: 15000 }, () => {
  it('shows the client and master', async () => {
    mockApi(adminSession(), { 'GET /admin/clients/c1': { body: detail }, 'GET /admin/users': { body: { items: [] } } })
    renderAt('/admin/clients/c1')
    expect(await screen.findByRole('heading', { name: 'Harbor Health Group' })).toBeInTheDocument()
    expect(screen.getByText('Dana Whitfield')).toBeInTheDocument()
  })

  it('shows not found on 404', async () => {
    mockApi(adminSession(), { 'GET /admin/clients/c1': problem(404, 'not_found') })
    renderAt('/admin/clients/c1')
    expect(await screen.findByText("This page isn't available")).toBeInTheDocument()
  })

  it('shows an error with retry', async () => {
    mockApi(adminSession(), { 'GET /admin/clients/c1': problem(500, 'internal', 'Server broke') })
    renderAt('/admin/clients/c1')
    expect(await screen.findByText('Server broke', {}, { timeout: 8000 })).toBeInTheDocument()
  })

  it('suspends the client', async () => {
    const calls = mockApi(adminSession(), {
      'GET /admin/clients/c1': { body: detail },
      'GET /admin/users': { body: { items: [] } },
      'POST /admin/clients/c1/suspend': { body: { ...detail, status: 'suspended' } },
    })
    renderAt('/admin/clients/c1')
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'Suspend client' }))
    await user.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Suspend client' }))
    await waitFor(() => expect(calls.some((c) => c.path === '/admin/clients/c1/suspend')).toBe(true))
    expect(await screen.findByText('Suspended')).toBeInTheDocument()
  })

  it('hides lifecycle actions without clients.manage', async () => {
    mockApi(staffSession(['clients.view']), { 'GET /admin/clients/c1': { body: detail }, 'GET /admin/users': { body: { items: [] } } })
    renderAt('/admin/clients/c1')
    await screen.findByRole('heading', { name: 'Harbor Health Group' })
    expect(screen.queryByRole('button', { name: 'Suspend client' })).not.toBeInTheDocument()
  })
})
