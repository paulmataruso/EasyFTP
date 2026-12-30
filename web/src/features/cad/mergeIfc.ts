// SPDX-License-Identifier: AGPL-3.0-only

import type { Discipline } from './disciplines'

export interface IfcPiece {
  /** Interleaved x, y, z, nx, ny, nz. */
  vertices: Float32Array
  indices: Uint32Array
  /** Column-major 4×4 placement. */
  matrix: number[]
  color: { x: number; y: number; z: number; w: number }
}

export interface IfcElement {
  id: number
  type: string
  name: string
  discipline: Discipline
  /** Index into the model's storey names. */
  storey: number
  pieces: IfcPiece[]
}

/** One element's slice of a group's buffers: what hiding, highlighting and picking work from. */
export interface ElementRange {
  id: number
  type: string
  name: string
  vertexStart: number
  vertexCount: number
  indexStart: number
  indexCount: number
  /** minX, minY, minZ, maxX, maxY, maxZ. */
  box: number[]
}

/** One draw call: all elements of one discipline on one storey (opaque and see-through separately). */
export interface IfcGroup {
  discipline: Discipline
  storey: number
  transparent: boolean
  positions: Float32Array
  /** Normalised. */
  normals: Int16Array
  /** Linear RGBA, normalised. */
  colors: Uint16Array
  /** Express ID of the element each vertex belongs to. */
  ids: Uint32Array
  indices: Uint32Array
  elements: ElementRange[]
}

export interface IfcModelData {
  storeys: string[]
  groups: IfcGroup[]
}

const linear = (c: number) => (c <= 0.04045 ? c / 12.92 : Math.pow((c + 0.055) / 1.055, 2.4))

/**
 * Bakes each placement into its vertices and packs elements into groups, each element contiguous.
 * Consumes the elements' pieces, so the copies can be collected while the groups are built.
 */
export function buildGroups(elements: IfcElement[]): IfcGroup[] {
  const buckets = new Map<string, { transparent: boolean; items: { element: IfcElement; pieces: IfcPiece[] }[] }>()
  for (const element of elements) {
    for (const transparent of [false, true]) {
      const pieces = element.pieces.filter((p) => p.color.w < 1 === transparent)
      if (!pieces.length) continue
      const key = `${element.discipline}|${element.storey}|${transparent}`
      let bucket = buckets.get(key)
      if (!bucket) buckets.set(key, (bucket = { transparent, items: [] }))
      bucket.items.push({ element, pieces })
    }
    element.pieces = []
  }
  return [...buckets.values()].map(({ transparent, items }) => {
    let vertexCount = 0
    let indexCount = 0
    for (const { pieces } of items)
      for (const p of pieces) {
        vertexCount += p.vertices.length / 6
        indexCount += p.indices.length
      }
    const positions = new Float32Array(vertexCount * 3)
    const normals = new Int16Array(vertexCount * 3)
    const colors = new Uint16Array(vertexCount * 4)
    const ids = new Uint32Array(vertexCount)
    const indices = new Uint32Array(indexCount)
    let base = 0
    let at = 0
    const ranges = items.map(({ element, pieces }) => {
      const vertexStart = base
      const indexStart = at
      const box = [Infinity, Infinity, Infinity, -Infinity, -Infinity, -Infinity]
      for (const { vertices: v, indices: ix, matrix: m, color } of pieces) {
        const rgba = [linear(color.x), linear(color.y), linear(color.z), color.w].map((c) => Math.round(Math.min(1, Math.max(0, c)) * 65535))
        for (let i = 0; i < v.length; i += 6) {
          const vertex = base + i / 6
          const o = vertex * 3
          for (let d = 0; d < 3; d++) {
            const p = m[d] * v[i] + m[4 + d] * v[i + 1] + m[8 + d] * v[i + 2] + m[12 + d]
            positions[o + d] = p
            box[d] = Math.min(box[d], p)
            box[3 + d] = Math.max(box[3 + d], p)
          }
          // Placements are rigid or uniformly scaled, so the rotation part and a renormalise are enough.
          const nx = m[0] * v[i + 3] + m[4] * v[i + 4] + m[8] * v[i + 5]
          const ny = m[1] * v[i + 3] + m[5] * v[i + 4] + m[9] * v[i + 5]
          const nz = m[2] * v[i + 3] + m[6] * v[i + 4] + m[10] * v[i + 5]
          const scale = 32767 / (Math.hypot(nx, ny, nz) || 1)
          normals[o] = nx * scale
          normals[o + 1] = ny * scale
          normals[o + 2] = nz * scale
          colors.set(rgba, vertex * 4)
          ids[vertex] = element.id
        }
        for (let i = 0; i < ix.length; i++) indices[at++] = ix[i] + base
        base += v.length / 6
      }
      // Copied into the group, so a large model is not held twice.
      pieces.length = 0
      const { id, type, name } = element
      return { id, type, name, vertexStart, vertexCount: base - vertexStart, indexStart, indexCount: at - indexStart, box }
    })
    const { discipline, storey } = items[0].element
    return { discipline, storey, transparent, positions, normals, colors, ids, indices, elements: ranges }
  })
}

export const groupBuffers = (groups: IfcGroup[]): ArrayBuffer[] =>
  groups.flatMap((g) => [g.positions, g.normals, g.colors, g.ids, g.indices].map((a) => a.buffer as ArrayBuffer))
