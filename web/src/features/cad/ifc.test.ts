// SPDX-License-Identifier: AGPL-3.0-only

import * as THREE from 'three'
import type { IfcAPI } from 'web-ifc'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { disciplineOf } from './disciplines'
import { bindFlyKeys, FlyControls } from './flyControls'
import { IfcContent, sectionPlane } from './ifcContent'
import { parseModel } from './ifcParse'
import { buildGroups, type IfcElement, type IfcModelData } from './mergeIfc'
import { ALL_VISIBLE, visibilityReducer, type Visibility } from './visibility'

vi.mock('web-ifc', () => ({ IFCBUILDINGSTOREY: 1, IFCRELAGGREGATES: 2, IFCRELCONTAINEDINSPATIALSTRUCTURE: 3 }))

// A unit triangle in the XY plane, facing +Z.
const triangle = new Float32Array([0, 0, 0, 0, 0, 1, 1, 0, 0, 0, 0, 1, 0, 1, 0, 0, 0, 1])
const at = (x: number, y = 0, z = 0) => [1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1, 0, x, y, z, 1]
const element = (id: number, type: string, x: number, z = 0, storey = 0, alpha = 1): IfcElement => ({
  id,
  type,
  name: `Element ${id}`,
  discipline: disciplineOf(type),
  storey,
  pieces: [{ vertices: triangle, indices: new Uint32Array([0, 1, 2]), matrix: at(x, 0, z), color: { x: 1, y: 0, z: 0, w: alpha } }],
})
const model = (): IfcModelData => ({
  storeys: ['Level 1', 'Level 2'],
  groups: buildGroups([element(1, 'IFCDUCTSEGMENT', 0), element(2, 'IFCDUCTSEGMENT', 10), element(3, 'IFCWALLSTANDARDCASE', 0, 5), element(4, 'IFCPIPESEGMENT', 20, 0, 1)]),
})
const down = (x: number) => new THREE.Ray(new THREE.Vector3(x + 0.2, 0.2, 20), new THREE.Vector3(0, 0, -1))
const hide = (ids: number[], from: Visibility = ALL_VISIBLE) => visibilityReducer(from, { type: 'hide', ids })
const meshOf = (content: IfcContent, discipline: string) => content.meshes.find((m) => m.data.discipline === discipline)!

describe('disciplines', () => {
  it.each([
    ['Architecture', ['IfcWallStandardCase', 'IFCSLAB', 'IFCDOOR', 'IFCWINDOW', 'IFCROOF']],
    ['Structure', ['IFCCOLUMN', 'IFCBEAM', 'IFCMEMBER', 'IFCRAILING', 'IFCSTAIR', 'IFCFOOTING']],
    ['HVAC', ['IFCDUCTSEGMENT', 'IFCDUCTFITTING', 'IFCAIRTERMINAL', 'IFCUNITARYEQUIPMENT', 'IFCFAN']],
    ['Plumbing', ['IFCPIPESEGMENT', 'IFCPIPEFITTING', 'IFCSANITARYTERMINAL', 'IFCVALVE', 'IFCPUMP', 'IFCTANK', 'IFCHEATEXCHANGER', 'IFCFLOWSTORAGEDEVICE']],
    ['Electrical', ['IFCCABLECARRIERSEGMENT', 'IFCCABLECARRIERFITTING', 'IFCLIGHTFIXTURE', 'IFCELECTRICDISTRIBUTIONBOARD', 'IFCELECTRICAPPLIANCE', 'IFCCABLESEGMENT', 'IFCELECTRICGENERATOR']],
    ['Other', ['IFCFURNISHINGELEMENT']],
  ])('maps the %s types', (discipline, types) => {
    for (const type of types) expect(disciplineOf(type)).toBe(discipline)
  })
})

describe('buildGroups', () => {
  it('bakes placements, offsets indices and keeps each element’s range', () => {
    const [ducts] = buildGroups([element(1, 'IFCDUCTSEGMENT', 0), element(2, 'IFCDUCTSEGMENT', 10)])
    expect(Array.from(ducts.indices)).toEqual([0, 1, 2, 3, 4, 5])
    expect(Array.from(ducts.ids)).toEqual([1, 1, 1, 2, 2, 2])
    expect(ducts.positions[9]).toBe(10)
    expect(ducts.elements[1]).toMatchObject({ id: 2, vertexStart: 3, indexStart: 3, indexCount: 3, box: [10, 0, 0, 11, 1, 0] })
  })

  it('separates disciplines, storeys and see-through geometry', () => {
    const groups = buildGroups([element(1, 'IFCWINDOW', 0, 0, 0, 0.3), element(2, 'IFCSLAB', 0), element(3, 'IFCSLAB', 0, 0, 1), element(4, 'IFCBEAM', 0)])
    expect(groups.map((g) => [g.discipline, g.storey, g.transparent])).toEqual([
      ['Architecture', 0, true],
      ['Architecture', 0, false],
      ['Architecture', 1, false],
      ['Structure', 0, false],
    ])
  })
})

