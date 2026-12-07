// SPDX-License-Identifier: AGPL-3.0-only

import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { fakeSession } from '../../test/session'
import { mockApi, problem, renderAt, staffSession } from '../../test/helpers'
import { breakable } from './format'

const ev = (over = {}) => ({
  id: 'e1',
  occurred_at: '2026-12-04T15:14:08Z',
  recorded_at: '2026-12-04T15:14:09Z',
  event_type: 'file.upload.completed',
  category: 'file',
  outcome: 'success',
  severity: 'info',
  actor: { type: 'user', display_name: 'Omar Haddad', client: { id: 'c1', name: 'Harbor Health Group' } },
  project: { id: 'p1', name: 'Riverside Clinic Expansion' },
  object: { path: '/04 Submittals/RCX_Structural_Submittal_03.pdf' },
  source: 'sftp',
  channel: 'sftp',
  source_ip: '203.0.113.58',
  chain_seq: 1284907,
  ...over,
})
const detail = {
  ...ev(),
  session_ref: 'ses_8f3a1c52d0',
  transfer_id: '0193f8a2-7c1e-7b3d-9a40-5e2f6c8d1b94',
  metadata: { size_bytes: 24700000, sha256: 'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855' },
  integrity: { content_hash: '5d8e21c0a94b7f63e1d20c85b4a9f7183c6e0d2fa51b9e7440c3d8a2', chain_hash: 'c41b7e90d3a2586f0e7b19d4a8c53f62b90e1d7a4c8e25f301b6d9a0', sealed: true, chain_seq: 1284907, checkpoint_seq: 4812 },
}
const status = {
  state: 'verified',
  last_checkpoint: { chain_seq: 4812, signed_at: '2026-12-04T15:20:00Z' },
  next_checkpoint_at: '2026-12-04T15:25:00Z',
  last_verification_at: '2026-12-04T15:00:00Z',
  unsealed_count: 0,
  kill_switch: { active: false },
}
const session = () => staffSession(['audit.view', 'audit.verify', 'audit.export'])
const base = {
  'GET /admin/audit/status': { body: status },
  'GET /admin/audit/event-types': { body: { items: [{ event_type: 'file.upload.completed', category: 'file', default_severity: 'info', client_visible: true, description: 'File uploaded' }] } },
  'GET /admin/clients': { body: { items: [] } },
  'GET /admin/projects': { body: { items: [] } },
}
afterEach(() => vi.unstubAllGlobals())

