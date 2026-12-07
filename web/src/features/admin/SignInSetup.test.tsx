// SPDX-License-Identifier: AGPL-3.0-only

import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { adminSession, mockApi, renderAt } from '../../test/helpers'
import { fakeSession } from '../../test/session'
import { generatePassword } from './SignInSetup'

afterEach(() => vi.unstubAllGlobals())

const features = (email_configured: boolean) => ({ ...fakeSession().features, email_configured })
const base = { username: 'x', allowed_protocols: ['sftp'], created_at: '2026-12-01T09:00:00Z' }
const jordan = { ...base, id: 'u-admin', kind: 'admin', display_name: 'Jordan Price', email: 'j@n.example', status: 'active' }
const marcus = { ...base, id: 'u-staff', kind: 'staff', display_name: 'Marcus Lee', email: 'm@n.example', status: 'active', staff_role: { id: 'r1', name: 'PM' }, file_access: 'all_projects' }
const invited = { ...base, id: 'u-inv', kind: 'staff', display_name: 'Ivy Invited', email: 'i@n.example', status: 'invited', staff_role: { id: 'r1', name: 'PM' }, file_access: 'all_projects' }
const peopleRoutes = (items: unknown[]) =>
  ({
    'GET /admin/users': (c: { query: URLSearchParams }) => ({ body: { items: c.query.get('kind') === 'admin' ? [jordan] : c.query.get('kind') === 'staff' ? items : [] } }),
    'GET /admin/staff-roles': { body: { items: [{ id: 'r1', name: 'PM', capabilities: [], built_in: false, member_count: 1 }] } },
    'GET /admin/capabilities': { body: { items: [] } },
    'GET /admin/clients': { body: { items: [] } },
  }) as unknown as Record<string, object>

const client1 = { id: 'c9', name: 'Acme', code: 'ACM', status: 'active', master: null, invitation_pending: false, people_count: 0, project_count: 0, storage_bytes: 0, created_at: '2026-10-01T00:00:00Z' }

async function openNewClient() {
  const user = userEvent.setup()
  await user.click(await screen.findByRole('button', { name: 'New client' }))
  await user.type(screen.getByLabelText('Client name'), 'Acme')
  await user.type(screen.getByLabelText('Master name'), 'Ann Lee')
  return user
}

describe('generatePassword', () => {
  it('makes long passwords without look-alike characters', () => {
    for (let i = 0; i < 20; i++) {
      const p = generatePassword()
      expect(p.length).toBeGreaterThanOrEqual(16)
      expect(p).not.toMatch(/[0OIl1]/)
    }
  })
})

