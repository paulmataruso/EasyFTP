// SPDX-License-Identifier: AGPL-3.0-only

import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { fakeSession } from '../../test/session'
import { mockApi, node, listing, project, problem, renderAt, P1 } from '../../test/helpers'

const base = `/p/${P1}/files`
const folder = node({ name: 'Markups', kind: 'dir', path: '/Markups', size_bytes: null, mime_type: null, preview_kind: 'none', child_count: 2 })
const a101 = node({ id: 'n-a101', name: 'A-101 Ground Floor Plan.pdf', version_count: 3 })
const a102 = node({ id: 'n-a102', name: 'A-102 Level 2 Floor Plan.pdf', path: '/A-102 Level 2 Floor Plan.pdf' })

function api(extra: Parameters<typeof mockApi>[1] = {}, items: unknown[] = [folder, a101, a102]) {
  return mockApi(fakeSession(), {
    [`GET /projects/${P1}`]: { body: project() },
    'GET /projects': { body: { items: [project()], next_cursor: null } },
    [`GET /projects/${P1}/nodes`]: { body: listing(items) },
    'GET /uploads/config': { body: { tus_endpoint: '/uploads/', chunk_size_bytes: 33554432, max_concurrent_uploads: 3, metadata_keys: [] } },
    ...extra,
  })
}

afterEach(() => vi.unstubAllGlobals())

