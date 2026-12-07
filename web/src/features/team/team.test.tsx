// SPDX-License-Identifier: AGPL-3.0-only

import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { json, mockApi, problem, renderAt, sessionHandler } from '../auth/testkit'

afterEach(() => vi.unstubAllGlobals())

const ME = '0190a000-0000-7000-8000-000000000001'
const RIVERSIDE = { id: 'p1', name: 'Riverside Clinic Expansion' }
const ANNEX = { id: 'p2', name: 'Harbor Annex Fit-Out' }
const base = { kind: 'client', allowed_protocols: ['sftp'], created_at: '2026-01-01T00:00:00Z' }
const members = [
  { ...base, id: ME, username: 'dana', display_name: 'Dana Whitfield', email: 'dana@example.test', status: 'active', client_role: 'master', last_login_at: '2026-12-06T09:42:00Z', access: { mode: 'all_client_projects', projects: [] } },
  { ...base, id: 'u2', username: 'omar', display_name: 'Omar Haddad', email: 'omar@example.test', status: 'active', client_role: 'member', last_login_at: '2026-12-05T08:15:00Z', access: { mode: 'all_client_projects', projects: [] } },
  { ...base, id: 'u3', username: 'grace', display_name: 'Grace Kim', email: 'grace@example.test', status: 'invited', client_role: 'member', last_login_at: null, invitation: { sent_at: '2026-12-05T00:00:00Z', expires_at: '2026-12-12T00:00:00Z', expired: false }, access: { mode: 'selected', projects: [{ project: RIVERSIDE, profile: 'read_only' }] } },
  { ...base, id: 'u4', username: 'tom', display_name: 'Tom Reyes', email: 'tom@example.test', status: 'suspended', client_role: 'member', last_login_at: '2026-11-12T00:00:00Z', access: { mode: 'all_client_projects', projects: [] } },
]
const contributor = ['list', 'download', 'upload', 'overwrite', 'create_dirs', 'rename', 'copy']
const projects = {
  items: [
    { project: RIVERSIDE, ceiling_profile: 'contributor', ceiling_permissions: contributor },
    { project: ANNEX, ceiling_profile: 'read_only', ceiling_permissions: ['list', 'download'] },
  ],
}

function teamApi(over: Record<string, Parameters<typeof mockApi>[0][string]> = {}) {
  return mockApi({ ...sessionHandler(), 'GET /team/members': () => ({ items: members, next_cursor: null }), 'GET /team/projects': () => projects, ...over })
}

async function openMenu(user: ReturnType<typeof userEvent.setup>, name: string, item: string) {
  await user.click(await screen.findByRole('button', { name: `More actions for ${name}` }))
  await user.click(await screen.findByRole('menuitem', { name: item }))
}

