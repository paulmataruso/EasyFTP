#!/usr/bin/env node
// SPDX-License-Identifier: AGPL-3.0-only

// Loads the nuclear plant model with web-ifc the way the viewer does and reports what is in it. Fails if it has
// parse problems, elements without a storey, system or geometry, or more vertices than the viewer accepts.
//
//   node scripts/verify-reactor-ifc.mjs [model.ifc]

/* global console, URL */
import fs from 'node:fs'
import process from 'node:process'
import { fileURLToPath } from 'node:url'
import * as WebIFC from '../web/node_modules/web-ifc/web-ifc-api-node.js'

const MAX_VERTICES = 20_000_000 // web/src/features/cad/parts.ts
const TARGET_VERTICES = 12_000_000
const MAX_INDICES = 60_000_000
const DISCIPLINES = {
  Architecture: ['IFCWALLSTANDARDCASE', 'IFCSLAB', 'IFCDOOR', 'IFCWINDOW', 'IFCROOF'],
  Structure: ['IFCCOLUMN', 'IFCBEAM', 'IFCMEMBER', 'IFCRAILING', 'IFCSTAIR', 'IFCFOOTING'],
  HVAC: ['IFCDUCTSEGMENT', 'IFCDUCTFITTING', 'IFCAIRTERMINAL', 'IFCUNITARYEQUIPMENT', 'IFCFAN'],
  Plumbing: ['IFCPIPESEGMENT', 'IFCPIPEFITTING', 'IFCVALVE', 'IFCPUMP', 'IFCTANK', 'IFCHEATEXCHANGER', 'IFCSANITARYTERMINAL', 'IFCFLOWSTORAGEDEVICE'],
  Electrical: ['IFCCABLECARRIERSEGMENT', 'IFCCABLECARRIERFITTING', 'IFCCABLESEGMENT', 'IFCLIGHTFIXTURE', 'IFCELECTRICDISTRIBUTIONBOARD', 'IFCELECTRICGENERATOR', 'IFCELECTRICAPPLIANCE'],
}

const file = process.argv[2] ?? fileURLToPath(new URL('../web/e2e/fixtures/cad/Unit 1 Nuclear Plant - Full Plant Model.ifc', import.meta.url))
const data = fs.readFileSync(file)
const problems = []

