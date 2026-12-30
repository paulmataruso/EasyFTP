// SPDX-License-Identifier: AGPL-3.0-only

// Turns an open web-ifc model into groups. Kept apart from the worker so it can be run against a stub.
import { IFCBUILDINGSTOREY, IFCRELAGGREGATES, IFCRELCONTAINEDINSPATIALSTRUCTURE, type IfcAPI } from 'web-ifc'
import { disciplineOf } from './disciplines'
import { buildGroups, type IfcElement, type IfcModelData } from './mergeIfc'
import { geometryBudget } from './parts'

/* eslint-disable @typescript-eslint/no-explicit-any -- web-ifc lines are untyped */
function lines(api: IfcAPI, model: number, type: number): { id: number; line: any }[] {
  const ids = api.GetLineIDsWithType(model, type)
  return Array.from({ length: ids.size() }, (_, i) => ({ id: ids.get(i), line: api.GetLine(model, ids.get(i)) }))
}

/** Storeys from the ground up, and a lookup from any element to the storey that holds it. */
function storeys(api: IfcAPI, model: number) {
  const list = lines(api, model, IFCBUILDINGSTOREY)
    .map(({ id, line }) => ({ id, name: String(line.Name?.value ?? ''), elevation: Number(line.Elevation?.value ?? 0) || 0 }))
    .sort((a, b) => a.elevation - b.elevation)
  const names = list.map((s, i) => s.name || `Level ${i + 1}`)
  const index = new Map(list.map((s, i) => [s.id, i]))
  const parent = new Map<number, number>()
  for (const { line } of lines(api, model, IFCRELCONTAINEDINSPATIALSTRUCTURE))
    for (const child of line.RelatedElements ?? []) parent.set(child.value, line.RelatingStructure?.value)
  // Spaces within a storey, and parts within an assembly, are aggregated.
  for (const { line } of lines(api, model, IFCRELAGGREGATES))
    for (const child of line.RelatedObjects ?? []) if (!parent.has(child.value)) parent.set(child.value, line.RelatingObject?.value)
  const storeyOf = (id: number) => {
    let at: number | undefined = id
    for (let depth = 0; at !== undefined && depth < 16; depth++) {
      const found = index.get(at)
      if (found !== undefined) return found
      at = parent.get(at)
    }
    return undefined
  }
  return { names, storeyOf }
}

export function parseModel(api: IfcAPI, model: number, onProgress?: (done: number, total: number) => void): IfcModelData {
  const { names, storeyOf } = storeys(api, model)
  const elements = new Map<number, IfcElement>()
  const spend = geometryBudget()
  let unassigned = false

  const describe = (id: number): IfcElement => {
    const type = String(api.GetNameFromTypeCode(api.GetLineType(model, id))).toUpperCase()
    const name = String(api.GetLine(model, id)?.Name?.value ?? '')
    let storey = storeyOf(id)
    if (storey === undefined) {
      storey = names.length
      unassigned = true
    }
    return { id, type, name, discipline: disciplineOf(type), storey, pieces: [] }
  }

  api.StreamAllMeshes(model, (mesh, index, total) => {
    if (index % 500 === 0) onProgress?.(index, total)
    let element = elements.get(mesh.expressID)
    if (!element) elements.set(mesh.expressID, (element = describe(mesh.expressID)))
    for (let i = 0; i < mesh.geometries.size(); i++) {
      const placed = mesh.geometries.get(i)
      const geometry = api.GetGeometry(model, placed.geometryExpressID)
      // Six floats per vertex. A throw ends the stream; the worker is then discarded.
      spend(geometry.GetVertexDataSize() / 6, geometry.GetIndexDataSize())
      const vertices = api.GetVertexArray(geometry.GetVertexData(), geometry.GetVertexDataSize())
      const indices = api.GetIndexArray(geometry.GetIndexData(), geometry.GetIndexDataSize())
      // Copies: the arrays above are views into the WebAssembly heap.
      element.pieces.push({ vertices: vertices.slice(), indices: indices.slice(), matrix: Array.from(placed.flatTransformation), color: placed.color })
      geometry.delete()
    }
  })

  return { storeys: unassigned ? [...names, 'Unassigned'] : names, groups: buildGroups([...elements.values()]) }
}
