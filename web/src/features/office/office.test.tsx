// SPDX-License-Identifier: AGPL-3.0-only

import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { fakeSession } from '../../test/session'
import { listing, mockApi, node, P1, problem, project, renderAt } from '../../test/helpers'
import { claimConversions, resetConversions, startConversion } from './convertStore'

const base = `/p/${P1}/files`
const file = (name: string, over: Record<string, unknown> = {}) =>
  node({ id: `n-${name}`, name, path: `/${name}`, preview_kind: 'none', permissions: ['list', 'download', 'upload', 'overwrite'], ...over })
const docx = file('Spec.docx')
const legacy = file('Old.doc')
const zip = file('Stuff.zip')
const readOnly = file('Budget.xlsx', { permissions: ['list', 'download'] })
const txt = file('notes.txt', { preview_kind: 'text' })
const csv = file('data.csv', { preview_kind: 'text' })
const readOnlyTxt = file('log.txt', { preview_kind: 'text', permissions: ['list', 'download'] })
const textFiles = [txt, csv, readOnlyTxt, docx]

const job = (status: string, over: Record<string, unknown> = {}) => ({
  id: 'job1',
  node_id: docx.id,
  source_name: docx.name,
  target: 'pdf',
  status,
  created_at: '2026-12-04T00:00:00Z',
  ...over,
})

const officeSession = (mode: 'edit' | 'view') => ({ mode, api_script_url: '/onlyoffice/web-apps/apps/api/documents/api.js', config: { documentType: 'word', document: { key: 'k1' }, token: 'signed' } })

function api(extra: Parameters<typeof mockApi>[1] = {}, items: unknown[] = [docx, legacy, zip, readOnly]) {
  return mockApi(fakeSession(), {
    [`GET /projects/${P1}`]: { body: project() },
    'GET /projects': { body: { items: [project()], next_cursor: null } },
    [`GET /projects/${P1}/nodes`]: { body: listing(items) },
    [`GET /projects/${P1}/office-sessions`]: { body: { items: [] } },
    [`GET /projects/${P1}/nodes/by-path`]: (c) => ({
      body: { ...(items as { path: string }[]).find((n) => n.path === c.query.get('path')), breadcrumbs: [], project: { id: P1, name: 'Riverside' } },
    }),
    'GET /uploads/config': { body: { tus_endpoint: '/uploads/', chunk_size_bytes: 33554432, max_concurrent_uploads: 3, metadata_keys: [] } },
    ...extra,
  })
}

const openMenu = async (name: string) => userEvent.click(await screen.findByRole('button', { name: `More actions for ${name}` }))
const apiScript = () => document.head.querySelector<HTMLScriptElement>('script[src$="/documents/api.js"]')

afterEach(() => {
  resetConversions()
  vi.unstubAllGlobals()
  delete window.DocsAPI
  document.head.querySelectorAll('script').forEach((s) => s.remove())
})

describe('office actions in the file menu', () => {
  it('offers Edit and Convert to for a document', async () => {
    api()
    renderAt(base + '/')
    await openMenu('Spec.docx')
    expect(screen.getByRole('menuitem', { name: 'Edit' })).toBeInTheDocument()
    await userEvent.click(screen.getByRole('menuitem', { name: 'Convert to…' }))
    const sub = screen.getByRole('menu', { name: 'Convert to…' })
    expect(within(sub).getAllByRole('menuitem').map((m) => m.textContent)).toEqual(['Back', 'PDF', 'ODT', 'RTF', 'TXT'])
    await userEvent.keyboard('{ArrowLeft}')
    expect(screen.getByRole('menuitem', { name: 'Convert to…' })).toHaveFocus()
    await userEvent.keyboard('{ArrowRight}')
    expect(screen.getByRole('menuitem', { name: 'PDF' })).toHaveFocus()
  })

  it('offers only Open, and no conversion, without write access', async () => {
    api()
    renderAt(base + '/')
    await openMenu('Budget.xlsx')
    expect(screen.getByRole('menuitem', { name: 'Open' })).toBeInTheDocument()
    expect(screen.queryByRole('menuitem', { name: 'Edit' })).toBeNull()
    expect(screen.queryByRole('menuitem', { name: 'Convert to…' })).toBeNull()
  })

  it('offers neither for other files', async () => {
    api()
    renderAt(base + '/')
    await openMenu('Stuff.zip')
    expect(screen.queryByRole('menuitem', { name: 'Edit' })).toBeNull()
    expect(screen.queryByRole('menuitem', { name: 'Convert to…' })).toBeNull()
  })

  it('shows who is editing a file', async () => {
    api({ [`GET /projects/${P1}/office-sessions`]: { body: { items: [{ node_id: docx.id, opened_at: '2026-12-04T00:00:00Z', users: [{ id: 'u2', display_name: 'Priya Nair' }] }] } } })
    renderAt(base + '/')
    expect(await screen.findByText('Editing: Priya Nair')).toBeInTheDocument()
  })
})

