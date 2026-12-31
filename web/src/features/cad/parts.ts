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

/**
 * No hard limit on model size: the viewer loads whatever the file contains. These constants remain only so the
 * worker can log running totals and warn, and are not enforced. `0` means "unlimited" (the default).
 */
export const MAX_VERTICES = 0
export const MAX_INDICES = 0

/**
 * A running total over the pieces of a model; call before allocating each piece. With a limit of 0 (the default)
 * nothing is enforced — the budget never throws, so arbitrarily large models load. A positive limit is advisory and
 * still only warns; size is never a reason to refuse a model.
 */
export function geometryBudget(maxVertices = MAX_VERTICES, maxIndices = MAX_INDICES) {
  let vertices = 0
  let indices = 0
  let warned = false
  return (v: number, i: number) => {
    vertices += v
    indices += i
    if (!warned && ((maxVertices && vertices > maxVertices) || (maxIndices && indices > maxIndices))) {
      warned = true
      console.warn(`Large model: ${vertices.toLocaleString()} vertices, ${indices.toLocaleString()} indices.`)
    }
  }
}

export const partBuffers = (parts: MeshPart[]): ArrayBuffer[] =>
  parts.flatMap((p) => [p.positions, p.normals, p.indices].flatMap((a) => (a ? [a.buffer as ArrayBuffer] : [])))
