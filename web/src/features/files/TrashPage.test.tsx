// SPDX-License-Identifier: AGPL-3.0-only

import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { fakeSession } from '../../test/session'
import { mockApi, problem, renderAt, P1 } from '../../test/helpers'

const item = (id: string, name: string) => ({
  id,
  project: { id: P1, name: 'Riverside Clinic Expansion' },
  name,
  original_path: `/02 Drawings/${name}`,
  kind: 'file',
  size_bytes: 1_000_000,
  deleted_at: '2026-12-03T10:00:00Z',
  deleted_by: { id: 'u1', display_name: 'Dana Whitfield' },
  purge_after: '2027-01-02T10:00:00Z',
  can_restore: true,
})

afterEach(() => vi.unstubAllGlobals())

describe('trash', () => {
  it('lists items and restores the selection', async () => {
    const calls = mockApi(fakeSession(), {
      'GET /trash': { body: { items: [item('t1', 'Old.xlsx'), item('t2', 'Draft.pdf')], next_cursor: null } },
      'POST /trash/restore': { body: { correlation_id: 'c', results: [{ id: 't1', status: 'ok' }] } },
    })
    renderAt('/trash')
    await userEvent.click(await screen.findByLabelText('Select Old.xlsx'))
    await userEvent.click(within(screen.getByRole('toolbar', { name: 'Selection' })).getByRole('button', { name: 'Restore' }))
    await waitFor(() => expect(calls.find((c) => c.path === '/trash/restore')?.body).toEqual({ item_ids: ['t1'], conflict: 'fail' }))
    expect(await screen.findByText('Restored 1 item.')).toBeInTheDocument()
  })

  it('explains a missing original folder', async () => {
    mockApi(fakeSession(), {
      'GET /trash': { body: { items: [item('t1', 'Old.xlsx')], next_cursor: null } },
      'POST /trash/restore': problem(409, 'restore_parent_missing'),
    })
    renderAt('/trash')
    await userEvent.click(await screen.findByLabelText('Select Old.xlsx'))
    await userEvent.click(screen.getByRole('button', { name: 'Restore' }))
    expect(await screen.findByText('The original folder no longer exists.')).toBeInTheDocument()
  })

  it('offers permanent delete only with files.access_all', async () => {
    mockApi(fakeSession({ user: { kind: 'staff' }, capabilities: ['files.access_all'] }), {
      'GET /trash': { body: { items: [item('t1', 'Old.xlsx')], next_cursor: null } },
    })
    renderAt('/trash')
    await userEvent.click(await screen.findByLabelText('Select Old.xlsx'))
    expect(screen.getByRole('button', { name: 'Delete permanently' })).toBeInTheDocument()
  })

  it('hides permanent delete for other users', async () => {
    mockApi(fakeSession(), { 'GET /trash': { body: { items: [item('t1', 'Old.xlsx')], next_cursor: null } } })
    renderAt('/trash')
    await userEvent.click(await screen.findByLabelText('Select Old.xlsx'))
    expect(screen.queryByRole('button', { name: 'Delete permanently' })).toBeNull()
  })

  it('shows the empty state', async () => {
    mockApi(fakeSession(), { 'GET /trash': { body: { items: [], next_cursor: null } } })
    renderAt('/trash')
    expect(await screen.findByText('Trash is empty')).toBeInTheDocument()
  })
})
