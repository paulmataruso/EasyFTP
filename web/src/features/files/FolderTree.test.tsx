// SPDX-License-Identifier: AGPL-3.0-only

import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { queryClient } from '../../queryClient'
import { fakeSession } from '../../test/session'
import { forgetTreeFolders, keys } from './api'
import { mockApi, node, listing, project, renderAt, P1, type Call } from '../../test/helpers'

const P2 = '0190a000-0000-7000-8000-0000000000a2'
const dir = (name: string, path: string, over: Record<string, unknown> = {}) =>
  node({ name, path, kind: 'dir', size_bytes: null, mime_type: null, preview_kind: 'none', child_count: 1, ...over })
const drawings = dir('Drawings', '/Drawings')
const empty = dir('Empty', '/Empty', { child_count: 0 })
const sheets = dir('Sheets', '/Drawings/Sheets', { child_count: 0 })
const plan = node({ id: 'n-plan', name: 'Plan.pdf', path: '/Plan.pdf' })

const permits = dir('Permits', '/Permits', { project_id: P2 })
const nodes = (c: Call) => ({ body: listing(c.query.get('parent_id') === drawings.id ? [sheets] : [drawings, empty, plan]) })
const detail = { ...drawings, project: { id: P1, name: 'Riverside Clinic Expansion' }, breadcrumbs: [] }
const harbor = project({ id: P2, code: 'HBR', name: 'Harbor Annex' })

function api(session = fakeSession()) {
  return mockApi(session, {
    [`GET /projects/${P1}`]: { body: project() },
    'GET /projects': { body: { items: [project(), harbor], next_cursor: null } },
    [`GET /projects/${P1}/nodes`]: nodes,
    [`GET /projects/${P2}`]: { body: harbor },
    [`GET /projects/${P2}/nodes`]: (c) => ({ body: listing(c.query.get('parent_id') ? [] : [permits]) }),
    [`GET /projects/${P2}/nodes/by-path`]: { body: { ...permits, project: { id: P2, name: 'Harbor Annex' }, breadcrumbs: [] } },
    [`GET /projects/${P1}/nodes/by-path`]: (c) =>
      c.query.get('path') === '/Plan.pdf' ? { body: { ...plan, project: { id: P1, name: 'Riverside Clinic Expansion' }, breadcrumbs: [] } } : { body: detail },
    'GET /uploads/config': { body: { tus_endpoint: '/uploads/', chunk_size_bytes: 33554432, max_concurrent_uploads: 3, metadata_keys: [] } },
  })
}

const tree = () => screen.findByRole('tree', { name: 'Folders' })
const item = async (name: string) => within(await tree()).findByRole('treeitem', { name })
const childFetches = (calls: Call[]) => calls.filter((c) => c.query.get('parent_id') === drawings.id)

afterEach(() => {
  vi.unstubAllGlobals()
  localStorage.clear()
})

