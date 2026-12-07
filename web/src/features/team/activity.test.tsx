// SPDX-License-Identifier: AGPL-3.0-only

import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { mockApi, problem, renderAt, sessionHandler } from '../auth/testkit'

afterEach(() => vi.unstubAllGlobals())

const now = new Date()
const iso = (h: number) => new Date(now.getTime() - h * 3_600_000).toISOString()
const item = (id: string, over: object = {}) => ({
  id,
  occurred_at: iso(0.1),
  event_type: 'file.downloaded',
  action: 'downloaded',
  actor: { user_id: 'u2', display_name: 'Omar Haddad' },
  object: { name: 'A-101 Ground Floor Plan.pdf' },
  project: { id: 'p1', name: 'Riverside Clinic Expansion' },
  location: '02 Drawings',
  channel: 'web',
  outcome: 'success',
  ...over,
})
const members = { items: [{ id: 'u2', display_name: 'Omar Haddad', username: 'omar', kind: 'client', status: 'active', allowed_protocols: [], created_at: '2026-01-01T00:00:00Z' }], next_cursor: null }

function activityApi(over: Record<string, Parameters<typeof mockApi>[0][string]> = {}) {
  return mockApi({
    ...sessionHandler(),
    'GET /activity': () => ({ items: [item('a1'), item('a2', { actor: { display_name: 'Dana Whitfield' }, action: 'uploaded', object: { name: 'Plans.zip' }, channel: 'sftp' })], next_cursor: null }),
    'GET /team/members': () => members,
    'GET /team/projects': () => ({ items: [{ project: { id: 'p1', name: 'Riverside Clinic Expansion' }, ceiling_profile: 'full', ceiling_permissions: [] }] }),
    ...over,
  })
}

describe('activity page', () => {
  it('groups events by day', async () => {
    activityApi()
    renderAt('/activity')
    expect(await screen.findByRole('heading', { name: 'Today' })).toBeInTheDocument()
    expect(screen.getByText('A-101 Ground Floor Plan.pdf')).toBeInTheDocument()
    expect(screen.getByText('SFTP')).toBeInTheDocument()
    expect(screen.getByText('What your team did in Harbor Mechanical projects')).toBeInTheDocument()
  })

  it('members see their own activity and no person filter', async () => {
    activityApi({ ...sessionHandler({ client_capabilities: [], user: { client_role: 'member' } }) })
    renderAt('/activity')
    expect(await screen.findByText('A-101 Ground Floor Plan.pdf')).toBeInTheDocument()
    expect(screen.getByText('What you did in your projects')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /Person/ })).not.toBeInTheDocument()
  })

  it('sends filters to the API', async () => {
    const api = activityApi()
    const user = userEvent.setup()
    renderAt('/activity')
    await screen.findByText('A-101 Ground Floor Plan.pdf')
    await user.click(screen.getByRole('button', { name: /Action/ }))
    await user.click(await screen.findByRole('menuitem', { name: 'Sharing' }))
    await waitFor(() => expect(api.find('GET', '/activity').some((c) => c.query.get('category') === 'share')).toBe(true))
    await user.click(screen.getByRole('button', { name: /Person/ }))
    await user.click(await screen.findByRole('menuitem', { name: 'Omar Haddad' }))
    await waitFor(() => expect(api.find('GET', '/activity').some((c) => c.query.get('user_id') === 'u2' && c.query.get('category') === 'share')).toBe(true))
  })

  it('loads more with the cursor', async () => {
    const api = activityApi({
      'GET /activity': (r) => (new URL(r.url).searchParams.get('cursor') === 'c2' ? { items: [item('a3', { object: { name: 'Older file.pdf' } })], next_cursor: null } : { items: [item('a1')], next_cursor: 'c2' }),
    })
    const user = userEvent.setup()
    renderAt('/activity')
    await user.click(await screen.findByRole('button', { name: 'Load more' }))
    expect(await screen.findByText('Older file.pdf')).toBeInTheDocument()
    expect(api.find('GET', '/activity').map((c) => c.query.get('cursor'))).toEqual([null, 'c2'])
    expect(screen.queryByRole('button', { name: 'Load more' })).not.toBeInTheDocument()
  })

  it('shows empty and error states', async () => {
    activityApi({ 'GET /activity': () => ({ items: [], next_cursor: null }) })
    renderAt('/activity')
    expect(await screen.findByText('No activity yet')).toBeInTheDocument()
  })

  it('shows an error with retry', async () => {
    activityApi({ 'GET /activity': () => problem(500, 'internal') })
    renderAt('/activity')
    expect(await screen.findByRole('button', { name: 'Try again' }, { timeout: 5000 })).toBeInTheDocument()
  })
})
