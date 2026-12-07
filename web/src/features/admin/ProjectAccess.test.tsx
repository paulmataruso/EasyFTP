// SPDX-License-Identifier: AGPL-3.0-only

import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mockApi, problem, renderAt, staffSession } from '../../test/helpers'

const P = '/admin/projects/p1'
const project = {
  id: 'p1',
  code: 'RCX',
  name: 'Riverside Clinic Expansion',
  status: 'active',
  archived_mode: 'read_only',
  sharing_enabled: true,
  usage: { live_bytes: 0, live_files: 0, trash_bytes: 0, versions_bytes: 0, total_bytes: 0 },
  created_at: '2026-10-01T00:00:00Z',
}
const clientGrant = {
  id: 'g1',
  project_id: 'p1',
  holder: { principal_type: 'client', principal_id: 'c1', name: 'Harbor Health Group' },
  profile: 'full',
  can_share: true,
  expires_at: null,
  affected_users: 4,
  created_at: '2026-10-12T00:00:00Z',
  created_by: { id: 'u9', display_name: 'Jordan Price' },
}
const userGrant = {
  ...clientGrant,
  id: 'g2',
  holder: { principal_type: 'user', principal_id: 'u2', name: 'Leah Park', client_name: 'Park Structural Engineers' },
  profile: 'contributor',
  can_share: false,
  expires_at: '2027-03-31T12:00:00Z',
  affected_users: undefined,
}
const rule = {
  id: 'r1',
  project_id: 'p1',
  path: '/01 Contracts',
  audience: 'client_members',
  allowed: [],
  effect: 'hidden',
  created_at: '2026-10-12T00:00:00Z',
}
const session = () => staffSession(['projects.view_all', 'projects.manage', 'projects.grants.manage', 'clients.view'])
const base = (over: Record<string, unknown> = {}) => ({
  [`GET ${P}`]: { body: project },
  [`GET ${P}/grants`]: { body: { items: [clientGrant, userGrant] } },
  [`GET ${P}/folder-rules`]: { body: { items: [rule] } },
  'GET /admin/users': { body: { items: [{ id: 'u3', display_name: 'Omar Haddad', client: { id: 'c1', name: 'Harbor Health Group' } }] } },
  ...over,
})
afterEach(() => vi.unstubAllGlobals())

describe('project access', () => {
  it('shows grants and folder rules', async () => {
    mockApi(session(), base())
    renderAt(`${P}/access`)
    expect(await screen.findByRole('heading', { name: 'Riverside Clinic Expansion' })).toBeInTheDocument()
    expect(await screen.findByText(/Applies to 4 people/)).toBeInTheDocument()
    expect(screen.getByText(/Leah Park/)).toBeInTheDocument()
    expect(screen.getByText('Client members, not the master')).toBeInTheDocument()
    expect(screen.getByText('Hidden')).toBeInTheDocument()
  })

  it('redirects the project path to access', async () => {
    mockApi(session(), base())
    renderAt(P)
    expect(await screen.findByRole('heading', { name: 'Riverside Clinic Expansion' })).toBeInTheDocument()
  })

  it('shows empty states', async () => {
    mockApi(session(), base({ [`GET ${P}/grants`]: { body: { items: [] } }, [`GET ${P}/folder-rules`]: { body: { items: [] } } }))
    renderAt(`${P}/access`)
    expect(await screen.findByText('No client has access')).toBeInTheDocument()
    expect(screen.getByText('No folder rules')).toBeInTheDocument()
  })

  it('shows not found when the project is missing', async () => {
    mockApi(session(), base({ [`GET ${P}`]: problem(404, 'not_found') }))
    renderAt(`${P}/access`)
    expect(await screen.findByText("This page isn't available")).toBeInTheDocument()
  })

  it('shows an error when grants fail', async () => {
    mockApi(session(), base({ [`GET ${P}/grants`]: problem(500, 'internal', 'Grants failed.') }))
    renderAt(`${P}/access`)
    expect(await screen.findByText('Grants failed.', {}, { timeout: 5000 })).toBeInTheDocument()
  })

  it('revokes a grant, asking for the password when required', async () => {
    let first = true
    const sess = session()
    const calls = mockApi(sess, base({
      [`DELETE ${P}/grants/g1`]: () => {
        if (first) {
          first = false
          return problem(403, 'reauth_required')
        }
        return { status: 204 }
      },
      'POST /auth/reauth': { body: sess },
    }))
    const user = userEvent.setup()
    renderAt(`${P}/access`)
    await user.click(await screen.findByRole('button', { name: 'Revoke access for Harbor Health Group' }))
    await user.click(within(await screen.findByRole('dialog', { name: 'Revoke access', hidden: true })).getByRole('button', { name: 'Revoke access' }))
    const pw = await screen.findByLabelText('Your password')
    await user.type(pw, 'secret')
    await user.click(screen.getByRole('button', { name: 'Confirm' }))
    await waitFor(() => expect(calls.filter((c) => c.method === 'DELETE')).toHaveLength(2))
    expect(await screen.findByText('Access was revoked.')).toBeInTheDocument()
  })

  it('explains effective access in plain language', async () => {
    const calls = mockApi(session(), base({
      [`GET ${P}/effective-access`]: {
        body: {
          user: { id: 'u3', display_name: 'Omar Haddad' },
          project_id: 'p1',
          path: '/',
          profile: 'contributor',
          permissions: ['list'],
          results: [
            { permission: 'list', allowed: true, reason: 'Included in Contributor.' },
            { permission: 'delete', allowed: false, reason: "Contributor, set by Dana, and Contributor does not include delete." },
          ],
          sources: [{ type: 'member_access', description: "Contributor, set by Dana within the client's Full access" }],
        },
      },
    }))
    const user = userEvent.setup()
    renderAt(`${P}/access`)
    const panel = await screen.findByRole('region', { name: "Check someone's access" })
    await within(panel).findByRole('option', { name: /Omar Haddad/ })
    await user.selectOptions(within(panel).getByLabelText('Person'), 'u3')
    await user.click(within(panel).getByRole('button', { name: 'Check access' }))
    expect(await within(panel).findByText('Included in Contributor.')).toBeInTheDocument()
    expect(within(panel).getByText(/does not include delete/)).toBeInTheDocument()
    expect(within(panel).getByText("Contributor, set by Dana within the client's Full access")).toBeInTheDocument()
    expect(calls.find((c) => c.path.endsWith('/effective-access'))!.query.get('user_id')).toBe('u3')
  })

  it('is not found without project capabilities', async () => {
    mockApi(staffSession(['clients.view']), {})
    renderAt(`${P}/access`)
    expect(await screen.findByText("This page isn't available")).toBeInTheDocument()
  })
})