describe('text files', () => {
  const textApi = () => api({ [`GET /files/${txt.id}/preview`]: { body: 'hello' } }, textFiles)

  it.each(['notes.txt', 'data.csv'])('opens %s in the preview, not the editor', async (name) => {
    const calls = textApi()
    const { router } = renderAt(base + '/')
    await userEvent.click(await screen.findByRole('link', { name }))
    await waitFor(() => expect(router.state.location.pathname).toBe(`/p/${P1}/preview/${name}`))
    expect(await screen.findByRole('link', { name: 'Edit' })).toHaveAttribute('href', `/p/${P1}/edit/${name}`)
    expect(calls.some((c) => c.path.endsWith('/office-session') && c.method === 'POST')).toBe(false)
  })

  it('double-click previews, and Edit in the menu opens the editor', async () => {
    api({ [`POST /files/${csv.id}/office-session`]: { body: officeSession('edit') } }, textFiles)
    const { router } = renderAt(base + '/')
    await openMenu('data.csv')
    const items = screen.getAllByRole('menuitem').map((m) => m.textContent)
    expect(items.slice(0, 2)).toEqual(['Preview', 'Edit'])
    await userEvent.click(screen.getByRole('menuitem', { name: 'Edit' }))
    await waitFor(() => expect(router.state.location.pathname).toBe(`/p/${P1}/edit/data.csv`))
  })

  it('previews on double-click', async () => {
    textApi()
    const { router } = renderAt(base + '/')
    await userEvent.dblClick((await screen.findByRole('link', { name: 'notes.txt' })).closest('tr')!.querySelectorAll('td')[2]!)
    await waitFor(() => expect(router.state.location.pathname).toBe(`/p/${P1}/preview/notes.txt`))
  })

  it('offers no Edit without write access', async () => {
    textApi()
    renderAt(base + '/')
    await openMenu('log.txt')
    expect(screen.getByRole('menuitem', { name: 'Preview' })).toBeInTheDocument()
    expect(screen.queryByRole('menuitem', { name: 'Edit' })).toBeNull()
  })
})

describe('editor failure', () => {
  it('offers the preview when the session cannot be opened', async () => {
    api({ [`POST /files/${txt.id}/office-session`]: problem(503, 'office_unavailable') }, textFiles)
    const { router } = renderAt(`/p/${P1}/edit/notes.txt`)
    const link = await screen.findByRole('link', { name: 'Preview instead' })
    expect(screen.getByRole('button', { name: 'Try again' })).toBeInTheDocument()
    await userEvent.click(link)
    await waitFor(() => expect(router.state.location.pathname).toBe(`/p/${P1}/preview/notes.txt`))
  })

  it('offers the preview when the editor script does not load', async () => {
    api({ [`POST /files/${txt.id}/office-session`]: { body: officeSession('edit') } }, textFiles)
    renderAt(`/p/${P1}/edit/notes.txt`)
    const script = await waitFor(() => {
      expect(apiScript()).not.toBeNull()
      return apiScript()!
    })
    fireEvent.error(script)
    expect(await screen.findByRole('link', { name: 'Preview instead' })).toHaveAttribute('href', `/p/${P1}/preview/notes.txt`)
  })
})