describe('Sign-in setup', { timeout: 15000 }, () => {
  it('defaults to the invitation when email is configured', async () => {
    mockApi(adminSession({ features: features(true) }), { 'GET /admin/clients': { body: { items: [] } } })
    renderAt('/admin/clients')
    await openNewClient()
    expect(screen.getByRole('radio', { name: 'Email them an invitation' })).toBeChecked()
    expect(screen.queryByLabelText('Password')).toBeNull()
  })

  it('defaults to a password and disables the invitation when email is not set up', async () => {
    mockApi(adminSession({ features: features(false) }), { 'GET /admin/clients': { body: { items: [] } } })
    renderAt('/admin/clients')
    await openNewClient()
    expect(screen.getByRole('radio', { name: 'Set a password now' })).toBeChecked()
    expect(screen.getByRole('radio', { name: 'Email them an invitation' })).toBeDisabled()
    expect(screen.getByText(/Email is not set up/)).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Set up email' })).toBeInTheDocument()
    expect(screen.getByLabelText('Master email (optional)')).toBeInTheDocument()
  })

  it('creates a client with a password and no email', async () => {
    const calls = mockApi(adminSession({ features: features(false) }), {
      'GET /admin/clients': { body: { items: [] } },
      'POST /admin/clients': { status: 201, body: client1 },
      'GET /admin/clients/c9': { body: client1 },
      'GET /admin/users': { body: { items: [] } },
    })
    renderAt('/admin/clients')
    const user = await openNewClient()
    const create = screen.getByRole('button', { name: 'Create client' })
    expect(create).toBeDisabled()
    await user.type(screen.getByLabelText('Username'), 'ann')
    await user.click(screen.getByRole('button', { name: 'Generate' }))
    const pw = (screen.getByLabelText('Password') as HTMLInputElement).value
    expect(pw.length).toBeGreaterThanOrEqual(16)
    await user.click(create)
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path === '/admin/clients')).toBe(true))
    const body = calls.find((c) => c.method === 'POST')!.body as { master: Record<string, unknown> }
    expect(body.master).toEqual({ display_name: 'Ann Lee', username: 'ann', initial_password: { password: pw, must_change_password: true } })
    expect(body.master).not.toHaveProperty('email')
    expect(await screen.findByText(/Give them the username ann/)).toBeInTheDocument()
  })

  it('keeps the invitation body unchanged', async () => {
    const calls = mockApi(adminSession({ features: features(true) }), {
      'GET /admin/clients': { body: { items: [] } },
      'POST /admin/clients': { status: 201, body: client1 },
      'GET /admin/clients/c9': { body: client1 },
      'GET /admin/users': { body: { items: [] } },
    })
    renderAt('/admin/clients')
    const user = await openNewClient()
    await user.type(screen.getByLabelText('Master email'), 'ann@acme.test')
    await user.click(screen.getByRole('button', { name: 'Create client' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path === '/admin/clients')).toBe(true))
    expect((calls.find((c) => c.method === 'POST')!.body as { master: unknown }).master).toEqual({ display_name: 'Ann Lee', email: 'ann@acme.test' })
  })

  it('shows a password policy error on the password field', async () => {
    mockApi(adminSession({ features: features(false) }), {
      'GET /admin/clients': { body: { items: [] } },
      'POST /admin/clients': {
        status: 400,
        body: { type: 'about:blank', title: 'Invalid', status: 400, code: 'validation_failed', errors: [{ field: 'master.initial_password.password', code: 'too_weak', message: 'That password is too common.' }] },
      },
    })
    renderAt('/admin/clients')
    const user = await openNewClient()
    await user.type(screen.getByLabelText('Username'), 'ann')
    await user.type(screen.getByLabelText('Password'), 'passwordpassword')
    await user.click(screen.getByRole('button', { name: 'Create client' }))
    const field = screen.getByLabelText('Password')
    await waitFor(() => expect(field).toHaveAttribute('aria-invalid', 'true'))
    expect(screen.getByText('That password is too common.')).toBeInTheDocument()
  })

  it('sets a password for an existing person', async () => {
    const calls = mockApi(adminSession({ features: features(true) }), { ...peopleRoutes([marcus]), 'PUT /admin/users/u-staff/password': { status: 204 } })
    renderAt('/admin/people')
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'More actions for Marcus Lee' }))
    await user.click(await screen.findByRole('menuitem', { name: 'Set password' }))
    const dlg = await screen.findByRole('dialog', { name: 'Set password for Marcus Lee' })
    await user.type(within(dlg).getByLabelText('Password'), 'a-long-passphrase')
    await user.click(within(dlg).getByRole('switch'))
    await user.click(within(dlg).getByRole('button', { name: 'Set password' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
    expect(calls.find((c) => c.method === 'PUT')!.body).toEqual({ password: 'a-long-passphrase', must_change_password: false })
  })

  it('explains that setting a password activates an invited person', async () => {
    mockApi(adminSession({ features: features(true) }), peopleRoutes([invited]))
    renderAt('/admin/people')
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'More actions for Ivy Invited' }))
    await user.click(await screen.findByRole('menuitem', { name: 'Set password' }))
    expect(await screen.findByText(/invitation stops working/)).toBeInTheDocument()
  })

  it('does not offer Set password for the signed-in user or admins, and disables email actions without email', async () => {
    const self = { ...marcus, id: '0190a000-0000-7000-8000-000000000001', display_name: 'Self Person' }
    mockApi(adminSession({ features: features(false) }), peopleRoutes([self, invited]))
    renderAt('/admin/people')
    const user = userEvent.setup()
    await screen.findByText('Self Person')
    // The portal admin row offers only file-transfer access, never Set password.
    await user.click(screen.getByRole('button', { name: 'More actions for Jordan Price' }))
    expect(screen.queryByRole('menuitem', { name: 'Set password' })).toBeNull()
    await user.keyboard('{Escape}')
    await user.click(screen.getByRole('button', { name: 'More actions for Self Person' }))
    expect(screen.queryByRole('menuitem', { name: 'Set password' })).toBeNull()
    expect(screen.getByRole('menuitem', { name: /Send password reset/ })).toHaveAttribute('aria-disabled', 'true')
  })

  it('adds a staff member with a password', async () => {
    const calls = mockApi(adminSession({ features: features(false) }), { ...peopleRoutes([marcus]), 'POST /admin/users/staff': { status: 201, body: marcus } })
    renderAt('/admin/people')
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'Add staff member' }))
    const dlg = await screen.findByRole('dialog', { name: 'Add staff member' })
    await user.type(within(dlg).getByLabelText('Full name'), 'Sam Roe')
    await user.type(within(dlg).getByLabelText('Username'), 'sam')
    await user.type(within(dlg).getByLabelText('Password'), 'a-long-passphrase')
    await user.click(within(dlg).getByRole('button', { name: 'Create staff member' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path === '/admin/users/staff')).toBe(true))
    expect(calls.find((c) => c.path === '/admin/users/staff')!.body).toEqual({
      display_name: 'Sam Roe',
      username: 'sam',
      initial_password: { password: 'a-long-passphrase', must_change_password: true },
      staff_role_id: 'r1',
    })
  })
})