describe('file list', () => {
  it('lists folders and files with version tag, size and footer totals', async () => {
    api()
    renderAt(base + '/')
    const table = await screen.findByRole('grid', { name: 'Contents of Riverside Clinic Expansion' })
    expect(within(table).getByText('Markups')).toBeInTheDocument()
    expect(within(table).getByText('A-101 Ground Floor Plan.pdf')).toBeInTheDocument()
    expect(within(table).getByText('v3')).toBeInTheDocument()
    expect(screen.getByText('1 folder, 2 files')).toBeInTheDocument()
  })

  it('shows the empty state', async () => {
    api({}, [])
    renderAt(base + '/')
    expect(await screen.findByText('This folder is empty')).toBeInTheDocument()
  })

  it('shows an error with retry', async () => {
    api({ [`GET /projects/${P1}/nodes`]: problem(500, 'internal', 'Boom') })
    renderAt(base + '/')
    expect(await screen.findByRole('button', { name: 'Retry' }, { timeout: 5000 })).toBeInTheDocument()
  })

  it('shows not found for a folder the user cannot see', async () => {
    api({ [`GET /projects/${P1}/nodes/by-path`]: problem(404, 'not_found') })
    renderAt(base + '/Nope')
    expect(await screen.findByText(/isn't available/)).toBeInTheDocument()
  })

  it('renders the grid view', async () => {
    api()
    renderAt(base + '/?view=grid')
    expect(await screen.findByRole('group', { name: 'Contents of Riverside Clinic Expansion' })).toBeInTheDocument()
  })

  it('hides actions the permissions do not allow', async () => {
    const ro = node({ name: 'Spec.pdf', permissions: ['list', 'download'] })
    api({}, [ro])
    renderAt(base + '/')
    await userEvent.click(await screen.findByLabelText('Select Spec.pdf'))
    const bar = await screen.findByRole('toolbar', { name: 'Selection' })
    expect(within(bar).getByRole('button', { name: 'Download' })).toBeInTheDocument()
    expect(within(bar).queryByRole('button', { name: 'Delete' })).toBeNull()
    expect(within(bar).queryByRole('button', { name: 'Rename' })).toBeNull()
  })
})

describe('selection and bulk delete', () => {
  it('deletes the selected items through /node-operations/delete', async () => {
    const calls = api({
      'POST /node-operations/delete': { body: { correlation_id: 'c1', results: [{ id: a101.id, status: 'ok' }, { id: a102.id, status: 'ok' }] } },
    })
    renderAt(base + '/')
    await userEvent.click(await screen.findByLabelText('Select A-101 Ground Floor Plan.pdf'))
    await userEvent.click(screen.getByLabelText('Select A-102 Level 2 Floor Plan.pdf'))
    expect(screen.getByText('2 selected')).toBeInTheDocument()
    await userEvent.click(within(screen.getByRole('toolbar', { name: 'Selection' })).getByRole('button', { name: 'Delete' }))
    expect(await screen.findByText('Delete 2 items?')).toBeInTheDocument()
    await userEvent.click(within(screen.getByText('Delete 2 items?').closest('dialog')!).getByRole('button', { name: 'Delete' }))
    await waitFor(() => expect(calls.some((c) => c.path === '/node-operations/delete')).toBe(true))
    const del = calls.find((c) => c.path === '/node-operations/delete')!
    expect(del.body).toEqual({ node_ids: [a101.id, a102.id] })
    expect(await screen.findByText('Moved 2 items to Trash.')).toBeInTheDocument()
  })

  it('polls the job when the server answers 202', async () => {
    let polls = 0
    const calls = api({
      'POST /node-operations/delete': { status: 202, body: { id: 'job1', kind: 'delete', state: 'running', progress: { items_done: 0, items_total: 1 }, created_at: '2026-12-04T00:00:00Z' } },
      'GET /jobs/job1': () => {
        polls++
        return { body: { id: 'job1', kind: 'delete', state: 'succeeded', progress: { items_done: 1, items_total: 1 }, created_at: '2026-12-04T00:00:00Z', result: { correlation_id: 'c', results: [{ id: a101.id, status: 'ok' }] } } }
      },
    })
    renderAt(base + '/')
    await userEvent.click(await screen.findByLabelText('Select A-101 Ground Floor Plan.pdf'))
    await userEvent.click(within(screen.getByRole('toolbar', { name: 'Selection' })).getByRole('button', { name: 'Delete' }))
    await userEvent.click(within((await screen.findByText(/^Delete .*\?$/)).closest('dialog')!).getByRole('button', { name: 'Delete' }))
    await waitFor(() => expect(polls).toBe(1), { timeout: 3000 })
    expect(calls.filter((c) => c.path === '/node-operations/delete')).toHaveLength(1)
  })
})

describe('rename', () => {
  it('renames a file from the row menu', async () => {
    const calls = api({ [`POST /nodes/${a102.id}/rename`]: { body: { ...a102, name: 'A-102 Rev B.pdf' } } })
    renderAt(base + '/')
    await userEvent.click(await screen.findByRole('button', { name: 'More actions for A-102 Level 2 Floor Plan.pdf' }))
    await userEvent.click(await screen.findByRole('menuitem', { name: /Rename/ }))
    const input = await screen.findByLabelText('Name')
    await userEvent.clear(input)
    await userEvent.type(input, 'A-102 Rev B.pdf')
    await userEvent.click(within(input.closest('dialog')!).getByRole('button', { name: 'Rename' }))
    await waitFor(() => expect(calls.find((c) => c.path === `/nodes/${a102.id}/rename`)?.body).toEqual({ name: 'A-102 Rev B.pdf' }))
    expect(await screen.findByText('Renamed to A-102 Rev B.pdf.')).toBeInTheDocument()
  })

  it('shows a name conflict inline', async () => {
    api({ [`POST /nodes/${a102.id}/rename`]: problem(409, 'name_conflict') })
    renderAt(base + '/')
    await userEvent.click(await screen.findByRole('button', { name: 'More actions for A-102 Level 2 Floor Plan.pdf' }))
    await userEvent.click(await screen.findByRole('menuitem', { name: /Rename/ }))
    const input = await screen.findByLabelText('Name')
    await userEvent.type(input, 'x')
    await userEvent.click(within(input.closest('dialog')!).getByRole('button', { name: 'Rename' }))
    expect(await screen.findByText('An item with that name already exists.')).toBeInTheDocument()
  })
})

describe('scan states', () => {
  it('shows checking and quarantined states and blocks download', async () => {
    const pending = node({ name: 'New.pdf', scan_status: 'pending', download_blocked_reason: 'scan_pending' })
    const bad = node({ name: 'Bad.zip', scan_status: 'infected', download_blocked_reason: 'quarantined', preview_kind: 'none' })
    api({}, [pending, bad])
    renderAt(base + '/')
    expect(await screen.findByText(/Checking for viruses/)).toBeInTheDocument()
    expect(screen.getByText('Quarantined')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Download New.pdf' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Download Bad.zip' })).toBeNull()
    await userEvent.click(screen.getByLabelText('Select Bad.zip'))
    expect(await screen.findByText("This file can't be downloaded.")).toBeInTheDocument()
  })
})

