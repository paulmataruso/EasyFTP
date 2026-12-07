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

describe('Client detail password reset', { timeout: 15000 }, () => {
  const person = (over: Record<string, unknown>) => ({ id: 'u1', kind: 'client', username: 'x', display_name: 'Omar Haddad', email: 'omar@harbor.test', status: 'active', client_role: 'member', allowed_protocols: ['sftp'], created_at: '2026-10-01T00:00:00Z', ...over })
  async function menu(over: Record<string, unknown>) {
    mockApi(adminSession(), { 'GET /admin/clients/c1': { body: detail }, 'GET /admin/users': { body: { items: [person(over)] } } })
    renderAt('/admin/clients/c1')
    await userEvent.click(await screen.findByRole('tab', { name: /People/ }))
    await userEvent.click(await screen.findByRole('button', { name: 'More actions for Omar Haddad' }, { timeout: 8000 }))
    await screen.findByRole('menu')
  }
  it('is offered for an active person with an email', async () => {
    await menu({})
    expect(screen.getByRole('menuitem', { name: 'Send password reset email' })).toBeInTheDocument()
  })
  it('is not offered for a suspended person', async () => {
    await menu({ status: 'suspended' })
    expect(screen.queryByRole('menuitem', { name: 'Send password reset email' })).toBeNull()
  })
  it('is not offered without an email address', async () => {
    await menu({ email: null })
    expect(screen.queryByRole('menuitem', { name: 'Send password reset email' })).toBeNull()
  })
})

describe('Client detail edits and invites', { timeout: 15000 }, () => {
  it('sends empty strings, not null, to clear contact fields', async () => {
    const full = { ...detail, contact_name: 'Dana', contact_email: 'd@harbor.test', contact_phone: '555', notes: 'n' }
    const calls = mockApi(adminSession(), { 'GET /admin/clients/c1': { body: full }, 'GET /admin/users': { body: { items: [] } }, 'PATCH /admin/clients/c1': { body: full } })
    renderAt('/admin/clients/c1')
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'Edit' }))
    const dlg = await screen.findByRole('dialog')
    await user.clear(within(dlg).getByLabelText('Contact name'))
    await user.clear(within(dlg).getByLabelText('Contact phone'))
    await user.click(within(dlg).getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'PATCH')).toBe(true))
    const body = calls.find((c) => c.method === 'PATCH')!.body as Record<string, unknown>
    expect(body.contact_name).toBe('')
    expect(body.contact_phone).toBe('')
  })

  it('adds a team member without restricting file transfer apps', async () => {
    const calls = mockApi(adminSession(), { 'GET /admin/clients/c1': { body: detail }, 'GET /admin/users': { body: { items: [] } }, 'POST /admin/clients/c1/users': { status: 201, body: { id: 'u5' } } })
    renderAt('/admin/clients/c1')
    const user = userEvent.setup()
    await user.click(await screen.findByRole('tab', { name: /People/ }))
    await user.click(await screen.findByRole('button', { name: /Add team member|Invite/ }))
    const dlg = await screen.findByRole('dialog', { name: 'Add team member' })
    await user.type(within(dlg).getByLabelText('Name'), 'Sam Roe')
    await user.type(within(dlg).getByLabelText('Email'), 'sam@harbor.test')
    await user.click(within(dlg).getByRole('button', { name: 'Send invitation' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path === '/admin/clients/c1/users')).toBe(true))
    expect(calls.find((c) => c.path === '/admin/clients/c1/users')!.body).not.toHaveProperty('allowed_protocols')
  })
})