describe('folder tree in the file browser', () => {
  it('shows the project and its folders, without files', async () => {
    api()
    renderAt(`/p/${P1}/files`)
    const root = await item('Riverside Clinic Expansion')
    expect(root).toHaveAttribute('aria-expanded', 'true')
    expect(root).toHaveAttribute('aria-selected', 'true')
    expect(root).toHaveAttribute('aria-level', '1')
    expect(await item('Drawings')).toHaveAttribute('aria-level', '2')
    expect(await item('Empty')).not.toHaveAttribute('aria-expanded')
    expect(within(await tree()).queryByRole('treeitem', { name: 'Plan.pdf' })).toBeNull()
  })

  it('fetches a level only when it is expanded, and works from the keyboard', async () => {
    const calls = api()
    const user = userEvent.setup()
    renderAt(`/p/${P1}/files`)
    const folder = await item('Drawings')
    expect(folder).toHaveAttribute('aria-expanded', 'false')
    expect(childFetches(calls)).toHaveLength(0)
    folder.focus()
    await user.keyboard('{ArrowRight}')
    expect(await item('Sheets')).toHaveAttribute('aria-level', '3')
    expect(childFetches(calls)).toHaveLength(1)
    await user.keyboard('{ArrowRight}')
    expect(await item('Sheets')).toHaveFocus()
    await user.keyboard('{ArrowLeft}{ArrowLeft}')
    expect(folder).toHaveAttribute('aria-expanded', 'false')
    expect(folder).toHaveFocus()
  })

  it('opens a folder on click and stays expanded on the way there', async () => {
    api()
    const user = userEvent.setup()
    const { router } = renderAt(`/p/${P1}/files`)
    await user.click(await item('Drawings'))
    await waitFor(() => expect(router.state.location.pathname).toBe(`/p/${P1}/files/Drawings`))
    await waitFor(async () => expect(await item('Drawings')).toHaveAttribute('aria-selected', 'true'))
    expect(await item('Sheets')).toBeInTheDocument()
    expect(await item('Riverside Clinic Expansion')).toHaveAttribute('aria-expanded', 'true')
  })

  it('hides and shows with the toggle, and remembers it', async () => {
    api()
    const user = userEvent.setup()
    const first = renderAt(`/p/${P1}/files`)
    await tree()
    const toggle = screen.getByRole('button', { name: 'Folder tree' })
    expect(toggle).toHaveAttribute('aria-expanded', 'true')
    await user.click(toggle)
    expect(screen.queryByRole('tree')).toBeNull()
    expect(localStorage.getItem('ef-tree-open')).toBe('0')
    first.unmount()
    renderAt(`/p/${P1}/files`)
    expect(await screen.findByRole('button', { name: 'Folder tree' })).toHaveAttribute('aria-expanded', 'false')
    expect(screen.queryByRole('tree')).toBeNull()
    await user.click(screen.getByRole('button', { name: 'Folder tree' }))
    expect(await tree()).toBeInTheDocument()
    expect(localStorage.getItem('ef-tree-open')).toBe('1')
    await user.click(screen.getByRole('button', { name: 'Close folder tree' }))
    expect(screen.queryByRole('tree')).toBeNull()
  })
})