describe('project access expiry', { timeout: 15000 }, () => {
  it('sends null when a grant is changed to no expiry', async () => {
    const calls = mockApi(session(), base({ [`PATCH ${P}/grants/g2`]: { body: { ...userGrant, expires_at: null } } }))
    renderAt(`${P}/access`)
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'Change access for Leah Park' }))
    const dlg = await screen.findByRole('dialog')
    const field = within(dlg).getByLabelText('Expires')
    expect(field).toHaveValue('2027-03-31')
    await user.clear(field)
    await user.click(within(dlg).getByRole('button', { name: 'Save changes' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'PATCH')).toBe(true))
    expect((calls.find((c) => c.method === 'PATCH')!.body as Record<string, unknown>).expires_at).toBeNull()
  })
})

describe('edit project', () => {
  const full = { ...project, description: 'Clinic wing', site_address: '12 Main St', quota_bytes: 5_000_000_000, primary_client: { id: 'c1', name: 'Harbor Health Group' } }
  const withClients = (over: Record<string, unknown> = {}) =>
    base({ [`GET ${P}`]: { body: full }, 'GET /admin/clients': { body: { items: [{ id: 'c1', name: 'Harbor Health Group' }, { id: 'c2', name: 'Park Structural' }], next_cursor: null } }, ...over })

  it('links to the project files', async () => {
    mockApi(session(), withClients())
    renderAt(P + '/access')
    const link = await screen.findByRole('link', { name: 'Open files' })
    expect(link).toHaveAttribute('href', '/p/p1/files')
  })

  it('saves details, clears text with an empty string and sets the quota in bytes', async () => {
    const calls = mockApi(session(), withClients({ [`PATCH ${P}`]: { body: full }, [`PUT ${P}/quota`]: { body: full } }))
    renderAt(P + '/access')
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'Edit project' }))
    const dlg = await screen.findByRole('dialog', { name: 'Edit project' })
    await user.clear(within(dlg).getByLabelText('Description'))
    await user.clear(within(dlg).getByLabelText('Storage quota in GB'))
    await user.type(within(dlg).getByLabelText('Storage quota in GB'), '2.5')
    await user.selectOptions(within(dlg).getByLabelText('Client'), 'c2')
    await user.click(within(dlg).getByRole('button', { name: 'Save project' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'PUT' && c.path === `${P}/quota`)).toBe(true))
    const patch = calls.find((c) => c.method === 'PATCH')!.body as Record<string, unknown>
    expect(patch).toMatchObject({ name: 'Riverside Clinic Expansion', code: 'RCX', description: '', site_address: '12 Main St', primary_client_id: 'c2' })
    expect(calls.find((c) => c.path === `${P}/quota`)!.body).toEqual({ quota_bytes: 2_500_000_000 })
  })

  it('refuses a quota of 0 GB with a clear message', async () => {
    mockApi(session(), withClients())
    renderAt(P + '/access')
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'Edit project' }))
    const dlg = await screen.findByRole('dialog', { name: 'Edit project' })
    await user.clear(within(dlg).getByLabelText('Storage quota in GB'))
    await user.type(within(dlg).getByLabelText('Storage quota in GB'), '0')
    expect(within(dlg).getByText(/greater than 0 GB/)).toBeInTheDocument()
    expect(within(dlg).getByRole('button', { name: 'Save project' })).toBeDisabled()
  })

  it('hides Edit project without projects.manage', async () => {
    mockApi(staffSession(['projects.view_all', 'projects.grants.manage']), withClients())
    renderAt(P + '/access')
    await screen.findByRole('link', { name: 'Open files' })
    expect(screen.queryByRole('button', { name: 'Edit project' })).toBeNull()
  })
})