describe('conversions and the signed-in person', () => {
  const running = () => ({
    [`POST /files/${docx.id}/convert`]: { status: 202, body: job('queued') },
    'GET /conversions/job1': { body: job('running') },
  })

  it('forgets them and stops polling on sign-out', async () => {
    const calls = api({ ...running(), 'POST /auth/logout': { status: 204 } })
    const { router } = renderAt(base + '/')
    await openMenu('Spec.docx')
    await userEvent.click(screen.getByRole('menuitem', { name: 'Convert to…' }))
    await userEvent.click(screen.getByRole('menuitem', { name: 'PDF' }))
    const polls = () => calls.filter((c) => c.path === '/conversions/job1').length
    await waitFor(() => expect(polls()).toBeGreaterThan(0))
    await userEvent.click(screen.getByRole('button', { name: 'Account' }))
    await userEvent.click(screen.getByRole('menuitem', { name: 'Sign out' }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/login'))
    expect(screen.queryByText(/Converting Spec\.docx/)).toBeNull()
    const before = polls()
    await new Promise((r) => setTimeout(r, 1700))
    expect(polls()).toBe(before)
  })

  it('drops another account’s conversions, keeps its own', async () => {
    api(running())
    const notify = { show: vi.fn(() => 7), dismiss: vi.fn() }
    const qc = { invalidateQueries: vi.fn() } as never
    claimConversions('u1')
    void startConversion(docx, 'pdf', { notify, qc })
    claimConversions('u1')
    expect(notify.dismiss).not.toHaveBeenCalled()
    claimConversions('u2')
    expect(notify.dismiss).toHaveBeenCalledWith(7)
    // Nothing is left pending, so the same request is accepted again instead of "already being converted".
    void startConversion(docx, 'pdf', { notify, qc })
    expect(notify.show).toHaveBeenLastCalledWith(expect.objectContaining({ message: 'Converting Spec.docx to PDF…' }))
  })
})

describe('convert', () => {
  async function convertToPdf() {
    renderAt(base + '/')
    await openMenu('Spec.docx')
    await userEvent.click(screen.getByRole('menuitem', { name: 'Convert to…' }))
    await userEvent.click(screen.getByRole('menuitem', { name: 'PDF' }))
  }

  it('posts the request, follows the job and reloads the folder', async () => {
    let polls = 0
    const calls = api({
      [`POST /files/${docx.id}/convert`]: { status: 202, body: job('queued') },
      'GET /conversions/job1': () => ({ body: job(++polls < 2 ? 'running' : 'succeeded') }),
    })
    await convertToPdf()
    expect(await screen.findByText('Converting Spec.docx to PDF…')).toBeInTheDocument()
    expect(screen.getByText('Converting to PDF…')).toBeInTheDocument()
    expect(calls.find((c) => c.method === 'POST')!.body).toEqual({ target: 'pdf' })
    const listings = () => calls.filter((c) => c.path === `/projects/${P1}/nodes`).length
    const before = listings()
    expect(await screen.findByText(/Converted Spec\.docx to PDF/)).toBeInTheDocument()
    await waitFor(() => expect(listings()).toBeGreaterThan(before))
    expect(screen.queryByText('Converting to PDF…')).toBeNull()
  })

  it.each([
    [429, 'conversion_queue_full', /Too many conversions are waiting/],
    [507, 'insufficient_storage', /server is out of storage space/],
    [409, 'quota_exceeded', /project is out of storage space/],
  ])('explains a %i refusal', async (status, code, message) => {
    api({ [`POST /files/${docx.id}/convert`]: problem(status, code) })
    await convertToPdf()
    expect(await screen.findByText(message)).toBeInTheDocument()
  })

  it('explains a failed job', async () => {
    api({
      [`POST /files/${docx.id}/convert`]: { status: 202, body: job('queued') },
      'GET /conversions/job1': { body: job('failed', { error_code: 'too_large' }) },
    })
    await convertToPdf()
    expect(await screen.findByText(/Couldn.t convert Spec\.docx\. The file is too large to convert\./)).toBeInTheDocument()
  })
})

describe('editor', () => {
  function mockDocsApi() {
    const destroy = vi.fn()
    const created = vi.fn()
    window.DocsAPI = {
      DocEditor: class {
        constructor(id: string, config: Record<string, unknown>) {
          created(id, config)
        }
        destroyEditor = destroy
      },
    }
    return { created, destroy }
  }
  async function loadScript() {
    const script = await waitFor(() => {
      const s = apiScript()
      expect(s).not.toBeNull()
      return s!
    })
    fireEvent.load(script)
  }

  it('opens from the file name, mounts the editor and cleans up on the way back', async () => {
    const calls = api({ [`POST /files/${docx.id}/office-session`]: { body: officeSession('edit') } })
    const { router } = renderAt(base + '/')
    await userEvent.click(await screen.findByRole('link', { name: 'Spec.docx' }))
    const dapi = mockDocsApi()
    await loadScript()
    expect(router.state.location.pathname).toBe(`/p/${P1}/edit/Spec.docx`)
    expect(calls.find((c) => c.method === 'POST')!.body).toMatchObject({ mode: 'edit' })
    const [id, config] = dapi.created.mock.calls[0]!
    expect(config).toMatchObject({ ...officeSession('edit').config, width: '100%', height: '100%' })
    expect(document.getElementById(id as string)).not.toBeNull()
    expect(screen.getByRole('region', { name: 'Editor for Spec.docx' })).toBeInTheDocument()
    expect(screen.queryByRole('navigation', { name: 'Workspace' })).toBeNull()
    expect(screen.queryByText(/saved to a new/)).toBeNull()
    await userEvent.click(screen.getByRole('link', { name: /^Back to/ }))
    await screen.findByRole('navigation', { name: 'Workspace' })
    expect(dapi.destroy).toHaveBeenCalled()
    expect(apiScript()).toBeNull()
  })

  it('warns that a legacy file saves to a new one', async () => {
    api({ [`POST /files/${legacy.id}/office-session`]: { body: officeSession('edit') } })
    renderAt(`/p/${P1}/edit/Old.doc`)
    expect(await screen.findByText(/saved to a new \.docx file/)).toBeInTheDocument()
  })

  it('asks for view mode without write access', async () => {
    const calls = api({ [`POST /files/${readOnly.id}/office-session`]: { body: officeSession('view') } })
    renderAt(`/p/${P1}/edit/Budget.xlsx`)
    expect(await screen.findByText('View only')).toBeInTheDocument()
    expect(calls.find((c) => c.method === 'POST')!.body).toMatchObject({ mode: 'view' })
  })

  it('explains an unsupported type', async () => {
    api({ [`POST /files/${docx.id}/office-session`]: problem(415, 'office_unsupported') })
    renderAt(`/p/${P1}/edit/Spec.docx`)
    expect(await screen.findByText(/can.t be opened in the editor/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Try again' })).toBeNull()
  })

  it('offers a retry while the virus check is running', async () => {
    let n = 0
    api({ [`POST /files/${docx.id}/office-session`]: () => (++n === 1 ? problem(409, 'scan_pending') : { body: officeSession('edit') }) })
    renderAt(`/p/${P1}/edit/Spec.docx`)
    expect(await screen.findByText(/still being checked for viruses/)).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Try again' }))
    await waitFor(() => expect(apiScript()).not.toBeNull())
  })

  it('says so when the editor script does not load', async () => {
    api({ [`POST /files/${docx.id}/office-session`]: { body: officeSession('edit') } })
    renderAt(`/p/${P1}/edit/Spec.docx`)
    const script = await waitFor(() => {
      expect(apiScript()).not.toBeNull()
      return apiScript()!
    })
    fireEvent.error(script)
    expect(await screen.findByText(/editor couldn.t be loaded/)).toBeInTheDocument()
  })
})
