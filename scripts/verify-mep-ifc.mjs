#!/usr/bin/env node
// SPDX-License-Identifier: AGPL-3.0-only

// Loads an IFC model with web-ifc the way the viewer does and reports what is in it. Fails if it has parse
// problems, elements without a storey or geometry, or more vertices than the viewer accepts.
//
//   node scripts/verify-mep-ifc.mjs [model.ifc]

/* global console, URL */
import fs from 'node:fs'
import process from 'node:process'
import { fileURLToPath } from 'node:url'
import * as WebIFC from '../web/node_modules/web-ifc/web-ifc-api-node.js'

const MAX_VERTICES = 20_000_000 // web/src/features/cad/parts.ts
const DISCIPLINES = {
  Architecture: ['IFCWALLSTANDARDCASE', 'IFCSLAB', 'IFCDOOR', 'IFCWINDOW'],
  Structure: ['IFCCOLUMN', 'IFCBEAM'],
  HVAC: ['IFCDUCTSEGMENT', 'IFCDUCTFITTING', 'IFCAIRTERMINAL', 'IFCUNITARYEQUIPMENT', 'IFCFAN'],
  Plumbing: ['IFCPIPESEGMENT', 'IFCPIPEFITTING', 'IFCSANITARYTERMINAL'],
  Electrical: ['IFCCABLECARRIERSEGMENT', 'IFCCABLECARRIERFITTING', 'IFCLIGHTFIXTURE', 'IFCELECTRICDISTRIBUTIONBOARD', 'IFCELECTRICAPPLIANCE'],
}

const file = process.argv[2] ?? fileURLToPath(new URL('../web/e2e/fixtures/cad/Central Tower - MEP Coordination.ifc', import.meta.url))
const data = fs.readFileSync(file)
const problems = []

// web-ifc reports parse and geometry trouble on the console only.
let logged = 0
for (const level of ['log', 'warn', 'error']) {
  const original = console[level].bind(console)
  console[level] = (...args) => {
    if (args.join(' ').match(/error|warn|unsupported|unexpected/i)) logged++
    original(...args)
  }
}

const api = new WebIFC.IfcAPI()
await api.Init()
const started = Date.now()
const model = api.OpenModel(new Uint8Array(data), { COORDINATE_TO_ORIGIN: true })
if (model < 0) throw new Error('OpenModel failed')

const ids = (type) => {
  const vector = api.GetLineIDsWithType(model, type)
  return Array.from({ length: vector.size() }, (_, i) => vector.get(i))
}

const meshes = new Map()
let vertices = 0
let triangles = 0
const bounds = [Infinity, Infinity, Infinity, -Infinity, -Infinity, -Infinity]
api.StreamAllMeshes(model, (mesh) => {
  const colors = []
  let own = 0
  for (let i = 0; i < mesh.geometries.size(); i++) {
    const placed = mesh.geometries.get(i)
    const geometry = api.GetGeometry(model, placed.geometryExpressID)
    const v = api.GetVertexArray(geometry.GetVertexData(), geometry.GetVertexDataSize())
    const count = geometry.GetIndexDataSize() / 3
    vertices += v.length / 6
    triangles += count
    own += count
    const m = placed.flatTransformation
    for (let k = 0; k < v.length; k += 6) {
      for (let axis = 0; axis < 3; axis++) {
        const p = m[axis] * v[k] + m[4 + axis] * v[k + 1] + m[8 + axis] * v[k + 2] + m[12 + axis]
        if (!Number.isFinite(p)) throw new Error(`non-finite vertex in #${mesh.expressID}`)
        bounds[axis] = Math.min(bounds[axis], p)
        bounds[axis + 3] = Math.max(bounds[axis + 3], p)
      }
    }
    colors.push([placed.color.x, placed.color.y, placed.color.z, placed.color.w])
    geometry.delete()
  }
  meshes.set(mesh.expressID, { triangles: own, colors })
})

const storeys = ids(WebIFC.IFCBUILDINGSTOREY)
const storeyOf = new Map()
for (const id of ids(WebIFC.IFCRELCONTAINEDINSPATIALSTRUCTURE)) {
  const rel = api.GetLine(model, id)
  for (const element of rel.RelatedElements) {
    if (storeyOf.has(element.value)) problems.push(`#${element.value} is in two storeys`)
    storeyOf.set(element.value, api.GetLine(model, rel.RelatingStructure.value).Name.value)
  }
}

console.log(`File: ${file}`)
console.log(`Size: ${(data.length / 1e6).toFixed(2)} MB, schema ${api.GetModelSchema(model)}, loaded in ${((Date.now() - started) / 1000).toFixed(1)} s`)
console.log(`Storeys: ${storeys.length} (${storeys.map((id) => api.GetLine(model, id).Name.value).join(', ')})`)

let total = 0
const perStorey = {}
for (const [discipline, types] of Object.entries(DISCIPLINES)) {
  console.log(`\n${discipline}`)
  for (const type of types) {
    const elements = ids(WebIFC[type])
    total += elements.length
    let tris = 0
    let sample
    for (const id of elements) {
      const mesh = meshes.get(id)
      if (!mesh?.triangles) problems.push(`${type} #${id} has no geometry`)
      if (!storeyOf.has(id)) problems.push(`${type} #${id} is in no storey`)
      tris += mesh?.triangles ?? 0
      sample ??= mesh
      const row = (perStorey[storeyOf.get(id)] ??= {})
      row[discipline] = (row[discipline] ?? 0) + 1
    }
    const colors = [...new Set((sample?.colors ?? []).map((c) => c.map((v) => +v.toFixed(2)).join(',')))]
    console.log(`  ${type.padEnd(30)} ${String(elements.length).padStart(5)} elements ${String(tris).padStart(8)} tris  rgba ${colors.join(' | ')}`)
  }
}
if (total !== storeyOf.size) problems.push(`${storeyOf.size} contained elements but ${total} of the known types`)

console.log('\nElements per storey and discipline')
console.table(perStorey)
console.log(`Elements: ${total}, meshes: ${meshes.size}`)
console.log(`Triangles: ${triangles.toLocaleString('en-US')}`)
console.log(`Vertices:  ${vertices.toLocaleString('en-US')} (limit ${MAX_VERTICES.toLocaleString('en-US')}: ${vertices < MAX_VERTICES ? 'OK' : 'OVER'})`)
console.log(`Bounds (m, Y up, recentred): ${bounds.map((v) => v.toFixed(1)).join(' ')}`)
if (vertices >= MAX_VERTICES) problems.push('over the vertex limit')
if (logged) problems.push(`web-ifc logged ${logged} error/warning message(s)`)
api.CloseModel(model)

if (problems.length) {
  console.log(`\nFAILED (${problems.length}):\n${problems.slice(0, 20).join('\n')}`)
  process.exit(1)
}
console.log('\nOK: parsed cleanly, every element has geometry and exactly one storey.')
