// SPDX-License-Identifier: AGPL-3.0-only

import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { fakeSession } from '../../test/session'
import { listing, mockApi, node, problem, project, renderAt, P1 } from '../../test/helpers'

afterEach(() => vi.unstubAllGlobals())

const hit = (name: string, path = `/02 Drawings/${name}`) => ({ node: node({ name, path }), project: { id: P1, name: 'Riverside Clinic Expansion' }, location: 'Riverside Clinic Expansion › 02 Drawings' })

describe('search', () => {
  it('Enter in the top bar opens results for that query and keeps it in the box', async () => {
    const calls = mockApi(fakeSession(), {
      'GET /projects': { body: { items: [], next_cursor: null } },
      'GET /recent': { body: { items: [], next_cursor: null } },
      'GET /search': { body: { items: [hit('A-101 Plan.pdf')], next_cursor: null } },
    })
    const r = renderAt('/')
    const box = await screen.findByLabelText('Search files')
    await userEvent.type(box, 'plan{Enter}')
    expect(await screen.findByText('A-101 Plan.pdf')).toBeInTheDocument()
    expect(r.router.state.location.pathname).toBe('/search')
    expect(calls.find((c) => c.path === '/search')?.query.get('q')).toBe('plan')
    expect(screen.getByLabelText('Search files')).toHaveValue('plan')
    expect(screen.getByText('Riverside Clinic Expansion › 02 Drawings')).toBeInTheDocument()
    expect(document.title).toMatch(/^Search · /)
  })

  it('a result name is a link: a file opens its preview with one click', async () => {
    mockApi(fakeSession(), { 'GET /search': { body: { items: [hit('A-101 Plan.pdf')], next_cursor: null } } })
    renderAt('/search?q=plan')
    const link = await screen.findByRole('link', { name: 'A-101 Plan.pdf' })
    expect(link.getAttribute('href')).toBe(`/p/${P1}/preview/02%20Drawings/A-101%20Plan.pdf`)
  })

  it('pages with the cursor', async () => {
    const calls = mockApi(fakeSession(), {
      'GET /search': (c) => (c.query.get('cursor') ? { body: { items: [hit('Second.pdf')], next_cursor: null } } : { body: { items: [hit('First.pdf')], next_cursor: 'c2' } }),
    })
    renderAt('/search?q=pdf')
    await userEvent.click(await screen.findByRole('button', { name: 'Load more' }))
    expect(await screen.findByText('Second.pdf')).toBeInTheDocument()
    expect(calls.filter((c) => c.path === '/search')).toHaveLength(2)
  })

  it('shows empty and error states', async () => {
    mockApi(fakeSession(), { 'GET /search': { body: { items: [], next_cursor: null } } })
    const { unmount } = renderAt('/search?q=zzz')
    expect(await screen.findByText('Nothing found')).toBeInTheDocument()
    unmount()
    mockApi(fakeSession(), { 'GET /search': problem(500, 'internal', 'Search is down') })
    renderAt('/search?q=zzz')
    expect(await screen.findByRole('button', { name: 'Retry' }, { timeout: 5000 })).toBeInTheDocument()
  })
})

describe('trash retention', () => {
  const trashApi = (days?: number) =>
    mockApi(fakeSession({ features: { ...fakeSession().features, trash_retention_days: days } }), { 'GET /trash': { body: { items: [], next_cursor: null } } })

  it('uses the configured number of days', async () => {
    trashApi(14)
    renderAt('/trash')
    expect(await screen.findByText(/deleted permanently after 14 days/)).toBeInTheDocument()
  })

  it('falls back to 30 days when the server does not say', async () => {
    trashApi(undefined)
    renderAt('/trash')
    expect(await screen.findByText(/after 30 days/)).toBeInTheDocument()
  })

  it('does not promise days when retention is 0', async () => {
    trashApi(0)
    renderAt('/trash')
    expect(await screen.findByText(/when Trash is emptied/)).toBeInTheDocument()
  })

  it('the delete dialog quotes the configured days', async () => {
    const f = node({ name: 'Spec.pdf', id: 'n-spec', path: '/Spec.pdf' })
    mockApi(fakeSession({ features: { ...fakeSession().features, trash_retention_days: 7 } }), {
      [`GET /projects/${P1}`]: { body: project() },
      'GET /projects': { body: { items: [project()], next_cursor: null } },
      [`GET /projects/${P1}/nodes`]: { body: listing([f]) },
      'GET /uploads/config': { body: { tus_endpoint: '/uploads/', chunk_size_bytes: 1, max_concurrent_uploads: 3, metadata_keys: [] } },
    })
    renderAt(`/p/${P1}/files/`)
    await userEvent.click(await screen.findByLabelText('Select Spec.pdf'))
    await userEvent.click(within(screen.getByRole('toolbar', { name: 'Selection' })).getByRole('button', { name: 'Delete' }))
    expect(await screen.findByText(/restore it from Trash for 7 days/)).toBeInTheDocument()
  })
})

