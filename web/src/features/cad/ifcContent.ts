// SPDX-License-Identifier: AGPL-3.0-only

// The three.js objects of a BIM model: everything that needs no WebGL context.
import * as THREE from 'three'
import type { Discipline } from './disciplines'
import type { ElementRange, IfcGroup, IfcModelData } from './mergeIfc'
import { keptIndices, layerOn, type Visibility } from './visibility'

export interface ElementInfo {
  id: number
  type: string
  name: string
  discipline: Discipline
  storey: number
}

interface Part {
  group: IfcGroup
  range: ElementRange
}

interface GroupMesh {
  data: IfcGroup
  mesh: THREE.Mesh<THREE.BufferGeometry, THREE.MeshStandardMaterial>
  /** Which of the group's elements the index buffer currently leaves out. */
  omitted: string
}

const XRAY_OPACITY = 0.12

export class IfcContent {
  readonly root = new THREE.Group()
  /** Hover and selection highlights: never picked. */
  readonly overlay = new THREE.Group()
  readonly box = new THREE.Box3()
  readonly elements = new Map<number, ElementInfo>()
  readonly meshes: GroupMesh[]
  private parts = new Map<number, Part[]>()
  private visibility: Visibility | null = null
  private planes: THREE.Plane[] = []
  private xray = false
  private highlights = new Map<'hover' | 'select', THREE.Group>()
  private highlighted = new Map<'hover' | 'select', number[]>()

  constructor(
    readonly data: IfcModelData,
    private color = new THREE.Color(0x2563eb),
  ) {
    this.meshes = data.groups.map((group) => {
      const geometry = new THREE.BufferGeometry()
      geometry.setAttribute('position', new THREE.BufferAttribute(group.positions, 3))
      geometry.setAttribute('normal', new THREE.BufferAttribute(group.normals, 3, true))
      geometry.setAttribute('color', new THREE.BufferAttribute(group.colors, 4, true))
      geometry.setAttribute('expressID', new THREE.BufferAttribute(group.ids, 1))
      geometry.setIndex(new THREE.BufferAttribute(group.indices, 1))
      const material = new THREE.MeshStandardMaterial({ vertexColors: true, metalness: 0.1, roughness: 0.7, side: THREE.DoubleSide })
      material.transparent = group.transparent
      material.depthWrite = !group.transparent
      const mesh = new THREE.Mesh(geometry, material)
      this.root.add(mesh)
      for (const range of group.elements) {
        const { id, type, name } = range
        this.elements.set(id, { id, type, name, discipline: group.discipline, storey: group.storey })
        const parts = this.parts.get(id)
        if (parts) parts.push({ group, range })
        else this.parts.set(id, [{ group, range }])
        this.box.expandByPoint(new THREE.Vector3().fromArray(range.box, 0))
        this.box.expandByPoint(new THREE.Vector3().fromArray(range.box, 3))
      }
      geometry.computeBoundingSphere()
      return { data: group, mesh, omitted: '' }
    })
  }

  isVisible(id: number) {
    const e = this.elements.get(id)
    const v = this.visibility
    return !!e && (!v || (layerOn(v, e.discipline, e.storey) && !v.hidden.has(id)))
  }

  /** Layers flip `visible`; per-element hiding rewrites only the index buffers that changed. */
  setVisibility(visibility: Visibility) {
    this.visibility = visibility
    for (const entry of this.meshes) {
      const { data, mesh } = entry
      mesh.visible = layerOn(visibility, data.discipline, data.storey)
      const omitted = data.elements.flatMap((e, i) => (visibility.hidden.has(e.id) ? [i] : [])).join()
      if (omitted === entry.omitted) continue
      entry.omitted = omitted
      const index = mesh.geometry.getIndex()!
      // Hiding rewrites the drawn indices, so the first time the group keeps a whole copy to work from.
      if (index.array === data.indices) data.indices = data.indices.slice()
      mesh.geometry.setDrawRange(0, keptIndices(data, visibility.hidden, index.array as Uint32Array))
      index.needsUpdate = true
    }
    this.refresh()
  }

  setXray(on: boolean) {
    this.xray = on
    for (const { data, mesh } of this.meshes) {
      const m = mesh.material
      m.transparent = on || data.transparent
      m.opacity = on ? (data.transparent ? XRAY_OPACITY * 3 : XRAY_OPACITY) : 1
      m.depthWrite = !m.transparent
      m.needsUpdate = true
    }
    this.refresh()
  }

  /** Keeps the side the plane's normal points to; null removes the cut. */
  setSection(plane: THREE.Plane | null) {
    this.planes = plane ? [plane] : []
    const apply = (o: THREE.Object3D) => {
      const material = (o as THREE.Mesh).material as THREE.Material | undefined
      if (material) material.clippingPlanes = this.planes
    }
    this.root.traverse(apply)
    this.overlay.traverse(apply)
  }

  private refresh() {
    for (const [kind, ids] of this.highlighted) this.highlight(kind, ids)
  }

