// SPDX-License-Identifier: AGPL-3.0-only

import { geometryBudget, type MeshPart } from './parts'

export interface IfcPiece {
  /** Interleaved x, y, z, nx, ny, nz. */
  vertices: Float32Array
  indices: Uint32Array
  /** Column-major 4×4 placement. */
  matrix: number[]
  color: { x: number; y: number; z: number; w: number }
}

/** Bakes each placement into its vertices and merges by colour: a building is thousands of pieces, a handful of colours. */
export function mergeByColor(pieces: IfcPiece[]): MeshPart[] {
  const groups = new Map<string, IfcPiece[]>()
  const spend = geometryBudget()
  for (const piece of pieces) {
    spend(piece.vertices.length / 6, piece.indices.length)
    const { x, y, z, w } = piece.color
    const key = `${x},${y},${z},${w}`
    const group = groups.get(key)
    if (group) group.push(piece)
    else groups.set(key, [piece])
  }
  return [...groups.values()].map((group) => {
    const vertexCount = group.reduce((n, p) => n + p.vertices.length / 6, 0)
    const positions = new Float32Array(vertexCount * 3)
    const normals = new Float32Array(vertexCount * 3)
    const indices = new Uint32Array(group.reduce((n, p) => n + p.indices.length, 0))
    let base = 0
    let at = 0
    for (const { vertices: v, indices: ix, matrix: m } of group) {
      for (let i = 0; i < v.length; i += 6) {
        const o = (base + i / 6) * 3
        positions[o] = m[0] * v[i] + m[4] * v[i + 1] + m[8] * v[i + 2] + m[12]
        positions[o + 1] = m[1] * v[i] + m[5] * v[i + 1] + m[9] * v[i + 2] + m[13]
        positions[o + 2] = m[2] * v[i] + m[6] * v[i + 1] + m[10] * v[i + 2] + m[14]
        // Placements are rigid or uniformly scaled, so the rotation part and a renormalise are enough.
        const nx = m[0] * v[i + 3] + m[4] * v[i + 4] + m[8] * v[i + 5]
        const ny = m[1] * v[i + 3] + m[5] * v[i + 4] + m[9] * v[i + 5]
        const nz = m[2] * v[i + 3] + m[6] * v[i + 4] + m[10] * v[i + 5]
        const length = Math.hypot(nx, ny, nz) || 1
        normals[o] = nx / length
        normals[o + 1] = ny / length
        normals[o + 2] = nz / length
      }
      for (let i = 0; i < ix.length; i++) indices[at++] = ix[i] + base
      base += v.length / 6
    }
    const { x, y, z, w } = group[0].color
    return { positions, normals, indices, color: [x, y, z], opacity: w }
  })
}
