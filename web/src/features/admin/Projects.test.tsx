// SPDX-License-Identifier: AGPL-3.0-only

import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mockApi, problem, renderAt, staffSession } from '../../test/helpers'

const project = (over = {}) => ({
  id: 'p1',
  code: 'RCX',
  name: 'Riverside Clinic Expansion',
  status: 'active',
  archived_mode: 'read_only',
  primary_client: { id: 'c1', name: 'Harbor Health Group' },
  sharing_enabled: true,
  usage: { live_bytes: 3.2e9, live_files: 1284, trash_bytes: 0, versions_bytes: 0, total_bytes: 3.2e9 },
  access: [{ principal_type: 'client', principal_id: 'c1', name: 'Harbor Health Group' }],
  last_activity_at: null,
  created_at: '2026-10-01T00:00:00Z',
  ...over,
})
const manager = () => staffSession(['projects.view_all', 'projects.manage'])

afterEach(() => vi.unstubAllGlobals())

describe('admin projects', () => {
  it('lists projects', async () => {
    mockApi(manager(), { 'GET /admin/projects': { body: { items: [project()] } } })
    renderAt('/admin/projects')
    expect(await screen.findByText('Riverside Clinic Expansion')).toBeInTheDocument()
    expect(screen.getAllByText('Harbor Health Group').length).toBeGreaterThan(1)
    expect(screen.getByText('3.20 GB')).toBeInTheDocument()
  })

  it('shows the empty state', async () => {
    mockApi(manager(), { 'GET /admin/projects': { body: { items: [] } } })
    renderAt('/admin/projects')
    expect(await screen.findByText('No projects yet')).toBeInTheDocument()
  })

  it('shows an error with retry', async () => {
    mockApi(manager(), { 'GET /admin/projects': problem(500, 'internal', 'The server failed.') })
    renderAt('/admin/projects')
    expect(await screen.findByText('The server failed.', {}, { timeout: 5000 })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Try again' })).toBeInTheDocument()
  })

  it('creates a project', async () => {
    const calls = mockApi(manager(), {
      'GET /admin/projects': { body: { items: [] } },
      'POST /admin/projects': { status: 201, body: project({ name: 'New Site' }) },
    })
    const user = userEvent.setup()
    renderAt('/admin/projects')
    await user.click(await screen.findByRole('button', { name: 'New project' }))
    const dlg = await screen.findByRole('dialog', { name: 'New project', hidden: true })
    await user.type(within(dlg).getByLabelText('Project name'), 'New Site')
    await user.type(within(dlg).getByLabelText('Project code'), 'NS-1')
    await user.click(within(dlg).getByRole('button', { name: 'Create project' }))
    await waitFor(() => expect(calls.find((c) => c.method === 'POST' && c.path === '/admin/projects')).toBeTruthy())
    const post = calls.find((c) => c.method === 'POST')!
    expect(post.body).toMatchObject({ name: 'New Site', code: 'NS-1', sharing_enabled: true })
    expect(await screen.findByText('New Site was created.')).toBeInTheDocument()
  })

  it('gives staff without projects.view_all the not-found page', async () => {
    mockApi(staffSession(['clients.view']), {})
    renderAt('/admin/projects')
    expect(await screen.findByText("This page isn't available")).toBeInTheDocument()
  })
})
