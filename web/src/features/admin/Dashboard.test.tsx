// SPDX-License-Identifier: AGPL-3.0-only

import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { adminSession, mockApi, problem, renderAt, staffSession } from '../../test/helpers'

const dash = {
  generated_at: '2026-12-06T10:00:00Z',
  services: [{ name: 'Web', state: 'ok' }, { name: 'SFTP', state: 'ok' }],
  audit: { state: 'verified', unsealed_count: 0, last_checkpoint: { chain_seq: 4812, signed_at: new Date().toISOString() } },
  storage: { total_bytes: 4_000_000_000_000, used_bytes: 1_820_000_000_000, free_bytes: 2_180_000_000_000 },
  sessions: { total: 12, by_channel: { web: 7, sftp: 3, webdav: 2 } },
  transfers_today: { files: 318, bytes: 41_600_000_000 },
  attention: [{ id: 'a1', kind: 'quota_high', severity: 'warning', title: 'Storage quota at 92%', occurred_at: '2026-12-06T09:00:00Z' }],
  storage_by_project: [{ project: { id: 'p1', name: 'Ridgeway Gymnasium' }, bytes: 538_000_000_000, percent_of_total: 28.8, quota_percent: 92 }],
  recent_activity: [],
  insecure_transport: false,
}
const live = {
  total: 1,
  items: [{ id: 's1', user: { id: 'u1', display_name: 'Dana Whitfield', kind: 'client', organisation: 'Harbor Health Group' }, channel: 'web', ip: '203.0.113.18', started_at: '2026-12-06T09:14:00Z', current_activity: 'Downloading A-101.pdf' }],
}

afterEach(() => vi.unstubAllGlobals())

describe('admin dashboard', () => {
  it('shows health, audit, sessions, storage and attention', async () => {
    mockApi(adminSession(), { 'GET /admin/dashboard': { body: dash }, 'GET /admin/sessions': { body: live } })
    renderAt('/admin')
    expect(await screen.findByText('All running')).toBeInTheDocument()
    expect(screen.getByText('Verified')).toBeInTheDocument()
    expect(screen.getByText('Dana Whitfield')).toBeInTheDocument()
    expect(screen.getByText('Storage quota at 92%')).toBeInTheDocument()
    expect(screen.getByText('Ridgeway Gymnasium')).toBeInTheDocument()
    // The header totals all project storage (538 GB is 28.8% of it), not the disk.
    expect(screen.getByText('1.87 TB total')).toBeInTheDocument()
    expect(screen.getByText('7 Web · 3 SFTP · 2 WebDAV')).toBeInTheDocument()
  })

  it('ends a live session after confirmation', async () => {
    const calls = mockApi(adminSession(), {
      'GET /admin/dashboard': { body: dash },
      'GET /admin/sessions': { body: live },
      'DELETE /admin/sessions/s1': { status: 204 },
    })
    renderAt('/admin')
    await userEvent.click(await screen.findByRole('button', { name: 'End session' }))
    const dialog = await screen.findByRole('dialog')
    await userEvent.click(within(dialog).getByRole('button', { name: 'End session' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'DELETE' && c.path === '/admin/sessions/s1')).toBe(true))
  })

  it('shows empty live sessions and an error with retry for the summary', async () => {
    mockApi(adminSession(), { 'GET /admin/dashboard': problem(500, 'internal'), 'GET /admin/sessions': { body: { total: 0, items: [] } } })
    renderAt('/admin')
    expect(await screen.findByText('Nobody is signed in')).toBeInTheDocument()
    expect(await screen.findByRole('button', { name: 'Try again' }, { timeout: 4000 })).toBeInTheDocument()
  })

  it('shows not available yet when the dashboard operation is missing', async () => {
    mockApi(staffSession(['clients.view']), {})
    renderAt('/admin')
    expect(await screen.findByText('The dashboard is not available yet.')).toBeInTheDocument()
    expect(screen.getByText('Not available to your role')).toBeInTheDocument()
  })

  it('gives a client user the not-found page', async () => {
    mockApi(staffSession([]), {})
    renderAt('/admin')
    expect(await screen.findByText("This page isn't available")).toBeInTheDocument()
  })
})

describe('dashboard email status', () => {
  it('shows email as not set up with a link to email settings', async () => {
    mockApi(adminSession(), {
      'GET /admin/dashboard': { body: { ...dash, services: [...dash.services, { name: 'smtp', state: 'disabled', detail: "Email isn't set up" }] } },
      'GET /admin/sessions': { body: live },
    })
    renderAt('/admin')
    expect(await screen.findByText("Email isn't set up")).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Set up email' })).toHaveAttribute('href', '/admin/settings/email')
  })
})
