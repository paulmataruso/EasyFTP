// SPDX-License-Identifier: AGPL-3.0-only

/** One drawable piece of a model, as the CAD workers return it. Plain data, so workers need no three.js. */
export interface MeshPart {
  positions: Float32Array
  normals?: Float32Array
  indices?: Uint32Array
  /** RGB, 0 to 1. */
  color?: [number, number, number]
  opacity?: number
}

export type WorkerReply = { parts: MeshPart[] } | { error: string }

/** Most vertices (and three times as many indices) one model may have: more would take gigabytes. */
export const MAX_VERTICES = 20_000_000
export const MAX_INDICES = 60_000_000

/** A running total over the pieces of a model; call before allocating each piece. */
export function geometryBudget(maxVertices = MAX_VERTICES, maxIndices = MAX_INDICES) {
  let vertices = 0
  let indices = 0
  return (v: number, i: number) => {
    vertices += v
    indices += i
    if (vertices > maxVertices || indices > maxIndices) throw new Error('The model is too large to preview.')
  }
}

export const partBuffers = (parts: MeshPart[]): ArrayBuffer[] =>
  parts.flatMap((p) => [p.positions, p.normals, p.indices].flatMap((a) => (a ? [a.buffer as ArrayBuffer] : [])))