describe('parseModel', () => {
  it('resolves type, name and storey, ordering storeys by elevation', () => {
    const value = (v: unknown) => ({ value: v })
    const stored: Record<number, object> = {
      100: { Name: value('Level 2'), Elevation: value(4) },
      101: { Name: value('Level 1'), Elevation: value(0) },
      200: { RelatingStructure: value(100), RelatedElements: [value(1)] },
      201: { RelatingStructure: value(300), RelatedElements: [value(2)] },
      400: { RelatingObject: value(101), RelatedObjects: [value(300)] },
      1: { Name: value('Duct A') },
      2: { Name: value('Pipe B') },
      3: {},
    }
    const byType: Record<number, number[]> = { 1: [100, 101], 2: [400], 3: [200, 201] }
    const types: Record<number, string> = { 1: 'IfcDuctSegment', 2: 'IfcPipeSegment', 3: 'IfcFan' }
    const api = {
      GetLineIDsWithType: (_: number, t: number) => ({ size: () => byType[t].length, get: (i: number) => byType[t][i] }),
      GetLine: (_: number, id: number) => stored[id],
      GetLineType: (_: number, id: number) => id,
      GetNameFromTypeCode: (code: number) => types[code],
      GetGeometry: () => ({ GetVertexData: () => 0, GetVertexDataSize: () => 18, GetIndexData: () => 0, GetIndexDataSize: () => 3, delete: () => {} }),
      GetVertexArray: () => triangle,
      GetIndexArray: () => new Uint32Array([0, 1, 2]),
      StreamAllMeshes: (_: number, cb: (mesh: unknown) => void) => {
        for (const expressID of [1, 2, 3]) cb({ expressID, geometries: { size: () => 1, get: () => ({ geometryExpressID: 9, flatTransformation: at(0), color: { x: 1, y: 1, z: 1, w: 1 } }) } })
      },
    } as unknown as IfcAPI
    const data = parseModel(api, 0)
    expect(data.storeys).toEqual(['Level 1', 'Level 2', 'Unassigned'])
    const found = data.groups.flatMap((g) => g.elements.map((e) => [e.id, e.type, e.name, g.discipline, g.storey]))
    expect(found).toEqual([
      [1, 'IFCDUCTSEGMENT', 'Duct A', 'HVAC', 1],
      [2, 'IFCPIPESEGMENT', 'Pipe B', 'Plumbing', 0],
      [3, 'IFCFAN', '', 'HVAC', 2],
    ])
  })
})

describe('visibility', () => {
  it('isolates and unhides', () => {
    const isolated = visibilityReducer(ALL_VISIBLE, { type: 'isolate', ids: [2], all: [1, 2, 3] })
    expect([...isolated.hidden]).toEqual([1, 3])
    expect(visibilityReducer(isolated, { type: 'unhideAll' }).hidden.size).toBe(0)
  })

  it('shows one layer only, then all', () => {
    const only = visibilityReducer(ALL_VISIBLE, { type: 'onlyDiscipline', discipline: 'HVAC', all: ['HVAC', 'Plumbing'] })
    expect([...only.offDisciplines]).toEqual(['Plumbing'])
    expect([...visibilityReducer(only, { type: 'onlyStorey', storey: 1, count: 3 }).offStoreys]).toEqual([0, 2])
    expect(visibilityReducer(only, { type: 'showAll' })).toEqual(ALL_VISIBLE)
  })
})

