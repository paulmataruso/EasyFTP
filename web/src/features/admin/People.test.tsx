// SPDX-License-Identifier: AGPL-3.0-only

import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'
import { adminSession, mockApi, problem, renderAt, staffSession } from '../../test/helpers'

const base = { username: 'x', allowed_protocols: ['sftp'], created_at: '2026-12-01T09:00:00Z' }
const jordan = { ...base, id: 'u-admin', kind: 'admin', display_name: 'Jordan Price', email: 'jordan@northgate.example', status: 'active' }
const marcus = { ...base, id: 'u-staff', kind: 'staff', display_name: 'Marcus Lee', email: 'marcus@northgate.example', status: 'active', staff_role: { id: 'r1', name: 'Project Manager' }, file_access: 'all_projects' }
const omar = { ...base, id: 'u-omar', kind: 'client', display_name: 'Omar Haddad', email: 'omar@harbor.example', status: 'active', client: { id: 'c1', name: 'Harbor Health Group' }, client_role: 'member' }
const roles = { items: [{ id: 'r1', name: 'Project Manager', capabilities: ['clients.view'], built_in: false, member_count: 1 }] }
const caps = {
  items: [
    { key: 'clients.view', label: 'View clients', delegable: true },
    { key: 'staff.manage', label: 'Manage staff', delegable: false },
  ],
}

function routes(extra: Record<string, unknown> = {}) {
  return {
    'GET /admin/users': (c: { query: URLSearchParams }) => {
      const k = c.query.get('kind')
      return { body: { items: k === 'admin' ? [jordan] : k === 'staff' ? [marcus] : [omar] } }
    },
    'GET /admin/staff-roles': { body: roles },
    'GET /admin/capabilities': { body: caps },
    'GET /admin/clients': { body: { items: [{ id: 'c1', name: 'Harbor Health Group' }] } },
    ...extra,
  } as never
}

describe('People', () => {
  it('lists staff with no actions on the portal admin row', async () => {
    mockApi(adminSession(), routes())
    renderAt('/admin/people')
    expect(await screen.findByText('Marcus Lee')).toBeInTheDocument()
    expect(screen.getByText('Portal admin')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'More actions for Jordan Price' })).toBeNull()
    expect(screen.getByRole('button', { name: 'More actions for Marcus Lee' })).toBeInTheDocument()
  })

  it('suspends a client user', async () => {
    const calls = mockApi(adminSession(), routes({ 'POST /admin/users/u-omar/suspend': { body: { ...omar, status: 'suspended' } } }))
    renderAt('/admin/people')
    const user = userEvent.setup()
    await user.click(await screen.findByRole('tab', { name: 'Client users' }))
    await user.click(await screen.findByRole('button', { name: 'More actions for Omar Haddad' }))
    await user.click(await screen.findByRole('menuitem', { name: 'Suspend' }))
    const dlg = await screen.findByRole('dialog', { name: /Suspend Omar Haddad/ })
    await user.type(within(dlg).getByLabelText(/Reason/), 'Left the project')
    await user.click(within(dlg).getByRole('button', { name: 'Suspend' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path === '/admin/users/u-omar/suspend')).toBe(true))
    expect(calls.find((c) => c.path.endsWith('/suspend'))?.body).toEqual({ reason: 'Left the project' })
    expect(await screen.findByText('Omar Haddad is suspended.')).toBeInTheDocument()
  })

  it('shows an empty state for client users', async () => {
    mockApi(adminSession(), routes({ 'GET /admin/users': { body: { items: [] } } }))
    renderAt('/admin/people')
    await userEvent.click(await screen.findByRole('tab', { name: 'Client users' }))
    expect(await screen.findByText('No client users found')).toBeInTheDocument()
  })

  it('shows an error with retry', async () => {
    mockApi(adminSession(), routes({ 'GET /admin/users': problem(422, 'bad', 'Server broke') }))
    renderAt('/admin/people')
    expect(await screen.findAllByText('Server broke')).not.toHaveLength(0)
    expect(screen.getAllByRole('button', { name: 'Try again' }).length).toBeGreaterThan(0)
  })

  it('renders the roles matrix with non-delegable rows locked', async () => {
    mockApi(adminSession(), routes())
    renderAt('/admin/people')
    await userEvent.click(await screen.findByRole('tab', { name: /Roles/ }))
    expect(await screen.findByText('View clients')).toBeInTheDocument()
    expect(screen.getByText('Portal admin only')).toBeInTheDocument()
  })

  it('hides Company staff from staff without staff.manage', async () => {
    mockApi(staffSession(['users.manage', 'clients.view']), routes())
    renderAt('/admin/people')
    expect(await screen.findByRole('tab', { name: 'Client users' })).toBeInTheDocument()
    expect(screen.queryByRole('tab', { name: 'Company staff' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Add staff member' })).toBeNull()
  })

  it('gives staff with no people capability the not-found page', async () => {
    mockApi(staffSession(['projects.view_all']), routes())
    renderAt('/admin/people')
    expect(await screen.findByText("This page isn't available")).toBeInTheDocument()
  })
})

describe('People password reset', () => {
  async function menuFor(person: Record<string, unknown>) {
    mockApi(adminSession(), routes({ 'GET /admin/users': (c: { query: URLSearchParams }) => ({ body: { items: c.query.get('kind') === 'staff' ? [person] : [] } }) }))
    renderAt('/admin/people')
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: `More actions for ${person.display_name}` }))
    await screen.findByRole('menu')
  }

  it('offers it for an active person with an email', async () => {
    await menuFor(marcus)
    expect(screen.getByRole('menuitem', { name: 'Send password reset' })).toBeInTheDocument()
  })
  it('does not offer it for an invited person', async () => {
    await menuFor({ ...marcus, status: 'invited' })
    expect(screen.getByRole('menuitem', { name: 'Resend invitation' })).toBeInTheDocument()
    expect(screen.queryByRole('menuitem', { name: 'Send password reset' })).toBeNull()
  })
  it('does not offer it without an email address', async () => {
    await menuFor({ ...marcus, email: null })
    expect(screen.queryByRole('menuitem', { name: 'Send password reset' })).toBeNull()
  })
})
