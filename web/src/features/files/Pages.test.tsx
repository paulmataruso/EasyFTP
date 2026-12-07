// SPDX-License-Identifier: AGPL-3.0-only

import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { fakeSession } from '../../test/session'
import { mockApi, node, project, problem, renderAt, P1 } from '../../test/helpers'

afterEach(() => vi.unstubAllGlobals())

const loc = { node: node(), project: { id: P1, name: 'Riverside Clinic Expansion' }, location: 'Riverside Clinic Expansion › 02 Drawings', action: 'uploaded', at: '2026-12-04T09:42:00Z' }

describe('home', () => {
  it('shows projects and recent files', async () => {
    mockApi(fakeSession(), {
      'GET /projects': { body: { items: [project()], next_cursor: null } },
      'GET /recent': { body: { items: [loc], next_cursor: null } },
    })
    renderAt('/')
    expect(await screen.findByRole('grid', { name: 'Your projects' })).toBeInTheDocument()
    expect(await screen.findByText('Full access')).toBeInTheDocument()
    expect(await screen.findByText('A-101 Ground Floor Plan.pdf')).toBeInTheDocument()
  })

  it('shows empty states', async () => {
    mockApi(fakeSession(), { 'GET /projects': { body: { items: [], next_cursor: null } }, 'GET /recent': { body: { items: [], next_cursor: null } } })
    renderAt('/')
    expect(await screen.findByText('No recent files')).toBeInTheDocument()
    expect((await screen.findAllByText('No projects yet')).length).toBeGreaterThan(0)
  })

  it('shows pinned projects and Browse all for files.access_all', async () => {
    mockApi(fakeSession({ user: { kind: 'staff' }, capabilities: ['files.access_all'] }), {
      'GET /projects': { body: { items: [project({ pinned: true }), project({ id: 'p2', name: 'Harbor Annex', pinned: false })], next_cursor: null } },
      'GET /recent': { body: { items: [], next_cursor: null } },
    })
    renderAt('/')
    expect(await screen.findByRole('button', { name: 'Browse all projects' })).toBeInTheDocument()
    expect(await screen.findByRole('heading', { name: 'Pinned projects' })).toBeInTheDocument()
    expect(screen.queryByText('Harbor Annex')).toBeNull()
  })
})

describe('recent', () => {
  // Home's short list and the Recent page read the same endpoint with different
  // cache shapes (plain vs infinite). Sharing a key crashed whichever page came second.
  it('moves between Home and Recent in both directions without crashing', async () => {
    mockApi(fakeSession(), {
      'GET /projects': { body: { items: [], next_cursor: null } },
      'GET /recent': { body: { items: [{ ...loc, at: new Date().toISOString() }], next_cursor: null } },
    })
    const user = userEvent.setup()
    renderAt('/')
    expect(await screen.findByText('A-101 Ground Floor Plan.pdf')).toBeInTheDocument()
    await user.click(screen.getByRole('link', { name: 'View all' }))
    expect(await screen.findByText('Today')).toBeInTheDocument()
    await user.click(screen.getAllByRole('link', { name: 'Home' })[0]!)
    expect(await screen.findByRole('heading', { name: 'Recent files' })).toBeInTheDocument()
    expect(await screen.findByText('A-101 Ground Floor Plan.pdf')).toBeInTheDocument()
    expect(screen.queryByText(/Something went wrong/)).toBeNull()
  })

  it('groups by day', async () => {
    mockApi(fakeSession(), { 'GET /recent': { body: { items: [{ ...loc, at: new Date().toISOString() }], next_cursor: null } } })
    renderAt('/recent')
    expect(await screen.findByText('Today')).toBeInTheDocument()
    expect(screen.getByText('Uploaded')).toBeInTheDocument()
  })

  it('shows an error with retry', async () => {
    mockApi(fakeSession(), { 'GET /recent': problem(500, 'internal') })
    renderAt('/recent')
    expect(await screen.findByRole('button', { name: 'Retry' }, { timeout: 5000 })).toBeInTheDocument()
  })
})

