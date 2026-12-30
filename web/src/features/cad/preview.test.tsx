// SPDX-License-Identifier: AGPL-3.0-only

import { screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mockApi, node, renderAt, P1 } from '../../test/helpers'
import { fakeSession } from '../../test/session'
import type { ViewerProps } from './source'
import { hasWebGL } from './webgl'

vi.mock('./webgl', () => ({ hasWebGL: vi.fn(() => true) }))
const stub = (name: string) => ({
  default: ({ node: n, url }: ViewerProps) => {
    if (n.name.startsWith('Broken')) throw new Error('Unexpected end of file')
    return (
      <div role="img" aria-label={`${name} viewer`}>
        {url}
      </div>
    )
  },
})
vi.mock('./DxfView', () => stub('DXF'))
vi.mock('./MeshView', () => stub('Mesh'))
vi.mock('./IfcView', () => stub('IFC'))
vi.mock('./DwfView', () => stub('DWF'))

function open(name: string, preview_kind: string, over: Record<string, unknown> = {}) {
  const n = { ...node({ name, path: `/${name}`, preview_kind, size_bytes: 2_000_000, mime_type: 'application/octet-stream', ...over }), breadcrumbs: [], project: { id: P1, name: 'Riverside' } }
  mockApi(fakeSession(), { [`GET /projects/${P1}/nodes/by-path`]: { body: n }, [`GET /files/${n.id}/versions`]: { body: { items: [] } } })
  renderAt(`/p/${P1}/preview/${name}`)
  return n
}

beforeEach(() => vi.mocked(hasWebGL).mockReturnValue(true))
afterEach(() => vi.unstubAllGlobals())

describe('CAD preview routing', () => {
  it.each([
    ['plan.dxf', 'cad2d', 'DXF viewer'],
    ['part.step', 'model3d', 'Mesh viewer'],
    ['house.ifc', 'bim', 'IFC viewer'],
    ['sheet.dwfx', 'dwf', 'DWF viewer'],
  ])('opens %s in the %s viewer with the preview URL', async (name, kind, label) => {
    const n = open(name, kind)
    const view = await screen.findByRole('img', { name: label })
    expect(view.textContent).toContain(`/api/v1/files/${n.id}/preview?rev=`)
    expect(screen.getByRole('button', { name: 'Download' })).toBeInTheDocument()
  })
})

describe('CAD preview fallbacks', () => {
  it.each([
    ['big.dxf', 'cad2d', 50_000_001],
    ['big.stl', 'model3d', 150_000_001],
    ['big.obj', 'model3d', 50_000_001],
    ['big.iges', 'model3d', 30_000_001],
    ['big.ifc', 'bim', 100_000_001],
    ['big.dwf', 'dwf', 50_000_001],
  ])('does not load %s over its size cap', async (name, kind, size_bytes) => {
    open(name, kind, { size_bytes })
    expect(await screen.findByRole('heading', { name: 'Too large to preview' })).toBeInTheDocument()
    expect(screen.queryByRole('img', { name: /viewer/ })).toBeNull()
    expect(screen.getAllByRole('button', { name: 'Download' })).toHaveLength(2)
  })

  it('explains that WebGL is missing', async () => {
    vi.mocked(hasWebGL).mockReturnValue(false)
    open('part.stl', 'model3d')
    expect(await screen.findByText(/WebGL is unavailable/)).toBeInTheDocument()
    expect(screen.queryByRole('img', { name: /viewer/ })).toBeNull()
  })

  it('shows the card when the viewer fails', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    open('Broken.dxf', 'cad2d')
    expect(await screen.findByRole('heading', { name: 'Preview unavailable' })).toBeInTheDocument()
    expect(screen.getByText('Unexpected end of file')).toBeInTheDocument()
    expect(screen.getByText('DXF file · 2.0 MB')).toBeInTheDocument()
    vi.restoreAllMocks()
  })
})