describe('browse all projects', () => {
  const admin = () => fakeSession({ user: { kind: 'staff' }, capabilities: ['files.access_all'] })

  it('has each project as a top-level folder and opens one', async () => {
    api(admin())
    const user = userEvent.setup()
    const { router } = renderAt('/browse')
    for (const name of ['Riverside Clinic Expansion', 'Harbor Annex']) {
      const root = await item(name)
      expect(root).toHaveAttribute('aria-level', '1')
      expect(root).toHaveAttribute('aria-expanded', 'false')
    }
    expect(screen.getByRole('searchbox', { name: 'Search projects' })).toBeInTheDocument()
    ;(await item('Harbor Annex')).focus()
    await user.keyboard('{ArrowRight}')
    await user.click(await item('Permits'))
    await waitFor(() => expect(router.state.location.search).toMatchObject({ project: P2, path: 'Permits' }))
    expect(router.state.location.pathname).toBe('/browse')
  })

  it('lists the selected folder and keeps folder opens on the page', async () => {
    api(admin())
    const user = userEvent.setup()
    const { router } = renderAt('/browse')
    await user.click(await item('Riverside Clinic Expansion'))
    const table = await screen.findByRole('grid', { name: 'Contents of Riverside Clinic Expansion' })
    expect(within(table).getByText('Plan.pdf')).toBeInTheDocument()
    await user.click(within(table).getByRole('link', { name: 'Drawings' }))
    await waitFor(() => expect(router.state.location.search).toMatchObject({ project: P1, path: 'Drawings' }))
    expect(router.state.location.pathname).toBe('/browse')
    await user.click(await screen.findByRole('link', { name: 'All projects' }))
    expect(await screen.findByRole('heading', { name: 'All projects' })).toBeInTheDocument()
  })

  it('is reached from the sidebar', async () => {
    api(admin())
    const user = userEvent.setup()
    const { router } = renderAt(`/p/${P1}/files`)
    await user.click(await screen.findByRole('link', { name: 'Browse all projects' }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/browse'))
  })
})

/** A window narrower than the overlay breakpoint. */
const narrow = () =>
  vi.stubGlobal('matchMedia', (q: string) => ({ matches: q === '(max-width: 1100px)', media: q, addEventListener: () => {}, removeEventListener: () => {} }))

describe('folder tree on a narrow screen', () => {
  it('starts closed, and opening or closing it leaves the wide-screen choice alone', async () => {
    narrow()
    api()
    const user = userEvent.setup()
    renderAt(`/p/${P1}/files`)
    const toggle = await screen.findByRole('button', { name: 'Folder tree' })
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    expect(screen.queryByRole('tree')).toBeNull()
    await user.click(toggle)
    expect(await tree()).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Close folder tree' }))
    expect(screen.queryByRole('tree')).toBeNull()
    expect(localStorage.getItem('ef-tree-open')).toBeNull()
  })

  it('does not overwrite a stored preference', async () => {
    localStorage.setItem('ef-tree-open', '1')
    narrow()
    api()
    const user = userEvent.setup()
    renderAt(`/p/${P1}/files`)
    await user.click(await screen.findByRole('button', { name: 'Folder tree' }))
    await user.click(await screen.findByRole('button', { name: 'Close folder tree' }))
    expect(localStorage.getItem('ef-tree-open')).toBe('1')
  })
})

describe('search values the router reads as numbers or booleans', () => {
  it.each(['2024', 'true'])('takes ?path=%s as a folder name', async (name) => {
    const calls = api()
    const { router } = renderAt(`/browse?project=${P1}&path=${name}`)
    expect(await screen.findByRole('button', { name: 'Folder tree' })).toBeInTheDocument()
    await waitFor(() => expect(calls.some((c) => c.path.endsWith('/nodes/by-path') && c.query.get('path') === `/${name}`)).toBe(true))
    expect(router.state.matches.at(-1)!.search).toMatchObject({ path: name })
  })
})

describe('keeping the tree usable', () => {
  it('does not fetch a deleted folder again, until a newer listing shows it', async () => {
    const calls = api()
    const user = userEvent.setup()
    renderAt(`/p/${P1}/files`)
    ;(await item('Drawings')).focus()
    await user.keyboard('{ArrowRight}')
    await item('Sheets')
    // The parent listing still names the folder while it is being refreshed.
    await act(async () => {
      forgetTreeFolders(queryClient, [drawings.id])
      await new Promise((r) => setTimeout(r, 20))
    })
    expect(within(await tree()).queryByRole('treeitem', { name: 'Sheets' })).toBeNull()
    expect(childFetches(calls)).toHaveLength(1)
    // Restored (or moved) folders keep their id: a listing fetched afterwards brings the branch back.
    await act(() => queryClient.invalidateQueries({ queryKey: keys.nodesAll(P1) }))
    expect(await item('Sheets')).toBeInTheDocument()
  })

  it('can be tabbed into when the open project is not among the roots', async () => {
    api(fakeSession({ user: { kind: 'staff' }, capabilities: ['files.access_all'] }))
    renderAt('/browse?project=0190a000-0000-7000-8000-0000000000ff')
    await waitFor(async () => expect(await item('Riverside Clinic Expansion')).toHaveAttribute('tabindex', '0'))
    expect(await item('Harbor Annex')).toHaveAttribute('tabindex', '-1')
  })

  it('brings Back in the preview to the explorer it was opened from', async () => {
    api()
    const user = userEvent.setup()
    const { router } = renderAt(`/browse?project=${P1}`)
    const table = await screen.findByRole('grid', { name: 'Contents of Riverside Clinic Expansion' })
    await user.click(within(table).getByRole('link', { name: 'Plan.pdf' }))
    await waitFor(() => expect(router.state.location.pathname).toBe(`/p/${P1}/preview/Plan.pdf`))
    await user.click(await screen.findByRole('link', { name: /^Back to/ }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/browse'))
    expect(router.state.location.search).toMatchObject({ project: P1 })
  })
})