describe('starred', () => {
  it('lists starred items and unstars', async () => {
    const n = node({ starred: true })
    const calls = mockApi(fakeSession(), {
      'GET /starred': { body: { items: [{ node: n, project: loc.project, location: loc.location, starred_at: '2026-12-01T00:00:00Z' }], next_cursor: null } },
      [`DELETE /nodes/${n.id}/star`]: { status: 204 },
    })
    renderAt('/starred')
    await userEvent.click(await screen.findByRole('button', { name: `Remove star from ${n.name}` }))
    await waitFor(() => expect(calls.some((c) => c.method === 'DELETE' && c.path === `/nodes/${n.id}/star`)).toBe(true))
  })

  it('shows the empty state', async () => {
    mockApi(fakeSession(), { 'GET /starred': { body: { items: [], next_cursor: null } } })
    renderAt('/starred')
    expect(await screen.findByText('Nothing starred yet')).toBeInTheDocument()
  })
})

describe('preview', () => {
  const detail = (over: Record<string, unknown> = {}) => ({ ...node(over), breadcrumbs: [], project: { id: P1, name: 'Riverside Clinic Expansion' } })

  it('embeds a PDF and lists versions with restore', async () => {
    const n = detail({ version_count: 2 })
    const calls = mockApi(fakeSession(), {
      [`GET /projects/${P1}/nodes/by-path`]: { body: n },
      [`GET /files/${n.id}/versions`]: {
        body: {
          items: [
            { id: 'v2', node_id: n.id, version_number: 2, size_bytes: 10, created_at: '2026-12-04T09:00:00Z', is_current: true, created_by: { id: 'u', display_name: 'Marcus Lee' } },
            { id: 'v1', node_id: n.id, version_number: 1, size_bytes: 9, created_at: '2026-11-04T09:00:00Z', is_current: false, created_by: { id: 'u', display_name: 'Marcus Lee' } },
          ],
        },
      },
      [`POST /files/${n.id}/versions/v1/restore`]: { body: n },
    })
    renderAt(`/p/${P1}/preview/A-101%20Ground%20Floor%20Plan.pdf`)
    const frame = await screen.findByTitle('Preview of A-101 Ground Floor Plan.pdf')
    expect(frame).toHaveAttribute('src', `/api/v1/files/${n.id}/preview#navpanes=0&view=FitH`)
    await userEvent.click(await screen.findByRole('button', { name: 'Restore this version' }))
    await waitFor(() => expect(calls.some((c) => c.path === `/files/${n.id}/versions/v1/restore`)).toBe(true))
  })

  it('says there is no preview for other types and offers download', async () => {
    const n = detail({ name: 'Model.rvt', path: '/Model.rvt', preview_kind: 'none', mime_type: 'application/octet-stream' })
    mockApi(fakeSession(), { [`GET /projects/${P1}/nodes/by-path`]: { body: n }, [`GET /files/${n.id}/versions`]: { body: { items: [] } } })
    renderAt(`/p/${P1}/preview/Model.rvt`)
    expect(await screen.findByText('No preview')).toBeInTheDocument()
    expect(screen.getAllByRole('button', { name: 'Download' }).length).toBeGreaterThan(0)
  })

  it('shows the quarantine banner instead of a preview', async () => {
    const n = detail({ scan_status: 'infected', download_blocked_reason: 'quarantined' })
    mockApi(fakeSession(), { [`GET /projects/${P1}/nodes/by-path`]: { body: n }, [`GET /files/${n.id}/versions`]: { body: { items: [] } } })
    renderAt(`/p/${P1}/preview/A.pdf`)
    expect(await screen.findByText("This file can't be downloaded.")).toBeInTheDocument()
    expect(screen.queryByTitle(/Preview of/)).toBeNull()
  })
})