describe('move into the same folder', () => {
  it('disables Move here for the folder the item is already in', async () => {
    const f = node({ name: 'Spec.pdf', id: 'n-spec', path: '/Spec.pdf' })
    mockApi(fakeSession(), {
      [`GET /projects/${P1}`]: { body: project() },
      'GET /projects': { body: { items: [project()], next_cursor: null } },
      [`GET /projects/${P1}/nodes`]: { body: listing([f]) },
      'GET /uploads/config': { body: { tus_endpoint: '/uploads/', chunk_size_bytes: 1, max_concurrent_uploads: 3, metadata_keys: [] } },
    })
    renderAt(`/p/${P1}/files/`)
    await userEvent.click(await screen.findByLabelText('Select Spec.pdf'))
    await userEvent.click(within(screen.getByRole('toolbar', { name: 'Selection' })).getByRole('button', { name: 'Move' }))
    await waitFor(() => expect(screen.getByRole('button', { name: 'Move here' })).toBeDisabled())
    expect(screen.getByText(/already in this folder/)).toBeInTheDocument()
  })
})

describe('server name errors', () => {
  it('prefers the server detail for name_invalid', async () => {
    const { errorMessage } = await import('./api')
    const { ApiError } = await import('../../api/client')
    const e = new ApiError(400, 'Names can be up to 255 characters.', 'name_invalid', { detail: 'Names can be up to 255 characters.', code: 'name_invalid' })
    expect(errorMessage(e)).toBe('Names can be up to 255 characters.')
  })
})

describe('grid thumbnails', () => {
  const mocks = (items: unknown[]) => ({
    [`GET /projects/${P1}`]: { body: project() },
    'GET /projects': { body: { items: [project()], next_cursor: null } },
    [`GET /projects/${P1}/nodes`]: { body: listing(items) },
    'GET /uploads/config': { body: { tus_endpoint: '/uploads/', chunk_size_bytes: 1, max_concurrent_uploads: 3, metadata_keys: [] } },
  })

  it('asks for thumbnails only for images: a PDF shows its icon, not a broken image', async () => {
    mockApi(fakeSession(), mocks([node({ name: 'A-101.pdf', id: 'n-pdf', path: '/A-101.pdf', preview_kind: 'pdf', mime_type: 'application/pdf' }), node({ name: 'Site.jpg', id: 'n-img', path: '/Site.jpg', preview_kind: 'image', mime_type: 'image/jpeg' })]))
    const { container } = renderAt(`/p/${P1}/files/?view=grid`)
    await screen.findByText('A-101.pdf')
    const srcs = [...container.querySelectorAll('.tile__thumb img')].map((i) => i.getAttribute('src'))
    expect(srcs).toEqual(['/api/v1/files/n-img/thumbnail'])
  })

  it('falls back to the file icon when a thumbnail cannot be made', async () => {
    mockApi(fakeSession(), mocks([node({ name: 'Huge.jpg', id: 'n-huge', path: '/Huge.jpg', preview_kind: 'image', mime_type: 'image/jpeg' })]))
    const { container } = renderAt(`/p/${P1}/files/?view=grid`)
    await screen.findByText('Huge.jpg')
    const img = container.querySelector('.tile__thumb img')!
    fireEvent.error(img)
    await waitFor(() => expect(container.querySelector('.tile__thumb img')).toBeNull())
    expect(container.querySelector('.tile__thumb .icon')).not.toBeNull()
  })
})
