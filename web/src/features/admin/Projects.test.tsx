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

  it('shows who created a project when a client did', async () => {
    mockApi(manager(), {
      'GET /admin/projects': { body: { items: [project({ created_by: { id: 'u1', display_name: 'Dana Reyes' }, created_by_client: { id: 'c1', name: 'Northwind Builders' } })] } },
    })
    renderAt('/admin/projects')
    expect(await screen.findByText('Created by Dana Reyes, Northwind Builders')).toBeInTheDocument()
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
    const calls = mockApi(staffSession(['projects.view_all', 'projects.manage', 'clients.view']), {
      'GET /admin/projects': { body: { items: [] } },
      'GET /admin/clients': { body: { items: [{ id: 'c1', name: 'Harbor Health Group' }], next_cursor: null } },
      'POST /admin/projects': { status: 201, body: project({ name: 'New Site' }) },
    })
    const user = userEvent.setup()
    renderAt('/admin/projects')
    await user.click(await screen.findByRole('button', { name: 'New project' }))
    const dlg = await screen.findByRole('dialog', { name: 'New project', hidden: true })
    await user.type(within(dlg).getByLabelText('Project name'), 'New Site')
    await user.type(within(dlg).getByLabelText('Project code'), 'NS-1')
    // A client is required: the button stays disabled until one is chosen.
    expect(within(dlg).getByRole('button', { name: 'Create project' })).toBeDisabled()
    await within(dlg).findByRole('option', { name: 'Harbor Health Group' })
    await user.selectOptions(within(dlg).getByLabelText('Client'), 'c1')
    await user.click(within(dlg).getByRole('button', { name: 'Create project' }))
    await waitFor(() => expect(calls.find((c) => c.method === 'POST' && c.path === '/admin/projects')).toBeTruthy())
    const post = calls.find((c) => c.method === 'POST')!
    expect(post.body).toMatchObject({ name: 'New Site', code: 'NS-1', primary_client_id: 'c1', sharing_enabled: true })
    expect(await screen.findByText('New Site was created.')).toBeInTheDocument()
  })

  it('asks for a client first when there are none', async () => {
    mockApi(staffSession(['projects.view_all', 'projects.manage', 'clients.view']), {
      'GET /admin/projects': { body: { items: [] } },
      'GET /admin/clients': { body: { items: [], next_cursor: null } },
    })
    const user = userEvent.setup()
    renderAt('/admin/projects')
    await user.click(await screen.findByRole('button', { name: 'New project' }))
    const dlg = await screen.findByRole('dialog', { name: 'New project', hidden: true })
    expect(await within(dlg).findByText(/Every project belongs to a client/)).toBeInTheDocument()
    expect(within(dlg).getByRole('link', { name: 'Add a client' })).toHaveAttribute('href', '/admin/clients')
    await user.type(within(dlg).getByLabelText('Project name'), 'New Site')
    await user.type(within(dlg).getByLabelText('Project code'), 'NS-1')
    expect(within(dlg).getByRole('button', { name: 'Create project' })).toBeDisabled()
  })

  it('shows what to fix instead of the bare status on a validation error', async () => {
    mockApi(staffSession(['projects.view_all', 'projects.manage', 'clients.view']), {
      'GET /admin/projects': { body: { items: [] } },
      'GET /admin/clients': { body: { items: [{ id: 'c1', name: 'Harbor Health Group', code: 'HHG', status: 'active' }], next_cursor: null } },
      'POST /admin/projects': {
        status: 400,
        body: { type: 'about:blank', title: 'Bad Request', status: 400, detail: 'Bad Request', code: 'validation_failed', errors: [{ field: 'code', code: 'taken', message: 'That project code is already in use' }] },
      },
    })
    const user = userEvent.setup()
    renderAt('/admin/projects')
    await user.click(await screen.findByRole('button', { name: 'New project' }))
    const dlg = await screen.findByRole('dialog', { name: 'New project', hidden: true })
    await user.type(within(dlg).getByLabelText('Project name'), 'New Site')
    await user.type(within(dlg).getByLabelText('Project code'), 'NS-1')
    await within(dlg).findByRole('option', { name: 'Harbor Health Group' })
    await user.selectOptions(within(dlg).getByLabelText('Client'), 'c1')
    await user.click(within(dlg).getByRole('button', { name: 'Create project' }))
    expect((await within(dlg).findAllByText('That project code is already in use')).length).toBeGreaterThan(0)
    expect(within(dlg).queryByText('Bad Request')).toBeNull()
  })

  it('explains and blocks creating a project without permission to view clients', async () => {
    mockApi(staffSession(['projects.view_all', 'projects.manage']), { 'GET /admin/projects': { body: { items: [] } } })
    const user = userEvent.setup()
    renderAt('/admin/projects')
    await user.click(await screen.findByRole('button', { name: 'New project' }))
    const dlg = await screen.findByRole('dialog', { name: 'New project', hidden: true })
    await user.type(within(dlg).getByLabelText('Project name'), 'New Site')
    await user.type(within(dlg).getByLabelText('Project code'), 'NS-1')
    expect(within(dlg).getByText(/You need permission to view clients to create a project/)).toBeInTheDocument()
    expect(within(dlg).getByRole('button', { name: 'Create project' })).toBeDisabled()
  })

  it('offers every client when there are more than one page of them', async () => {
    const calls = mockApi(staffSession(['projects.view_all', 'projects.manage', 'clients.view']), {
      'GET /admin/projects': { body: { items: [] } },
      'GET /admin/clients': (c) =>
        c.query.get('cursor')
          ? { body: { items: [{ id: 'c2', name: 'Second Page Co', code: 'SP', status: 'active' }], next_cursor: null } }
          : { body: { items: [{ id: 'c1', name: 'First Page Co', code: 'FP', status: 'active' }], next_cursor: 'abc' } },
    })
    const user = userEvent.setup()
    renderAt('/admin/projects')
    await user.click(await screen.findByRole('button', { name: 'New project' }))
    const dlg = await screen.findByRole('dialog', { name: 'New project', hidden: true })
    expect(await within(dlg).findByRole('option', { name: 'Second Page Co' })).toBeInTheDocument()
    expect(within(dlg).getByRole('option', { name: 'First Page Co' })).toBeInTheDocument()
    expect(calls.filter((c) => c.path === '/admin/clients')).toHaveLength(2)
  })

  it('gives staff without projects.view_all the not-found page', async () => {
    mockApi(staffSession(['clients.view']), {})
    renderAt('/admin/projects')
    expect(await screen.findByText("This page isn't available")).toBeInTheDocument()
  })
})

describe('new project quota', () => {
  it('rejects 0 GB with a plain message instead of calling the server', async () => {
    mockApi(staffSession(['projects.view_all', 'projects.manage', 'clients.view']), {
      'GET /admin/projects': { body: { items: [] } },
      'GET /admin/clients': { body: { items: [{ id: 'c1', name: 'Harbor Health Group' }], next_cursor: null } },
    })
    const user = userEvent.setup()
    renderAt('/admin/projects')
    await user.click(await screen.findByRole('button', { name: 'New project' }))
    const dlg = await screen.findByRole('dialog', { name: 'New project', hidden: true })
    await user.type(within(dlg).getByLabelText('Project name'), 'X')
    await user.type(within(dlg).getByLabelText('Project code'), 'X-1')
    await within(dlg).findByRole('option', { name: 'Harbor Health Group' })
    await user.selectOptions(within(dlg).getByLabelText('Client'), 'c1')
    await user.type(within(dlg).getByLabelText('Storage quota in GB'), '0')
    expect(within(dlg).getByText(/greater than 0 GB/)).toBeInTheDocument()
    expect(within(dlg).getByRole('button', { name: 'Create project' })).toBeDisabled()
  })
})