// web-ifc reports parse and geometry trouble on the console only.
let logged = 0
for (const level of ['log', 'warn', 'error']) {
  const original = console[level].bind(console)
  console[level] = (...args) => {
    if (String(args[0]).includes('[WEB-IFC]') && /error|warn|unsupported|unexpected/i.test(args.join(' '))) logged++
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
const line = (id) => api.GetLine(model, id)

const meshes = new Map()
let vertices = 0
let indices = 0
const bounds = [Infinity, Infinity, Infinity, -Infinity, -Infinity, -Infinity]
api.StreamAllMeshes(model, (mesh) => {
  let own = 0
  let color
  for (let i = 0; i < mesh.geometries.size(); i++) {
    const placed = mesh.geometries.get(i)
    const geometry = api.GetGeometry(model, placed.geometryExpressID)
    const v = api.GetVertexArray(geometry.GetVertexData(), geometry.GetVertexDataSize())
    vertices += v.length / 6
    indices += geometry.GetIndexDataSize()
    own += geometry.GetIndexDataSize() / 3
    const m = placed.flatTransformation
    for (let k = 0; k < v.length; k += 6) {
      for (let axis = 0; axis < 3; axis++) {
        const p = m[axis] * v[k] + m[4 + axis] * v[k + 1] + m[8 + axis] * v[k + 2] + m[12 + axis]
        if (!Number.isFinite(p)) throw new Error(`non-finite vertex in #${mesh.expressID}`)
        bounds[axis] = Math.min(bounds[axis], p)
        bounds[axis + 3] = Math.max(bounds[axis + 3], p)
      }
    }
    color ??= [placed.color.x, placed.color.y, placed.color.z, placed.color.w].map((c) => +c.toFixed(2)).join(',')
    geometry.delete()
  }
  meshes.set(mesh.expressID, { triangles: own, color })
})

// Spatial structure: building -> storeys, storey -> elements.
const buildingOf = new Map()
for (const id of ids(WebIFC.IFCRELAGGREGATES)) {
  const rel = line(id)
  const parent = line(rel.RelatingObject.value)
  if (parent.type === WebIFC.IFCBUILDING) for (const child of rel.RelatedObjects) buildingOf.set(child.value, parent.Name.value)
}
const storeys = ids(WebIFC.IFCBUILDINGSTOREY).map((id) => ({ id, name: line(id).Name.value, z: line(id).Elevation.value, building: buildingOf.get(id), count: 0 }))
const storeyOf = new Map()
for (const id of ids(WebIFC.IFCRELCONTAINEDINSPATIALSTRUCTURE)) {
  const rel = line(id)
  const storey = storeys.find((s) => s.id === rel.RelatingStructure.value)
  for (const element of rel.RelatedElements) {
    if (storeyOf.has(element.value)) problems.push(`#${element.value} is in two storeys`)
    storeyOf.set(element.value, storey)
    storey.count++
  }
}
const systemOf = new Map()
const perSystem = {}
for (const id of ids(WebIFC.IFCRELASSIGNSTOGROUP)) {
  const rel = line(id)
  const name = line(rel.RelatingGroup.value).Name.value
  perSystem[name] = rel.RelatedObjects.length
  for (const element of rel.RelatedObjects) systemOf.set(element.value, name)
}

console.log(`File: ${file}`)
console.log(`Size: ${(data.length / 1e6).toFixed(2)} MB, schema ${api.GetModelSchema(model)}, loaded and meshed in ${((Date.now() - started) / 1000).toFixed(1)} s`)
console.log(`Buildings: ${ids(WebIFC.IFCBUILDING).length}, storeys: ${storeys.length}, systems: ${Object.keys(perSystem).length}`)

let total = 0
const perBuilding = {}
for (const [discipline, types] of Object.entries(DISCIPLINES)) {
  console.log(`\n${discipline}`)
  for (const type of types) {
    const elements = ids(WebIFC[type])
    total += elements.length
    let tris = 0
    for (const id of elements) {
      const mesh = meshes.get(id)
      const storey = storeyOf.get(id)
      if (!mesh?.triangles) problems.push(`${type} #${id} has no geometry`)
      if (!storey) problems.push(`${type} #${id} is in no storey`)
      if (!systemOf.has(id)) problems.push(`${type} #${id} is in no system`)
      tris += mesh?.triangles ?? 0
      const row = (perBuilding[storey?.building] ??= {})
      row[discipline] = (row[discipline] ?? 0) + 1
    }
    console.log(`  ${type.padEnd(30)} ${String(elements.length).padStart(6)} elements ${String(tris).padStart(8)} tris`)
  }
}
if (total !== storeyOf.size) problems.push(`${storeyOf.size} contained elements but ${total} of the known types`)

console.log('\nStoreys')
for (const s of storeys) console.log(`  ${String(s.z).padStart(4)} m  ${String(s.count).padStart(6)}  ${s.name}`)
console.log('\nElements per building and discipline')
console.table(perBuilding)
console.log('Elements per system')
console.table(perSystem)
console.log('Sample names:', ids(WebIFC.IFCHEATEXCHANGER).slice(0, 2).concat(ids(WebIFC.IFCTANK).slice(0, 4), ids(WebIFC.IFCCABLECARRIERSEGMENT).slice(0, 1)).map((id) => line(id).Name.value).join(', '))
console.log(`Elements: ${total}, meshes: ${meshes.size}`)
console.log(`Triangles: ${(indices / 3).toLocaleString('en-US')}`)
console.log(`Vertices:  ${vertices.toLocaleString('en-US')} (viewer limit ${MAX_VERTICES.toLocaleString('en-US')}, target ${TARGET_VERTICES.toLocaleString('en-US')})`)
console.log(`Bounds (m, Y up, recentred): ${bounds.map((v) => v.toFixed(1)).join(' ')}`)
if (vertices > TARGET_VERTICES || indices > MAX_INDICES) problems.push('over the vertex or index limit')
if (logged) problems.push(`web-ifc logged ${logged} error/warning message(s)`)
api.CloseModel(model)

if (problems.length) {
  console.log(`\nFAILED (${problems.length}):\n${problems.slice(0, 20).join('\n')}`)
  process.exit(1)
}
console.log('\nOK: parsed cleanly, every element has geometry, one storey and a system.')