describe('share link action', () => {
  const shareable = node({ id: 'n-share', name: 'Spec.pdf', permissions: ['list', 'download', 'share'] })

  async function select(session = fakeSession(), item = shareable) {
    mockApi(session, {
      [`GET /projects/${P1}`]: { body: project() },
      'GET /projects': { body: { items: [project()], next_cursor: null } },
      [`GET /projects/${P1}/nodes`]: { body: listing([item]) },
      'GET /uploads/config': { body: { tus_endpoint: '/uploads/', chunk_size_bytes: 33554432, max_concurrent_uploads: 3, metadata_keys: [] } },
    })
    renderAt(base + '/')
    await userEvent.click(await screen.findByLabelText(`Select ${item.name}`))
    return screen.findByRole('toolbar', { name: 'Selection' })
  }

  it('opens the create dialog from the selection bar when share is allowed', async () => {
    const bar = await select()
    await userEvent.click(within(bar).getByRole('button', { name: 'Share link' }))
    expect(await screen.findByRole('dialog')).toBeInTheDocument()
  })

  it('is hidden without the share permission or with sharing switched off', async () => {
    let bar = await select(fakeSession(), node({ name: 'Plain.pdf', permissions: ['list', 'download'] }))
    expect(within(bar).queryByRole('button', { name: 'Share link' })).toBeNull()
    vi.unstubAllGlobals()
    document.body.innerHTML = ''
    const off = fakeSession()
    off.features.sharing_enabled = false
    bar = await select(off)
    expect(within(bar).queryByRole('button', { name: 'Share link' })).toBeNull()
  })
})

describe('details panel versions tab', () => {
  async function openVersions(item: ReturnType<typeof node>) {
    const calls = api({ [`GET /files/${item.id}/versions`]: { body: { items: [{ id: 'v1', node_id: item.id, version_number: 1, size_bytes: 9, created_at: '2026-11-04T09:00:00Z', is_current: true, created_by: null }] } } }, [item])
    renderAt(base + '/')
    await userEvent.click(await screen.findByLabelText(`Select ${item.name}`))
    await userEvent.click(await screen.findByRole('tab', { name: /Versions/ }))
    return calls
  }

  it('does not ask for versions when the person cannot download', async () => {
    const item = node({ id: 'n-nodl', name: 'View only.pdf', permissions: ['list'] })
    const calls = await openVersions(item)
    expect(await screen.findByText(/don.t have access to earlier versions/)).toBeInTheDocument()
    expect(calls.some((c) => c.path === `/files/${item.id}/versions`)).toBe(false)
  })

  it('explains why versions cannot be downloaded while a scan is pending', async () => {
    const item = node({ id: 'n-scan', name: 'Scanning.pdf', scan_status: 'pending', download_blocked_reason: 'scan_pending' })
    await openVersions(item)
    expect(await screen.findByText(/Versions can.t be downloaded while this file is being checked/)).toBeInTheDocument()
  })
})

describe('uploads are checked before they start', () => {
  it('refuses a blocked file type and an oversize file with the reason', async () => {
    const { uploads } = await import('./uploadStore')
    const { startUploads } = await import('./startUploads')
    const { queryClient } = await import('../../queryClient')
    queryClient.clear()
    mockApi(fakeSession(), {
      'GET /uploads/config': { body: { tus_endpoint: '/uploads/', chunk_size_bytes: 33554432, max_concurrent_uploads: 3, metadata_keys: [], denied_extensions: ['exe'], allowed_extensions: [], max_upload_bytes: 10 } },
      [`POST /projects/${P1}/nodes/check-names`]: { body: { conflicts: [] } },
    })
    uploads.clear()
    const queued = await startUploads(
      [{ file: new File(['x'], 'setup.exe') }, { file: new File(['x'.repeat(50)], 'big.pdf') }],
      { projectId: P1, parentId: null, label: 'Riverside' },
    )
    expect(queued).toBe(0)
    const items = uploads.getSnapshot().items
    expect(items.map((i) => i.status)).toEqual(['failed', 'failed'])
    expect(items[0]!.message).toBe('.exe files are not allowed here.')
    expect(items[1]!.message).toMatch(/Larger than the .* upload limit/)
    uploads.clear()
  })
})