  /** Rebuilds one highlight from the elements' own triangles (copies, so disposing it leaves the model's buffers). */
  highlight(kind: 'hover' | 'select', ids: readonly number[]) {
    this.highlighted.set(kind, [...ids])
    const old = this.highlights.get(kind)
    if (old) {
      this.overlay.remove(old)
      dispose(old)
    }
    const next = new THREE.Group()
    const select = kind === 'select'
    const depthTest = !(this.xray && select)
    for (const id of ids) {
      if (!this.isVisible(id)) continue
      for (const { group, range } of this.parts.get(id) ?? []) {
        const geometry = new THREE.BufferGeometry()
        geometry.setAttribute('position', new THREE.BufferAttribute(group.positions.slice(range.vertexStart * 3, (range.vertexStart + range.vertexCount) * 3), 3))
        const indices = group.indices.slice(range.indexStart, range.indexStart + range.indexCount)
        for (let i = 0; i < indices.length; i++) indices[i] -= range.vertexStart
        geometry.setIndex(new THREE.BufferAttribute(indices, 1))
        const fill = new THREE.MeshBasicMaterial({
          color: this.color,
          side: THREE.DoubleSide,
          transparent: true,
          opacity: select ? 0.85 : 0.3,
          depthWrite: false,
          depthTest,
          polygonOffset: true,
          polygonOffsetFactor: -2,
          polygonOffsetUnits: -2,
          clippingPlanes: this.planes,
        })
        const mesh = new THREE.Mesh(geometry, fill)
        const outline = new THREE.LineSegments(new THREE.EdgesGeometry(geometry, 30), new THREE.LineBasicMaterial({ color: this.color, depthTest, clippingPlanes: this.planes }))
        mesh.renderOrder = outline.renderOrder = select ? 2 : 1
        next.add(mesh, outline)
      }
    }
    this.highlights.set(kind, next)
    this.overlay.add(next)
  }

  /**
   * The nearest visible element along the ray. Element boxes are tested first and triangles only inside the
   * ones hit, so hovering stays cheap on a model with millions of triangles. In X-ray the ghosted
   * architecture is picked only when nothing else lies on the ray.
   */
  pick(ray: THREE.Ray): { id: number; distance: number; point: THREE.Vector3 } | null {
    const box = new THREE.Box3()
    const hit = new THREE.Vector3()
    const candidates: { group: IfcGroup; range: ElementRange; near: number; last: boolean }[] = []
    for (const { data, mesh } of this.meshes) {
      if (!mesh.visible) continue
      const last = this.xray && data.discipline === 'Architecture'
      for (const range of data.elements) {
        if (this.visibility?.hidden.has(range.id)) continue
        box.min.fromArray(range.box, 0)
        box.max.fromArray(range.box, 3)
        if (!ray.intersectBox(box, hit)) continue
        candidates.push({ group: data, range, near: box.containsPoint(ray.origin) ? 0 : ray.origin.distanceTo(hit), last })
      }
    }
    candidates.sort((a, b) => Number(a.last) - Number(b.last) || a.near - b.near)
    const [a, b, c, point] = [new THREE.Vector3(), new THREE.Vector3(), new THREE.Vector3(), new THREE.Vector3()]
    let best: { id: number; distance: number; point: THREE.Vector3; last: boolean } | null = null
    for (const { group, range, near, last } of candidates) {
      if (best && (last !== best.last || near > best.distance)) break
      const { positions: p, indices: ix } = group
      for (let i = range.indexStart; i < range.indexStart + range.indexCount; i += 3) {
        a.fromArray(p, ix[i] * 3)
        b.fromArray(p, ix[i + 1] * 3)
        c.fromArray(p, ix[i + 2] * 3)
        if (!ray.intersectTriangle(a, b, c, false, point)) continue
        if (this.planes.some((plane) => plane.distanceToPoint(point) < 0)) continue
        const distance = ray.origin.distanceTo(point)
        if (!best || distance < best.distance) best = { id: range.id, distance, point: point.clone(), last }
      }
    }
    return best && { id: best.id, distance: best.distance, point: best.point }
  }

  boxOf(ids: readonly number[]) {
    const box = new THREE.Box3()
    for (const id of ids)
      for (const { range } of this.parts.get(id) ?? []) {
        box.expandByPoint(new THREE.Vector3().fromArray(range.box, 0))
        box.expandByPoint(new THREE.Vector3().fromArray(range.box, 3))
      }
    return box
  }

  dispose() {
    dispose(this.root)
    dispose(this.overlay)
    this.parts.clear()
    this.highlighted.clear()
  }
}

function dispose(object: THREE.Object3D) {
  object.traverse((o) => {
    const mesh = o as THREE.Mesh
    mesh.geometry?.dispose()
    ;(mesh.material as THREE.Material | undefined)?.dispose()
  })
}

export type SectionAxis = 'x' | 'y' | 'z'

/** A cut across the model: `at` runs 0 to 1 along the axis; unflipped keeps the lower side. */
export function sectionPlane(box: THREE.Box3, axis: SectionAxis, at: number, flip: boolean) {
  const normal = new THREE.Vector3()
  normal[axis] = flip ? 1 : -1
  const position = THREE.MathUtils.lerp(box.min[axis], box.max[axis], at)
  return new THREE.Plane(normal, flip ? -position : position)
}
