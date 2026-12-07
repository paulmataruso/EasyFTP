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
    expect(frame).toHaveAttribute('src', expect.stringMatching(new RegExp(`^/api/v1/files/${n.id}/preview\\?rev=[^#]+#navpanes=0&view=FitH$`)))
    await userEvent.click(await screen.findByRole('button', { name: 'Restore this version' }))
    await waitFor(() => expect(calls.some((c) => c.path === `/files/${n.id}/versions/v1/restore`)).toBe(true))
  })

  it('loads the PDF only once its area has a settled width, and again when the width changes', async () => {
    // The browser's PDF viewer fits the page once at load and does not re-fit on resize.
    let width = 0
    const observers: (() => void)[] = []
    vi.stubGlobal(
      'ResizeObserver',
      class {
        constructor(private cb: () => void) {}
        observe() {
          observers.push(this.cb)
        }
        disconnect() {}
        unobserve() {}
      },
    )
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(() => ({ width, height: width ? 600 : 0, x: 0, y: 0, top: 0, left: 0, right: width, bottom: 600, toJSON: () => ({}) }))
    const n = detail()
    mockApi(fakeSession(), { [`GET /projects/${P1}/nodes/by-path`]: { body: n }, [`GET /files/${n.id}/versions`]: { body: { items: [] } } })
    renderAt(`/p/${P1}/preview/A-101%20Ground%20Floor%20Plan.pdf`)
    await screen.findByRole('main', { name: 'Document' })
    await waitFor(() => expect(observers.length).toBeGreaterThan(0))
    // Not laid out yet (hidden or zero-sized): no frame, so the viewer can't fit to a wrong size.
    observers.forEach((cb) => cb())
    await new Promise((r) => setTimeout(r, 200))
    expect(screen.queryByTitle(/Preview of/)).toBeNull()
    width = 692
    observers.forEach((cb) => cb())
    const first = await screen.findByTitle('Preview of A-101 Ground Floor Plan.pdf')
    width = 1032
    observers.forEach((cb) => cb())
    await waitFor(() => expect(screen.getByTitle('Preview of A-101 Ground Floor Plan.pdf')).not.toBe(first))
    vi.restoreAllMocks()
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

describe('preview after restoring a version', () => {
  it('reloads text content and refreshes activity', async () => {
    const n = { ...node({ name: 'notes.txt', path: '/notes.txt', preview_kind: 'text', mime_type: 'text/plain', version_count: 2 }), breadcrumbs: [], project: { id: P1, name: 'Riverside Clinic Expansion' } }
    let restored = false
    const calls = mockApi(fakeSession(), {
      [`GET /projects/${P1}/nodes/by-path`]: { body: n },
      [`GET /files/${n.id}/preview`]: { body: 'hello' },
      [`GET /files/${n.id}/versions`]: {
        body: {
          items: [
            { id: 'v2', node_id: n.id, version_number: 2, size_bytes: 10, created_at: '2026-12-04T09:00:00Z', is_current: true, created_by: { id: 'u', display_name: 'Marcus Lee' } },
            { id: 'v1', node_id: n.id, version_number: 1, size_bytes: 9, created_at: '2026-11-04T09:00:00Z', is_current: false, created_by: { id: 'u', display_name: 'Marcus Lee' } },
          ],
        },
      },
      [`POST /files/${n.id}/versions/v1/restore`]: () => {
        restored = true
        return { body: n }
      },
    })
    // The viewer fetches the text with a relative URL; node's Request needs an absolute one.
    const mocked = globalThis.fetch
    vi.stubGlobal('fetch', (i: RequestInfo | URL, init?: RequestInit) => mocked(typeof i === 'string' ? new URL(i, window.location.origin).href : i, init))
    const previews = () => calls.filter((c) => c.path === `/files/${n.id}/preview`).length
    renderAt(`/p/${P1}/preview/notes.txt`)
    await screen.findByLabelText('File contents')
    expect(previews()).toBe(1)
    await userEvent.click(await screen.findByRole('button', { name: 'Restore this version' }))
    await waitFor(() => expect(restored).toBe(true))
    await waitFor(() => expect(previews()).toBe(2))
  })
})

describe('project lists', () => {
  it('follows next_cursor so pinned projects past the first page still show in the sidebar', async () => {
    const calls = mockApi(fakeSession({ capabilities: ['files.access_all'] }), {
      'GET /projects': (c) =>
        c.query.get('cursor') === 'c2'
          ? { body: { items: [project({ id: 'p9', name: 'Late Pinned', pinned: true })], next_cursor: null } }
          : { body: { items: [project({ pinned: false })], next_cursor: 'c2' } },
    })
    renderAt('/recent')
    expect(await screen.findByRole('link', { name: 'Late Pinned' })).toBeInTheDocument()
    expect(calls.filter((c) => c.path === '/projects').length).toBeGreaterThanOrEqual(2)
  })

  it('keeps the browse dialog out of the sidebar cache entry', async () => {
    const { keys } = await import('./api')
    expect(keys.projectsBrowse('')).not.toEqual(keys.projects('all', ''))
  })
})