describe('audit log', () => {
  it('shows events, integrity status and the detail panel', async () => {
    const user = userEvent.setup()
    mockApi(session(), { ...base, 'GET /admin/audit/events': { body: { items: [ev()], total_estimate: 1 } }, 'GET /admin/audit/events/e1': { body: detail } })
    renderAt('/admin/audit')
    expect(await screen.findByText('Omar Haddad', {}, { timeout: 4000 })).toBeInTheDocument()
    expect(await screen.findByText('Chain verified', {}, { timeout: 4000 })).toBeInTheDocument()
    expect(screen.getByText('Harbor Health Group')).toBeInTheDocument()
    await user.click(screen.getByText('Omar Haddad'))
    const panel = await screen.findByRole('complementary', { name: /Details for/ })
    expect(await within(panel).findByText('ses_8f3a1c52d0', {}, { timeout: 4000 })).toBeInTheDocument()
    await user.click(within(panel).getByRole('tab', { name: 'Integrity' }))
    expect(within(panel).getByText('4,812')).toBeInTheDocument()
  })

  it('breaks long paths after slashes and underscores', () => {
    const { container } = render(<div>{breakable('/a/b_c')}</div>)
    expect(container.querySelectorAll('wbr').length).toBe(3)
  })

  it('shows the empty state', async () => {
    mockApi(session(), { ...base, 'GET /admin/audit/events': { body: { items: [] } } })
    renderAt('/admin/audit')
    expect(await screen.findByText('No events match')).toBeInTheDocument()
  })

  it('shows an error and the audit_unavailable wording', async () => {
    mockApi(session(), { ...base, 'GET /admin/audit/events': problem(503, 'audit_unavailable') })
    renderAt('/admin/audit')
    expect(await screen.findByText(/temporarily unavailable/, {}, { timeout: 5000 })).toBeInTheDocument()
  })

  it('shows the kill switch', async () => {
    mockApi(session(), { ...base, 'GET /admin/audit/status': { body: { ...status, kill_switch: { active: true, since: '2026-12-04T10:00:00Z', reason: 'store unhealthy' } } }, 'GET /admin/audit/events': { body: { items: [] } } })
    renderAt('/admin/audit')
    expect(await screen.findByText(/kill switch is on/)).toBeInTheDocument()
  })

  it('verifies now and polls the run', async () => {
    const user = userEvent.setup()
    const calls = mockApi(session(), {
      ...base,
      'GET /admin/audit/events': { body: { items: [] } },
      'POST /admin/audit/verification-runs': { status: 202, body: { id: 'r1', started_at: '2026-12-04T15:30:00Z', result: 'running' } },
      'GET /admin/audit/verification-runs/r1': { body: { id: 'r1', started_at: '2026-12-04T15:30:00Z', result: 'ok' } },
    })
    renderAt('/admin/audit')
    await user.click(await screen.findByRole('button', { name: 'Verify now' }))
    await waitFor(() => expect(calls.find((c) => c.method === 'POST' && c.path === '/admin/audit/verification-runs')?.body).toEqual({ full: false }))
    expect(await screen.findByText('Audit chain verified')).toBeInTheDocument()
  })

  it('asks for the password when verification needs step-up, then retries', async () => {
    const user = userEvent.setup()
    let n = 0
    mockApi(session(), {
      ...base,
      'GET /admin/audit/events': { body: { items: [] } },
      'POST /admin/audit/verification-runs': () => (++n === 1 ? problem(403, 'reauth_required') : { status: 202, body: { id: 'r1', started_at: '2026-12-04T15:30:00Z', result: 'running' } }),
      'POST /auth/reauth': { body: session() },
      'GET /admin/audit/verification-runs/r1': { body: { id: 'r1', started_at: '2026-12-04T15:30:00Z', result: 'ok' } },
    })
    renderAt('/admin/audit')
    await user.click(await screen.findByRole('button', { name: 'Verify now' }))
    const dialog = await screen.findByRole('dialog', { name: 'Confirm it is you' })
    await user.type(within(dialog).getByLabelText('Password'), 'pw')
    await user.click(within(dialog).getByRole('button', { name: 'Continue' }))
    expect(await screen.findByText('Audit chain verified')).toBeInTheDocument()
    expect(n).toBe(2)
  })

  it('exports the current filter and downloads the file', async () => {
    const user = userEvent.setup()
    URL.createObjectURL = vi.fn(() => 'blob:x')
    URL.revokeObjectURL = vi.fn()
    const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => undefined)
    const calls = mockApi(session(), { ...base, 'GET /admin/audit/events': { body: { items: [] } }, 'POST /admin/audit/export': { body: { ok: true } } })
    renderAt('/admin/audit')
    await user.click(await screen.findByRole('button', { name: /Export/ }))
    await user.click(await screen.findByRole('menuitem', { name: 'CSV' }))
    await waitFor(() => expect(click).toHaveBeenCalled())
    const body = calls.find((c) => c.path === '/admin/audit/export')?.body as { format: string; filter: { from?: string } }
    expect(body.format).toBe('csv')
    expect(body.filter.from).toBeTruthy()
    click.mockRestore()
  })

  it('hides verify and export without the capability', async () => {
    mockApi(staffSession(['audit.view']), { ...base, 'GET /admin/audit/events': { body: { items: [] } } })
    renderAt('/admin/audit')
    await screen.findByText('No events match')
    expect(screen.queryByRole('button', { name: 'Verify now' })).toBeNull()
    expect(screen.queryByRole('button', { name: /Export/ })).toBeNull()
  })

  it('is not found without audit.view', async () => {
    mockApi(fakeSession(), {})
    renderAt('/admin/audit')
    expect(await screen.findByText("This page isn't available")).toBeInTheDocument()
  })
})