describe('team page', () => {
  it('lists members with role, access and status, and no actions on yourself', async () => {
    teamApi()
    renderAt('/team')
    const table = await screen.findByRole('grid', { name: 'Team members' })
    expect(within(table).getByText('Client master')).toBeInTheDocument()
    expect(within(table).getByText('Invitation sent')).toBeInTheDocument()
    expect(within(table).getByText('Suspended')).toBeInTheDocument()
    expect(within(table).getByText('Riverside Clinic Expansion · Read only')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'More actions for Dana Whitfield' })).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'More actions for Omar Haddad' })).toBeInTheDocument()
  })

  it('is not available without team capabilities', async () => {
    teamApi({ ...sessionHandler({ client_capabilities: ['team.activity'], user: { client_role: 'member' } }) })
    renderAt('/team')
    expect(await screen.findByText("This page isn't available")).toBeInTheDocument()
  })

  it('hides actions the session cannot perform', async () => {
    teamApi({ ...sessionHandler({ client_capabilities: ['team.invite'] }) })
    renderAt('/team')
    expect(await screen.findByRole('button', { name: 'Invite member' })).toBeInTheDocument()
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'More actions for Grace Kim' }))
    expect(await screen.findByRole('menuitem', { name: 'Resend invitation' })).toBeInTheDocument()
    expect(screen.queryByRole('menuitem', { name: 'Remove from team' })).not.toBeInTheDocument()
    expect(screen.queryByRole('menuitem', { name: 'Edit project access' })).not.toBeInTheDocument()
  })

  it('shows empty and error states', async () => {
    teamApi({ 'GET /team/members': () => ({ items: [], next_cursor: null }) })
    renderAt('/team')
    expect(await screen.findByText('No team members yet')).toBeInTheDocument()
  })

  it('shows an error with retry', async () => {
    teamApi({ 'GET /team/members': () => problem(500, 'internal') })
    renderAt('/team')
    expect(await screen.findByRole('button', { name: 'Try again' }, { timeout: 5000 })).toBeInTheDocument()
  })

  it('invites a member to selected projects, capped by the ceiling', async () => {
    const api = teamApi({ 'POST /team/members': () => json(members[1], 201) })
    const user = userEvent.setup()
    renderAt('/team')
    await user.click(await screen.findByRole('button', { name: 'Invite member' }))
    await user.type(await screen.findByLabelText('Email'), 'leah@example.test')
    await user.type(screen.getByLabelText('Full name'), 'Leah Brandt')
    await user.click(screen.getByRole('radio', { name: /Selected projects/ }))
    const annex = await screen.findByLabelText('Permission for Harbor Annex Fit-Out')
    // Harbor Annex is capped at read only: no Contributor or Full access.
    expect(within(annex).queryByRole('option', { name: 'Contributor' })).not.toBeInTheDocument()
    expect(within(annex).getByRole('option', { name: 'Read only' })).toBeInTheDocument()
    expect(within(screen.getByLabelText('Permission for Riverside Clinic Expansion')).getByRole('option', { name: 'Contributor' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Send invitation' })).toBeDisabled()
    await user.click(screen.getByRole('checkbox', { name: 'Riverside Clinic Expansion' }))
    await user.selectOptions(screen.getByLabelText('Permission for Riverside Clinic Expansion'), 'contributor')
    await user.click(screen.getByRole('button', { name: 'Send invitation' }))
    await waitFor(() => expect(api.find('POST', '/team/members')).toHaveLength(1))
    expect(api.find('POST', '/team/members')[0].body).toEqual({
      email: 'leah@example.test',
      display_name: 'Leah Brandt',
      access: { mode: 'selected', projects: [{ project_id: 'p1', profile: 'contributor' }] },
    })
  })

  it('shows an inline error when the invitation is rejected', async () => {
    teamApi({ 'POST /team/members': () => problem(400, 'exceeds_ceiling', 'That is more access than your organisation has.') })
    const user = userEvent.setup()
    renderAt('/team')
    await user.click(await screen.findByRole('button', { name: 'Invite member' }))
    await user.type(await screen.findByLabelText('Email'), 'leah@example.test')
    await user.type(screen.getByLabelText('Full name'), 'Leah Brandt')
    await user.click(screen.getByRole('button', { name: 'Send invitation' }))
    expect(await screen.findByText('That is more access than your organisation has.')).toBeInTheDocument()
  })

  it('edits access for a member', async () => {
    const api = teamApi({ 'PUT /team/members/u3/access': () => members[2] })
    const user = userEvent.setup()
    renderAt('/team')
    await openMenu(user, 'Grace Kim', 'Edit project access')
    const select = await screen.findByLabelText('Permission for Riverside Clinic Expansion')
    expect(select).toHaveValue('read_only')
    await user.selectOptions(select, 'contributor')
    await user.click(screen.getByRole('button', { name: 'Save access' }))
    await waitFor(() => expect(api.find('PUT', '/team/members/u3/access')).toHaveLength(1))
    expect(api.find('PUT', '/team/members/u3/access')[0].body).toEqual({ mode: 'selected', projects: [{ project_id: 'p1', profile: 'contributor' }] })
  })

  it('suspends after confirmation and reactivates directly', async () => {
    const api = teamApi({ 'POST /team/members/u2/suspend': () => members[1], 'POST /team/members/u4/reactivate': () => members[3] })
    const user = userEvent.setup()
    renderAt('/team')
    await openMenu(user, 'Omar Haddad', 'Suspend')
    await user.click(await screen.findByRole('button', { name: 'Suspend' }))
    await waitFor(() => expect(api.find('POST', '/team/members/u2/suspend')).toHaveLength(1))
    await openMenu(user, 'Tom Reyes', 'Reactivate')
    await waitFor(() => expect(api.find('POST', '/team/members/u4/reactivate')).toHaveLength(1))
  })

  it('removes a member after confirmation', async () => {
    const api = teamApi({ 'DELETE /team/members/u2': () => undefined })
    const user = userEvent.setup()
    renderAt('/team')
    await openMenu(user, 'Omar Haddad', 'Remove from team')
    await user.click(await screen.findByRole('button', { name: 'Remove' }))
    await waitFor(() => expect(api.find('DELETE', '/team/members/u2')).toHaveLength(1))
  })

  it('transfers the master role only with the password', async () => {
    let attempts = 0
    const api = teamApi({
      'POST /team/transfer-master': () => (++attempts === 1 ? problem(403, 'reauth_required') : undefined),
    })
    const user = userEvent.setup()
    renderAt('/team')
    await openMenu(user, 'Omar Haddad', 'Make client master')
    await user.click(await screen.findByRole('button', { name: 'Transfer' }))
    expect(await screen.findByText('Enter your password to confirm.')).toBeInTheDocument()
    expect(api.find('POST', '/team/transfer-master')).toHaveLength(0)
    await user.type(screen.getByLabelText('Your password'), 'wrong')
    await user.click(screen.getByRole('button', { name: 'Transfer' }))
    expect(await screen.findByText("That password didn't work.")).toBeInTheDocument()
    await user.clear(screen.getByLabelText('Your password'))
    await user.type(screen.getByLabelText('Your password'), 'right')
    await user.click(screen.getByRole('button', { name: 'Transfer' }))
    await waitFor(() => expect(api.find('POST', '/team/transfer-master')).toHaveLength(2))
    expect(api.find('POST', '/team/transfer-master')[1].body).toEqual({ target_user_id: 'u2', password: 'right' })
  })
})

describe('team without email', () => {
  it('explains that invitations need the company and hides Invite member', async () => {
    mockApi({
      ...sessionHandler({ features: { sharing_enabled: true, protocols_available: [], email_configured: false } }),
      'GET /team/members': () => ({ items: members, next_cursor: null }),
      'GET /team/projects': () => projects,
    })
    renderAt('/team')
    expect(await screen.findByText(/Email isn't set up, so you can't invite people yourself/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Invite member' })).toBeNull()
  })
})
