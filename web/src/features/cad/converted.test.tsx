// SPDX-License-Identifier: AGPL-3.0-only

import { act, fireEvent, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mockApi, node, problem, renderAt, P1, type Reply } from '../../test/helpers'
import { fakeSession } from '../../test/session'
import { RETRY_COOLDOWN_MS } from './ConvertedCadView'
import type { ViewerProps } from './source'
import { hasWebGL } from './webgl'

vi.mock('./webgl', () => ({ hasWebGL: vi.fn(() => true) }))
vi.mock('./DxfView', () => ({
  default: ({ url }: ViewerProps) => (
    <div role="img" aria-label="DXF viewer">
      {url}
    </div>
  ),
}))

function open(name: string, preview_kind: string, routes: (id: string) => Record<string, Reply>, over: Record<string, unknown> = {}) {
  const n = { ...node({ name, path: `/${name}`, preview_kind, size_bytes: 2_000_000, mime_type: 'application/octet-stream', ...over }), breadcrumbs: [], project: { id: P1, name: 'Riverside' } }
  const calls = mockApi(fakeSession(), {
    [`GET /projects/${P1}/nodes/by-path`]: { body: n },
    [`GET /files/${n.id}/versions`]: { body: { items: [] } },
    ...routes(n.id),
  })
  renderAt(`/p/${P1}/preview/${name}`)
  return { n, asked: (suffix: string) => calls.filter((c) => c.path === `/files/${n.id}/${suffix}`).length }
}

/** Replies in order, repeating the last. */
const sequence = (...replies: { status?: number; body?: unknown }[]): Reply => {
  let i = 0
  return () => replies[Math.min(i++, replies.length - 1)]!
}
const converting = (reply: Reply) => (id: string) => ({ [`GET /files/${id}/cad-preview`]: reply })
const failed = (detail: string) => ({ body: { status: 'failed', detail } })
const ready = { body: { status: 'ready' } }

beforeEach(() => vi.mocked(hasWebGL).mockReturnValue(true))
afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

describe('converted DWG and DGN preview', () => {
  it('polls while converting, then draws the converted DXF', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const { n, asked } = open('plan.dwg', 'cad2d_converted', converting(sequence({ body: { status: 'pending', retry_after_seconds: 2 } }, { body: { status: 'running', retry_after_seconds: 2 } }, ready)))
    expect(await screen.findByText(/Converting drawing/)).toBeInTheDocument()
    await act(() => vi.advanceTimersByTimeAsync(4500))
    expect(await screen.findByRole('img', { name: 'DXF viewer' })).toHaveTextContent(`/api/v1/files/${n.id}/cad-preview/content`)
    await act(() => vi.advanceTimersByTimeAsync(10_000))
    expect(asked('cad-preview')).toBe(3)
  })

  it.each([
    ['conversion_failed', /couldn’t be converted for preview/],
    ['dgn_v8_unsupported', /DGN v8 isn’t supported for preview/],
    ['too_large', /too large to convert/],
  ])('shows a card without retry for %s', async (detail, message) => {
    open('site.dgn', 'cad2d_converted', converting(failed(detail)))
    expect(await screen.findByText(message)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /Try again/ })).toBeNull()
    expect(screen.queryByRole('img', { name: 'DXF viewer' })).toBeNull()
    expect(screen.getAllByRole('button', { name: 'Download' })).toHaveLength(2)
  })

  it('offers Try again after the cooldown for a passing failure', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const { asked } = open('plan.dwg', 'cad2d_converted', converting(sequence(failed('converter_unavailable'), ready)))
    expect(await screen.findByRole('button', { name: /Try again in \d+ s/ })).toBeDisabled()
    await act(() => vi.advanceTimersByTimeAsync(RETRY_COOLDOWN_MS + 1000))
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
    expect(await screen.findByRole('img', { name: 'DXF viewer' })).toBeInTheDocument()
    expect(asked('cad-preview')).toBe(2)
  })

  it.each([
    [429, 'conversion_queue_full', /Too many conversions are queued/],
    [409, 'scan_pending', /being checked for viruses/],
    [415, 'preview_unsupported', /can’t be previewed/],
    [503, 'audit_unavailable', /Temporarily unavailable/],
  ])('explains a %i %s', async (status, code, message) => {
    open('plan.dwg', 'cad2d_converted', converting(problem(status, code)))
    expect(await screen.findByText(message)).toBeInTheDocument()
  })

  it('does not request a conversion without download permission', async () => {
    const { asked } = open('plan.dwg', 'cad2d_converted', converting(ready), { permissions: ['list'] })
    expect(await screen.findByText(/don’t have permission/)).toBeInTheDocument()
    expect(asked('cad-preview')).toBe(0)
  })

  it('does not request a conversion while the file is held', async () => {
    const { asked } = open('plan.dwg', 'cad2d_converted', converting(ready), { scan_status: 'pending' })
    expect(await screen.findByText(/being checked for viruses/)).toBeInTheDocument()
    expect(asked('cad-preview')).toBe(0)
  })
})

describe('Revit file card', () => {
  const info = (body: Record<string, unknown>) => (id: string) => ({ [`GET /files/${id}/cad-info`]: { body: { format: 'rvt', readable: true, has_thumbnail: false, ...body } } })

  it('shows the version details and thumbnail, dropping an image that fails', async () => {
    const { n } = open('tower.rvt', 'cad_info', info({ application: 'Autodesk Revit', version: '2024', build: '20230308_1635', has_thumbnail: true }))
    const img = await screen.findByRole('img', { name: 'Preview image stored in tower.rvt' })
    expect(img).toHaveAttribute('src', `/api/v1/files/${n.id}/cad-info/thumbnail`)
    expect(screen.getByRole('heading', { name: 'Revit file' })).toBeInTheDocument()
    expect(screen.getByText('Autodesk Revit')).toBeInTheDocument()
    expect(screen.getByText('Version 2024')).toBeInTheDocument()
    expect(screen.getByText('Build 20230308_1635')).toBeInTheDocument()
    expect(screen.getByText(/export IFC from Revit/)).toBeInTheDocument()
    expect(screen.getAllByRole('button', { name: 'Download' })).toHaveLength(2)
    fireEvent.error(img)
    expect(screen.queryByRole('img', { name: /Preview image/ })).toBeNull()
  })

  it('has no image when the file has none', async () => {
    open('tower.rvt', 'cad_info', info({ version: '2023' }))
    expect(await screen.findByText('Version 2023')).toBeInTheDocument()
    expect(screen.queryByRole('img', { name: /Preview image/ })).toBeNull()
  })

  it('says when the file is not a Revit file', async () => {
    open('tower.rvt', 'cad_info', info({ readable: false }))
    expect(await screen.findByText('This doesn’t look like a valid Revit file.')).toBeInTheDocument()
  })

  it('shows a card without asking when there is no download permission', async () => {
    const { asked } = open('tower.rvt', 'cad_info', info({}), { permissions: ['list'] })
    expect(await screen.findByText(/don’t have permission/)).toBeInTheDocument()
    expect(asked('cad-info')).toBe(0)
  })
})