describe('audit bundle export', { timeout: 15000 }, () => {
  it('is available with only a date range and unavailable once another filter is set', async () => {
    const user = userEvent.setup()
    mockApi(session(), { ...base, 'GET /admin/audit/events': { body: { items: [] } } })
    renderAt('/admin/audit')
    await user.click(await screen.findByRole('button', { name: /Export/ }))
    expect(await screen.findByRole('menuitem', { name: 'Verifiable bundle (.zip)' })).not.toHaveAttribute('aria-disabled', 'true')
    await user.keyboard('{Escape}')
    await user.type(screen.getByLabelText('Search audit log'), 'drawings')
    await waitFor(() => expect(screen.getByRole('button', { name: /Export/ })).toBeInTheDocument())
    await new Promise((r) => setTimeout(r, 700)) // the search box applies after a short pause
    await user.click(screen.getByRole('button', { name: /Export/ }))
    expect(await screen.findByRole('menuitem', { name: 'Verifiable bundle (.zip)' })).toHaveAttribute('aria-disabled', 'true')
    expect(screen.getByText(/A bundle always covers the whole date range/)).toBeInTheDocument()
  })
})

describe('audit log wording and filters', () => {
  it('does not ask for clients or projects when the user may not list them', async () => {
    const calls = mockApi(session(), { ...base, 'GET /admin/audit/events': { body: { items: [ev()], total_estimate: 1 } } })
    renderAt('/admin/audit')
    await screen.findByText('Omar Haddad', {}, { timeout: 4000 })
    expect(calls.some((c) => c.path === '/admin/clients' || c.path === '/admin/projects')).toBe(false)
    expect(screen.queryByRole('button', { name: /^Client/ })).toBeNull()
  })

  it('still loads the client and project filters when the user may', async () => {
    const calls = mockApi(staffSession(['audit.view', 'clients.view', 'projects.view_all']), { ...base, 'GET /admin/audit/events': { body: { items: [ev()], total_estimate: 1 } } })
    renderAt('/admin/audit')
    await screen.findByText('Omar Haddad', {}, { timeout: 4000 })
    await waitFor(() => expect(calls.some((c) => c.path === '/admin/clients')).toBe(true))
    expect(calls.some((c) => c.path === '/admin/projects')).toBe(true)
  })

  it('shows share visitors as "Share link visitor" and does not repeat the event as the target', async () => {
    const row = ev({ actor: { type: 'share_link', username: 'share:0190a000-0000-7000-8000-00000000abcd' }, object: undefined, summary: 'file.upload.completed', source_ip: '203.0.113.9' })
    mockApi(session(), { ...base, 'GET /admin/audit/events': { body: { items: [row], total_estimate: 1 } } })
    renderAt('/admin/audit')
    expect(await screen.findByText('Share link visitor', {}, { timeout: 4000 })).toBeInTheDocument()
    expect(screen.queryByText(/share:0190/)).toBeNull()
    // The event column shows the friendly label; the target column must not repeat the raw event name.
    expect(screen.queryAllByText('file.upload.completed')).toHaveLength(0)
  })
})

describe('audit share visitor label', () => {
  it('keeps the server label when it names the link', async () => {
    const row = ev({ actor: { type: 'share_link', display_name: 'Share link visitor (Steel drawings)', username: 'share:0190a000-0000-7000-8000-00000000abcd' }, object: undefined })
    mockApi(session(), { ...base, 'GET /admin/audit/events': { body: { items: [row], total_estimate: 1 } } })
    renderAt('/admin/audit')
    expect(await screen.findByText('Share link visitor (Steel drawings)', {}, { timeout: 4000 })).toBeInTheDocument()
  })
})
