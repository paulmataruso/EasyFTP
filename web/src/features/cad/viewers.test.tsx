// SPDX-License-Identifier: AGPL-3.0-only

import { act, render, screen, waitFor } from '@testing-library/react'
import { Component, type ReactNode } from 'react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { node } from '../../test/helpers'
import type { Node } from '../files/format'
import DxfView from './DxfView'
import { mergeByColor } from './mergeIfc'
import MeshView from './MeshView'
import { geometryBudget } from './parts'
import { runMeshWorker, WORKER_TIMEOUT_MS } from './runWorker'

const dxf = vi.hoisted(() => ({ load: vi.fn<(params: { url: string; fonts: string[] }) => Promise<void>>(async () => {}), destroy: vi.fn(), loseContext: vi.fn() }))
vi.mock('dxf-viewer', () => ({
  DxfViewer: class {
    constructor(container: HTMLElement) {
      container.appendChild(document.createElement('canvas'))
    }
    HasRenderer = () => true
    Load = dxf.load
    GetLayers = () => [{ name: 'WALLS', displayName: 'Walls', visible: true }]
    Destroy = dxf.destroy
    GetRenderer = () => ({ forceContextLoss: dxf.loseContext })
  },
}))

const scene = vi.hoisted(() => ({ setObject: vi.fn(), dispose: vi.fn() }))
vi.mock('./scene', () => ({
  createScene: (container: HTMLElement) => {
    container.appendChild(document.createElement('canvas'))
    return { ...scene, fit: vi.fn(), zoom: vi.fn() }
  },
}))

afterEach(() => vi.unstubAllGlobals())

const file = (name: string) => node({ name, path: `/${name}` }) as unknown as Node
const URL_ = '/api/v1/files/x/preview?rev=1'

const stubBytes = (bytes: string) => {
  const fetch = vi.fn(async () => new Response(bytes))
  vi.stubGlobal('fetch', fetch)
  return fetch
}

describe('DxfView', () => {
  it('hands the preview URL and a font to the viewer, mounts a canvas and cleans up', async () => {
    const { unmount } = render(<DxfView node={file('plan.dxf')} projectId="p" url={URL_} />)
    expect(screen.getByRole('group', { name: 'Drawing plan.dxf' }).querySelector('canvas')).not.toBeNull()
    expect(await screen.findByRole('button', { name: 'Layers (1)' })).toBeInTheDocument()
    expect(dxf.load.mock.calls[0][0]).toMatchObject({ url: URL_, fonts: [expect.stringContaining('LiberationSans')] })
    unmount()
    expect(dxf.destroy).toHaveBeenCalled()
    expect(dxf.loseContext).toHaveBeenCalled()
  })

  it('destroys a viewer that never finishes loading and reports it', async () => {
    vi.useFakeTimers()
    vi.spyOn(console, 'error').mockImplementation(() => {})
    dxf.load.mockImplementationOnce(() => new Promise<void>(() => {}))
    dxf.destroy.mockClear()
    const caught = vi.fn()
    class Boundary extends Component<{ children: ReactNode }, { failed: boolean }> {
      state = { failed: false }
      static getDerivedStateFromError() {
        return { failed: true }
      }
      componentDidCatch(error: Error) {
        caught(error.message)
      }
      render() {
        return this.state.failed ? null : this.props.children
      }
    }
    render(
      <Boundary>
        <DxfView node={file('bomb.dxf')} projectId="p" url={URL_} />
      </Boundary>,
    )
    await act(() => vi.advanceTimersByTimeAsync(WORKER_TIMEOUT_MS))
    expect(dxf.destroy).toHaveBeenCalled()
    expect(caught).toHaveBeenCalledWith('The file took too long to process.')
    vi.useRealTimers()
    vi.restoreAllMocks()
  })
})

describe('MeshView', () => {
  it('fetches an STL, parses it into the scene and mounts a canvas', async () => {
    const fetch = stubBytes('solid a\nfacet normal 0 0 1\nouter loop\nvertex 0 0 0\nvertex 1 0 0\nvertex 0 1 0\nendloop\nendfacet\nendsolid a\n')
    const { unmount } = render(<MeshView node={file('part.stl')} projectId="p" url={URL_} />)
    expect(screen.getByRole('group', { name: '3D model part.stl' }).querySelector('canvas')).not.toBeNull()
    await waitFor(() => expect(scene.setObject).toHaveBeenCalled())
    expect(fetch).toHaveBeenCalledWith(URL_, expect.objectContaining({ credentials: 'include' }))
    unmount()
    expect(scene.dispose).toHaveBeenCalled()
  })

  it('transfers the STEP bytes to the worker and terminates it', async () => {
    stubBytes('ISO-10303-21;')
    const sent: { message: { buffer: ArrayBuffer; format: string }; transfer: unknown[] }[] = []
    const terminate = vi.fn()
    vi.stubGlobal(
      'Worker',
      class {
        onmessage: ((e: { data: unknown }) => void) | null = null
        terminate = terminate
        postMessage(message: { buffer: ArrayBuffer; format: string }, transfer: unknown[]) {
          sent.push({ message, transfer })
          queueMicrotask(() => this.onmessage?.({ data: { parts: [{ positions: new Float32Array([0, 0, 0, 1, 0, 0, 0, 1, 0]) }] } }))
        }
      },
    )
    scene.setObject.mockClear()
    render(<MeshView node={file('part.stp')} projectId="p" url={URL_} />)
    await waitFor(() => expect(scene.setObject).toHaveBeenCalled())
    expect(sent[0].message.format).toBe('step')
    expect(sent[0].message.buffer.byteLength).toBe(13)
    expect(sent[0].transfer).toEqual([sent[0].message.buffer])
    expect(terminate).toHaveBeenCalled()
  })
})

describe('mergeByColor', () => {
  it('applies placements and offsets indices within one colour', () => {
    const vertices = new Float32Array([0, 0, 0, 0, 0, 1, 1, 0, 0, 0, 0, 1, 0, 1, 0, 0, 0, 1])
    const at = (x: number) => ({ vertices, indices: new Uint32Array([0, 1, 2]), matrix: [1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1, 0, x, 0, 0, 1], color: { x: 1, y: 0, z: 0, w: 1 } })
    const [part, ...rest] = mergeByColor([at(0), at(10)])
    expect(rest).toHaveLength(0)
    expect(Array.from(part.indices!)).toEqual([0, 1, 2, 3, 4, 5])
    expect(part.positions[9]).toBe(10)
  })
})

describe('limits', () => {
  it('terminates a mesh worker that runs too long', async () => {
    vi.useFakeTimers()
    const worker = { terminate: vi.fn(), postMessage: vi.fn() } as unknown as Worker
    const result = expect(runMeshWorker(worker, { buffer: new ArrayBuffer(1) }, new AbortController().signal)).rejects.toThrow('too long')
    await vi.advanceTimersByTimeAsync(WORKER_TIMEOUT_MS)
    await result
    expect(worker.terminate).toHaveBeenCalled()
    vi.useRealTimers()
  })

  it('stops a model that exceeds the vertex or index budget', () => {
    const spend = geometryBudget(10, 30)
    spend(10, 30)
    expect(() => spend(1, 0)).toThrow('too large')
    expect(() => geometryBudget(10, 30)(1, 31)).toThrow('too large')
  })
})
