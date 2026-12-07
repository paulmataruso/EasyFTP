// SPDX-License-Identifier: AGPL-3.0-only

import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mockApi, problem, renderAt, staffSession } from '../../test/helpers'
import { fakeSession } from '../../test/session'

const list = { 'GET /projects': { body: { items: [], next_cursor: null } }, 'GET /recent': { body: { items: [], next_cursor: null } } }

afterEach(() => vi.unstubAllGlobals())

describe('client new project', () => {
  it('creates a project from the sidebar and opens its files', async () => {
    const calls = mockApi(fakeSession(), {
      ...list,
      'POST /team/projects': { status: 201, body: { id: 'p9', code: 'HM-001', name: 'Depot Fit-out' } },
    })
    const user = userEvent.setup()
    renderAt('/')
    await user.click((await screen.findAllByRole('button', { name: 'New project' }))[0])
    const dlg = await screen.findByRole('dialog', { name: 'New project', hidden: true })
    expect(within(dlg).getByText('Leave empty and we will fill it in for you.')).toBeInTheDocument()
    const create = within(dlg).getByRole('button', { name: 'Create project' })
    expect(create).toBeDisabled()
    await user.type(within(dlg).getByLabelText('Project name'), '  Depot Fit-out ')
    await user.type(within(dlg).getByLabelText('Description'), 'Level 2')
    await user.type(within(dlg).getByLabelText('Site address'), '4 Quay Rd')
    await user.click(create)
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path === '/team/projects')).toBe(true))
    const post = calls.find((c) => c.method === 'POST')!
    expect(post.body).toEqual({ name: 'Depot Fit-out', description: 'Level 2', site_address: '4 Quay Rd' })
    await waitFor(() => expect(calls.some((c) => c.method === 'GET' && c.path.includes('/p9'))).toBe(true))
  })

  it('shows the server reason for a taken code', async () => {
    mockApi(fakeSession(), { ...list, 'POST /team/projects': problem(409, 'code_taken', 'That code is already used.') })
    const user = userEvent.setup()
    renderAt('/')
    await user.click((await screen.findAllByRole('button', { name: 'New project' }))[0])
    const dlg = await screen.findByRole('dialog', { name: 'New project', hidden: true })
    await user.type(within(dlg).getByLabelText('Project name'), 'X')
    await user.type(within(dlg).getByLabelText('Project code (optional)'), 'DUP')
    await user.click(within(dlg).getByRole('button', { name: 'Create project' }))
    expect(await within(dlg).findByText('That code is already used.')).toBeInTheDocument()
  })

  it('hides the action from members and when the company turned it off', async () => {
    const off = fakeSession()
    off.features.can_create_projects = false
    mockApi(off, list)
    renderAt('/')
    await screen.findByRole('heading', { name: 'Home' })
    await screen.findAllByText('No projects yet')
    expect(screen.queryByRole('button', { name: 'New project' })).not.toBeInTheDocument()
  })

  it('hides the action from company staff', async () => {
    mockApi(staffSession(['projects.view_all']), list)
    renderAt('/')
    await screen.findByRole('heading', { name: 'Home' })
    expect(screen.queryByRole('button', { name: 'New project' })).not.toBeInTheDocument()
  })
})