describe('IfcContent', () => {
  it('resolves a ray to the element and stores express IDs per vertex', () => {
    const content = new IfcContent(model())
    expect(content.pick(down(10))?.id).toBe(2)
    expect(content.pick(down(0))?.id).toBe(3)
    expect(content.pick(down(50))).toBeNull()
    expect(Array.from(meshOf(content, 'HVAC').mesh.geometry.getAttribute('expressID').array)).toEqual([1, 1, 1, 2, 2, 2])
  })

  it('flips group visibility for discipline and floor layers', () => {
    const content = new IfcContent(model())
    content.setVisibility(visibilityReducer(ALL_VISIBLE, { type: 'discipline', discipline: 'Architecture', on: false }))
    expect(meshOf(content, 'Architecture').mesh.visible).toBe(false)
    expect(meshOf(content, 'HVAC').mesh.visible).toBe(true)
    expect(content.pick(down(0))?.id).toBe(1)
    content.setVisibility(visibilityReducer(ALL_VISIBLE, { type: 'storey', storey: 1, on: false }))
    expect(meshOf(content, 'Plumbing').mesh.visible).toBe(false)
    expect(meshOf(content, 'Architecture').mesh.visible).toBe(true)
  })

  it('rebuilds only the group that lost an element, and restores it', () => {
    const content = new IfcContent(model())
    const ducts = meshOf(content, 'HVAC').mesh.geometry
    const walls = meshOf(content, 'Architecture').mesh.geometry
    const untouched = walls.getIndex()!.version
    content.setVisibility(hide([1]))
    expect(ducts.drawRange.count).toBe(3)
    expect(Array.from(ducts.getIndex()!.array.slice(0, 3))).toEqual([3, 4, 5])
    expect(walls.getIndex()!.version).toBe(untouched)
    expect(content.pick(down(0))?.id).toBe(3)
    content.setVisibility(ALL_VISIBLE)
    expect(ducts.drawRange.count).toBe(6)
    expect(Array.from(ducts.getIndex()!.array)).toEqual([0, 1, 2, 3, 4, 5])
  })

  it('highlights the selection from a copy and drops it once hidden', () => {
    const content = new IfcContent(model())
    content.highlight('select', [2])
    const [fill] = content.overlay.children[0].children as THREE.Mesh[]
    expect(fill.geometry.getAttribute('position').getX(0)).toBe(10)
    content.setVisibility(hide([2]))
    expect(content.overlay.children[0].children).toHaveLength(0)
  })

  it('ghosts in X-ray and then prefers what is behind the architecture', () => {
    const content = new IfcContent(model())
    content.setXray(true)
    const { material } = meshOf(content, 'Architecture').mesh
    expect(material).toMatchObject({ transparent: true, depthWrite: false })
    expect(material.opacity).toBeLessThan(0.3)
    expect(content.pick(down(0))?.id).toBe(1)
    content.setXray(false)
    expect(material).toMatchObject({ transparent: false, depthWrite: true, opacity: 1 })
  })

  it('cuts with a section plane that can be flipped, and picks only what is left', () => {
    const content = new IfcContent(model())
    content.setSection(sectionPlane(content.box, 'z', 0.5, false))
    expect(meshOf(content, 'HVAC').mesh.material.clippingPlanes).toHaveLength(1)
    expect(content.pick(down(0))?.id).toBe(1)
    content.setSection(sectionPlane(content.box, 'z', 0.5, true))
    expect(content.pick(down(0))?.id).toBe(3)
    expect(content.pick(down(10))).toBeNull()
    content.setSection(null)
    expect(meshOf(content, 'HVAC').mesh.material.clippingPlanes).toHaveLength(0)
  })
})

describe('fly camera', () => {
  let unbind = () => {}
  afterEach(() => {
    unbind()
    document.body.innerHTML = ''
  })

  const setup = () => {
    const camera = new THREE.PerspectiveCamera()
    const fly = new FlyControls(camera, 2)
    fly.sync()
    const scope = document.body.appendChild(document.createElement('div'))
    const active = vi.fn()
    unbind = bindFlyKeys(fly, scope, () => true, active)
    const key = (type: string, code: string, target: Element = scope) => target.dispatchEvent(new KeyboardEvent(type, { code, bubbles: true }))
    /** Holds a key for a second of frames, then lets the camera settle. */
    const hold = (code: string) => {
      key('keydown', code)
      for (let i = 0; i < 60; i++) fly.update(1 / 60)
      key('keyup', code)
      for (let i = 0; i < 60; i++) fly.update(1 / 60)
    }
    return { camera, fly, scope, active, key, hold }
  }

  it.each([
    ['KeyW', 'z', -1],
    ['KeyS', 'z', 1],
    ['KeyA', 'x', -1],
    ['KeyD', 'x', 1],
    ['Space', 'y', 1],
    ['KeyE', 'y', 1],
    ['KeyQ', 'y', -1],
    ['ControlLeft', 'y', -1],
  ] as const)('%s moves along %s', (code, axis, sign) => {
    const { camera, fly, hold } = setup()
    hold(code)
    expect(Math.sign(camera.position[axis])).toBe(sign)
    expect(Math.abs(camera.position[axis])).toBeGreaterThan(1.5)
    expect(fly.active).toBe(false)
  })

  it('sprints with Shift', () => {
    const { camera, key, hold } = setup()
    key('keydown', 'ShiftLeft')
    hold('KeyW')
    expect(camera.position.z).toBeLessThan(-4)
  })

  it('turns in place with the mouse and arrows, about the vertical axis, with pitch clamped', () => {
    const { camera, fly, hold } = setup()
    camera.position.set(3, 1, 2)
    fly.mouse(-700, -450)
    for (let i = 0; i < 4; i++) fly.mouse(Math.PI / 8 / 0.0025, 0)
    const ahead = () => new THREE.Vector3(0, 0, -1).applyQuaternion(camera.quaternion)
    expect(ahead().x).toBeCloseTo(1)
    hold('ArrowLeft')
    expect(ahead().z).not.toBeCloseTo(0)
    expect(ahead().y).toBeCloseTo(0)
    for (let i = 0; i < 9; i++) fly.mouse(0, -200)
    expect(THREE.MathUtils.radToDeg(Math.asin(ahead().y))).toBeCloseTo(89)
    expect(camera.position.toArray()).toEqual([3, 1, 2])
  })

  it('ignores keys from elsewhere and leaves Space to a focused button', () => {
    const { fly, scope, key, active } = setup()
    const outside = document.body.appendChild(document.createElement('input'))
    const button = scope.appendChild(document.createElement('button'))
    key('keydown', 'KeyW', outside)
    key('keydown', 'Space', button)
    expect(active).not.toHaveBeenCalled()
    key('keydown', 'KeyW', button)
    expect(fly.active).toBe(true)
  })
})
