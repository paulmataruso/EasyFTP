// SPDX-License-Identifier: AGPL-3.0-only

import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { adminSession, mockApi, problem, renderAt, staffSession } from '../../test/helpers'

const client1 = {
  id: 'c1',
  name: 'Harbor Health Group',
  code: 'HHG',
  status: 'active',
  master: { id: 'u1', display_name: 'Dana Whitfield', email: 'dana@harbor.test' },
  invitation_pending: false,
  people_count: 4,
  project_count: 2,
  storage_bytes: 415_000_000_000,
  last_activity_at: null,
  created_at: '2026-10-01T00:00:00Z',
}

afterEach(() => vi.unstubAllGlobals())

describe('Clients list', { timeout: 15000 }, () => {
  it('shows clients', async () => {
    mockApi(adminSession(), { 'GET /admin/clients': { body: { items: [client1] } } })
    renderAt('/admin/clients')
    expect(await screen.findByText('Harbor Health Group')).toBeInTheDocument()
    expect(screen.getByText('415 GB')).toBeInTheDocument()
  })

  it('shows the empty state', async () => {
    mockApi(adminSession(), { 'GET /admin/clients': { body: { items: [] } } })
    renderAt('/admin/clients')
    expect(await screen.findByText('No clients yet')).toBeInTheDocument()
  })

  it('shows an error with retry', async () => {
    mockApi(adminSession(), { 'GET /admin/clients': problem(500, 'internal', 'Server broke') })
    renderAt('/admin/clients')
    expect(await screen.findByText('Server broke', {}, { timeout: 8000 })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Try again' })).toBeInTheDocument()
  })

  it('creates a client', async () => {
    const calls = mockApi(adminSession(), {
      'GET /admin/clients': { body: { items: [] } },
      'POST /admin/clients': { status: 201, body: { ...client1, id: 'c9', name: 'Acme' } },
      'GET /admin/clients/c9': { body: { ...client1, id: 'c9', name: 'Acme' } },
      'GET /admin/users': { body: { items: [] } },
    })
    renderAt('/admin/clients')
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'New client' }))
    await user.type(screen.getByLabelText('Client name'), 'Acme')
    await user.type(screen.getByLabelText('Master name'), 'Ann Lee')
    await user.type(screen.getByLabelText('Master email'), 'ann@acme.test')
    await user.click(screen.getByRole('button', { name: 'Create client' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path === '/admin/clients')).toBe(true))
    const post = calls.find((c) => c.method === 'POST')!
    expect(post.body).toMatchObject({ name: 'Acme', master: { display_name: 'Ann Lee', email: 'ann@acme.test' } })
    expect(await screen.findByRole('heading', { name: 'Acme' })).toBeInTheDocument()
  })

  it('offers the globally enabled file transfer apps, SFTP checked, and sends the choice', async () => {
    const calls = mockApi(adminSession(), {
      'GET /admin/clients': { body: { items: [] } },
      'POST /admin/clients': { status: 201, body: { ...client1, id: 'c9', name: 'Acme' } },
      'GET /admin/clients/c9': { body: { ...client1, id: 'c9', name: 'Acme' } },
      'GET /admin/users': { body: { items: [] } },
    })
    renderAt('/admin/clients')
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'New client' }))
    expect(screen.getByLabelText('SFTP')).toBeChecked()
    expect(screen.getByLabelText('FTPS')).not.toBeChecked()
    expect(screen.getByLabelText('WebDAV')).not.toBeChecked()
    expect(screen.queryByLabelText(/Plain FTP/)).toBeNull()
    await user.click(screen.getByLabelText('WebDAV'))
    await user.type(screen.getByLabelText('Client name'), 'Acme')
    await user.type(screen.getByLabelText('Master name'), 'Ann Lee')
    await user.type(screen.getByLabelText('Master email'), 'ann@acme.test')
    await user.click(screen.getByRole('button', { name: 'Create client' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path === '/admin/clients')).toBe(true))
    expect((calls.find((c) => c.method === 'POST')!.body as { allowed_protocols: string[] }).allowed_protocols).toEqual(['sftp', 'webdav'])
  })

  it('offers the system-wide apps even though the admin has no file transfer access of their own', async () => {
    mockApi(adminSession({ features: { sharing_enabled: true, protocols_available: [], protocols_enabled: ['sftp', 'ftps', 'webdav'] } }), {
      'GET /admin/clients': { body: { items: [] } },
    })
    renderAt('/admin/clients')
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'New client' }))
    expect(screen.getByLabelText('SFTP')).toBeChecked()
    expect(screen.getByLabelText('FTPS')).not.toBeChecked()
    expect(screen.getByLabelText('WebDAV')).not.toBeChecked()
  })

  it('hides New client without clients.manage', async () => {
    mockApi(staffSession(['clients.view']), { 'GET /admin/clients': { body: { items: [client1] } } })
    renderAt('/admin/clients')
    await screen.findByText('Harbor Health Group')
    expect(screen.queryByRole('button', { name: 'New client' })).not.toBeInTheDocument()
  })

  it('gives staff without clients.view the not-found page', async () => {
    mockApi(staffSession(['projects.view_all']), {})
    renderAt('/admin/clients')
    expect(await screen.findByText("This page isn't available")).toBeInTheDocument()
  })
})
