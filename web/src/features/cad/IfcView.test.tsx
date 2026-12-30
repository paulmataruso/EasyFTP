// SPDX-License-Identifier: AGPL-3.0-only

import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { node } from '../../test/helpers'
import type { Node } from '../files/format'
import { IfcContent } from './ifcContent'
import type { ViewerEvents } from './ifcViewer'
import IfcView from './IfcView'
import { buildGroups, type IfcElement, type IfcModelData } from './mergeIfc'
import type { Visibility } from './visibility'

const viewer = vi.hoisted(() => ({
  events: null as ViewerEvents | null,
  setVisibility: vi.fn(),
  setSelection: vi.fn(),
  setXray: vi.fn(),
  setSection: vi.fn(),
  setMode: vi.fn(),
  toggleMouseLook: vi.fn(),
  view: vi.fn(),
  fit: vi.fn(),
  lookAt: vi.fn(),
  zoom: vi.fn(),
  dispose: vi.fn(),
}))
vi.mock('./ifcViewer', () => ({
  createIfcViewer: (_: HTMLElement, data: IfcModelData, events: ViewerEvents) => {
    viewer.events = events
    return { ...viewer, content: new IfcContent(data) }
  },
}))

const triangle = new Float32Array([0, 0, 0, 0, 0, 1, 1, 0, 0, 0, 0, 1, 0, 1, 0, 0, 0, 1])
const element = (id: number, discipline: IfcElement['discipline'], type: string, storey: number): IfcElement => ({
  id,
  type,
  name: `Item ${id}`,
  discipline,
  storey,
  pieces: [{ vertices: triangle, indices: new Uint32Array([0, 1, 2]), matrix: [1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1], color: { x: 1, y: 1, z: 1, w: 1 } }],
})

const visibility = () => viewer.setVisibility.mock.lastCall![0] as Visibility
const selection = () => viewer.setSelection.mock.lastCall![0] as number[]
const pick = (id: number | null) => act(() => viewer.events!.onPick(id, false))
const click = (name: string | RegExp, within_: HTMLElement = document.body) => fireEvent.click(within(within_).getByRole('button', { name }))

beforeEach(() => {
  vi.stubGlobal('fetch', vi.fn(async () => new Response('ISO-10303-21;')))
  vi.stubGlobal(
    'Worker',
    class {
      onmessage: ((e: { data: unknown }) => void) | null = null
      terminate = () => {}
      postMessage() {
        const groups = buildGroups([element(7, 'HVAC', 'IFCFAN', 0), element(8, 'Plumbing', 'IFCPIPESEGMENT', 1), element(9, 'HVAC', 'IFCDUCTSEGMENT', 1)])
        queueMicrotask(() => this.onmessage?.({ data: { model: { storeys: ['Level 1', 'Level 2'], groups } } }))
      }
    },
  )
})
afterEach(() => vi.unstubAllGlobals())

async function open() {
  const rendered = render(<IfcView node={node({ name: 'tower.ifc' }) as unknown as Node} projectId="p" url="/x" />)
  await waitFor(() => expect(screen.getByRole('group', { name: 'Layers' })).toBeInTheDocument())
  return rendered
}

describe('IfcView', () => {
  it('lists layers with counts, toggles them and isolates one', async () => {
    const { unmount } = await open()
    const layers = screen.getByRole('group', { name: 'Layers' })
    expect(within(layers).getByRole('checkbox', { name: 'HVAC' }).closest('.cad__layer')).toHaveTextContent('2')
    fireEvent.click(within(layers).getByRole('checkbox', { name: 'HVAC' }))
    expect([...visibility().offDisciplines]).toEqual(['HVAC'])
    click('Show only Level 2', layers)
    expect([...visibility().offStoreys]).toEqual([0])
    click('Show all', layers)
    expect(visibility().offDisciplines.size + visibility().offStoreys.size).toBe(0)
    unmount()
    expect(viewer.dispose).toHaveBeenCalled()
  })

  it('shows the picked element’s properties and hides, isolates and unhides it', async () => {
    await open()
    pick(8)
    const panel = screen.getByRole('group', { name: 'Selection' })
    for (const text of ['IFCPIPESEGMENT', 'Plumbing', 'Level 2', '8']) expect(within(panel).getByText(text)).toBeInTheDocument()
    expect(selection()).toEqual([8])
    click('Isolate', panel)
    expect([...visibility().hidden].sort()).toEqual([7, 9])
    expect(viewer.lookAt).toHaveBeenCalledWith([8])
    click('Unhide all', panel)
    expect(visibility().hidden.size).toBe(0)
    click('Hide', panel)
    expect([...visibility().hidden]).toEqual([8])
    expect(selection()).toEqual([])
  })

  it('offers the actions on right-click and clears the selection with Esc', async () => {
    await open()
    act(() => viewer.events!.onContextMenu(7, 10, 10))
    fireEvent.click(screen.getByRole('menuitem', { name: /Hide others/ }))
    expect([...visibility().hidden].sort()).toEqual([8, 9])
    fireEvent.keyDown(screen.getByRole('group', { name: 'Building model tower.ifc' }), { key: 'Escape' })
    expect(selection()).toEqual([])
  })

  it('switches modes, shows the matching controls legend and resets', async () => {
    await open()
    const view = screen.getByRole('group', { name: 'Building model tower.ifc' })
    expect(view).toHaveFocus()
    expect(screen.getByRole('group', { name: 'Controls' })).toHaveTextContent('Orbit controls')
    fireEvent.keyDown(view, { key: 'w', code: 'KeyW' })
    expect(viewer.setMode).toHaveBeenLastCalledWith('fly')
    expect(screen.getByRole('group', { name: 'Controls' })).toHaveTextContent('W A S D')
    click('X-ray')
    click('Section')
    click('Flip')
    expect(viewer.setXray).toHaveBeenLastCalledWith(true)
    expect(viewer.setSection).toHaveBeenLastCalledWith({ axis: 'y', at: 0.5, flip: true })
    fireEvent.change(screen.getByRole('slider', { name: 'Cut position' }), { target: { value: '0.25' } })
    expect(viewer.setSection).toHaveBeenLastCalledWith({ axis: 'y', at: 0.25, flip: true })
    click('Reset')
    expect(viewer.setXray).toHaveBeenLastCalledWith(false)
    expect(viewer.setSection).toHaveBeenLastCalledWith(null)
    expect(viewer.setMode).toHaveBeenLastCalledWith('orbit')
    expect(viewer.fit).toHaveBeenCalled()
  })
})
