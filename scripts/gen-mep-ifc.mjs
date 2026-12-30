#!/usr/bin/env node
// SPDX-License-Identifier: AGPL-3.0-only

// Generates the MEP coordination demo model (IFC4, SI metres) used by the CAD preview demo: a multi-storey
// building with structure, architecture, HVAC, plumbing and electrical. Self-made data, no dependencies, and the
// output is deterministic. Check it with scripts/verify-mep-ifc.mjs.
//
//   node scripts/gen-mep-ifc.mjs [output.ifc]

/* global console, URL */
import { createHash } from 'node:crypto'
import fs from 'node:fs'
import path from 'node:path'
import process from 'node:process'
import { fileURLToPath } from 'node:url'

const STOREYS = 4
const FLOOR_HEIGHT = 4.0
const BAY = 8
const BAYS_X = 5
const BAYS_Y = 3
const WIDTH = BAY * BAYS_X // 40 m
const DEPTH = BAY * BAYS_Y // 24 m
const SLAB = 0.2
const SOFFIT = FLOOR_HEIGHT - SLAB // underside of the slab above, relative to the storey
const CEILING = 2.7
const ROOM = 4 // width of the perimeter rooms
const ROOM_DEPTH = 6.8
const CORE = { x0: 16, x1: 24, y0: 8, y1: 16 }

export const FILE_NAME = 'Central Tower - MEP Coordination.ifc'
const DEFAULT_OUTPUT = fileURLToPath(new URL(`../web/e2e/fixtures/cad/${FILE_NAME}`, import.meta.url))

// name: [r, g, b, transparency]
const COLORS = {
  wall: [0.84, 0.76, 0.62, 0.72],
  core: [0.74, 0.66, 0.54, 0.6],
  slab: [0.72, 0.69, 0.63, 0.78],
  door: [0.55, 0.38, 0.22, 0.25],
  frame: [0.3, 0.32, 0.35, 0],
  glass: [0.6, 0.8, 0.92, 0.75],
  steel: [0.52, 0.55, 0.6, 0],
  supply: [0.92, 0.72, 0.12, 0],
  return: [0.66, 0.52, 0.12, 0],
  hvacTerminal: [0.98, 0.86, 0.42, 0],
  hvacEquipment: [0.8, 0.62, 0.2, 0],
  cold: [0.12, 0.42, 0.92, 0],
  hot: [0.25, 0.72, 0.95, 0],
  waste: [0.08, 0.16, 0.45, 0],
  fixture: [0.72, 0.84, 1.0, 0],
  tray: [0.93, 0.42, 0.08, 0],
  conduit: [0.82, 0.14, 0.12, 0],
  light: [1.0, 0.6, 0.4, 0],
  panel: [0.6, 0.08, 0.06, 0],
  device: [0.95, 0.3, 0.2, 0],
}

// ---- vectors -----------------------------------------------------------------------------------------------------

const add = (a, b) => [a[0] + b[0], a[1] + b[1], a[2] + b[2]]
const sub = (a, b) => [a[0] - b[0], a[1] - b[1], a[2] - b[2]]
const mul = (a, s) => [a[0] * s, a[1] * s, a[2] * s]
const cross = (a, b) => [a[1] * b[2] - a[2] * b[1], a[2] * b[0] - a[0] * b[2], a[0] * b[1] - a[1] * b[0]]
const length = (a) => Math.hypot(a[0], a[1], a[2])
const unit = (a) => mul(a, 1 / length(a))
const X = [1, 0, 0]
const Y = [0, 1, 0]
const Z = [0, 0, 1]

// ---- STEP writer -------------------------------------------------------------------------------------------------

function build() {
  const lines = []
  const cache = new Map()
  const emit = (body) => {
    lines.push(`#${lines.length + 1}=${body};`)
    return `#${lines.length}`
  }
  const once = (body) => {
    let ref = cache.get(body)
    if (!ref) cache.set(body, (ref = emit(body)))
    return ref
  }
  const num = (v) => {
    const s = String(Math.abs(v) < 5e-5 ? 0 : +v.toFixed(4))
    return s.includes('.') ? s : `${s}.`
  }
  const str = (s) => `'${s.replaceAll("'", "''")}'`
  const list = (refs) => `(${refs.join(',')})`

  const point = (p) => once(`IFCCARTESIANPOINT((${p.map(num).join(',')}))`)
  const direction = (d) => once(`IFCDIRECTION((${d.map(num).join(',')}))`)
  const axis3 = (origin, axis = Z, ref = X) => once(`IFCAXIS2PLACEMENT3D(${point(origin)},${direction(axis)},${direction(ref)})`)

  const GUID_CHARS = '0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz_$'
  let guids = 0
  const guid = () => {
    let n = BigInt('0x' + createHash('md5').update(`central-tower-${guids++}`).digest('hex'))
    let out = ''
    for (let i = 0; i < 22; i++, n >>= 6n) out = GUID_CHARS[Number(n & 63n)] + out
    return `'${out}'`
  }

  // ---- header entities ----
  const person = emit("IFCPERSON($,'Demo',$,$,$,$,$,$)")
  const org = emit("IFCORGANIZATION($,'Northgate Construction',$,$,$)")
  const user = emit(`IFCPERSONANDORGANIZATION(${person},${org},$)`)
  const app = emit(`IFCAPPLICATION(${org},'1.0','EasyFTP demo model generator','EasyFTP')`)
  const owner = emit(`IFCOWNERHISTORY(${user},${app},$,.ADDED.,$,$,$,1795000000)`)
  const units = [
    emit('IFCSIUNIT(*,.LENGTHUNIT.,$,.METRE.)'),
    emit('IFCSIUNIT(*,.AREAUNIT.,$,.SQUARE_METRE.)'),
    emit('IFCSIUNIT(*,.VOLUMEUNIT.,$,.CUBIC_METRE.)'),
    emit('IFCSIUNIT(*,.PLANEANGLEUNIT.,$,.RADIAN.)'),
  ]
  const unitSet = emit(`IFCUNITASSIGNMENT(${list(units)})`)
  const context = emit(`IFCGEOMETRICREPRESENTATIONCONTEXT($,'Model',3,1.E-05,${axis3([0, 0, 0])},$)`)
  const root = (name) => `${guid()},${owner},${str(name)},$`
  const project = emit(`IFCPROJECT(${root('Central Tower')},$,$,$,(${context}),${unitSet})`)
  const localPlacement = (parent, origin, axis, ref) => emit(`IFCLOCALPLACEMENT(${parent},${axis3(origin, axis, ref)})`)
  const sitePlacement = localPlacement('$', [0, 0, 0])
  const buildingPlacement = localPlacement(sitePlacement, [0, 0, 0])
  const site = emit(`IFCSITE(${root('Site')},$,${sitePlacement},$,$,.ELEMENT.,$,$,$,$,$)`)
  const building = emit(`IFCBUILDING(${root('Central Tower')},$,${buildingPlacement},$,$,.ELEMENT.,$,$,$)`)

  const storeys = Array.from({ length: STOREYS }, (_, i) => {
    const name = `Level ${i + 1}`
    const placement = localPlacement(buildingPlacement, [0, 0, i * FLOOR_HEIGHT])
    const ref = emit(`IFCBUILDINGSTOREY(${root(name)},$,${placement},$,$,.ELEMENT.,${num(i * FLOOR_HEIGHT)})`)
    return { n: i + 1, L: `L${i + 1}`, ref, placement, elements: [], counters: new Map() }
  })
  emit(`IFCRELAGGREGATES(${guid()},${owner},$,$,${project},(${site}))`)
  emit(`IFCRELAGGREGATES(${guid()},${owner},$,$,${site},(${building}))`)
  emit(`IFCRELAGGREGATES(${guid()},${owner},$,$,${building},${list(storeys.map((s) => s.ref))})`)

  // ---- geometry ----
  const styles = {}
  for (const [name, [r, g, b, t]] of Object.entries(COLORS)) {
    const rgb = emit(`IFCCOLOURRGB($,${num(r)},${num(g)},${num(b)})`)
    const rendering = emit(`IFCSURFACESTYLERENDERING(${rgb},${num(t)},$,$,$,$,$,$,.NOTDEFINED.)`)
    styles[name] = emit(`IFCSURFACESTYLE(${str(name)},.BOTH.,(${rendering}))`)
  }
  const profilePlacement = emit(`IFCAXIS2PLACEMENT2D(${point([0, 0])},$)`)
  const rect = (w, h) => once(`IFCRECTANGLEPROFILEDEF(.AREA.,$,${profilePlacement},${num(w)},${num(h)})`)
  const circle = (r) => once(`IFCCIRCLEPROFILEDEF(.AREA.,$,${profilePlacement},${num(r)})`)
  const ring = (r, t) => once(`IFCCIRCLEHOLLOWPROFILEDEF(.AREA.,$,${profilePlacement},${num(r)},${num(t)})`)
  const ishape = (w, d, web, flange) => once(`IFCISHAPEPROFILEDEF(.AREA.,$,${profilePlacement},${num(w)},${num(d)},${num(web)},${num(flange)},$,$,$)`)

  const styled = (item, color) => {
    emit(`IFCSTYLEDITEM(${item},(${styles[color]}),$)`)
    return item
  }
  const extrude = (color, profile, origin, depth, axis = Z, ref = X) =>
    styled(emit(`IFCEXTRUDEDAREASOLID(${profile},${axis3(origin, axis, ref)},${direction(Z)},${num(depth)})`), color)
  /** An axis-aligned box from its centre in plan and its bottom. */
  const box = (color, [cx, cy, z], w, d, h) => extrude(color, rect(w, d), [cx, cy, z], h)
  const cylinder = (color, origin, r, h, axis = Z, ref = X) => extrude(color, circle(r), origin, h, axis, ref)

  const shape = (type, items) => emit(`IFCSHAPEREPRESENTATION(${context},'Body','${type}',${list(items)})`)

  /** A shared shape: items are built once and placed many times. */
  const maps = new Map()
  const mapped = (key, make) => {
    let item = maps.get(key)
    if (!item) {
      const map = emit(`IFCREPRESENTATIONMAP(${axis3([0, 0, 0])},${shape('SweptSolid', make())})`)
      const op = emit(`IFCCARTESIANTRANSFORMATIONOPERATOR3D($,$,${point([0, 0, 0])},1.,$)`)
      maps.set(key, (item = emit(`IFCMAPPEDITEM(${map},${op})`)))
    }
    return item
  }

  const label = (storey, prefix) => {
    const n = (storey.counters.get(prefix) ?? 0) + 1
    storey.counters.set(prefix, n)
    return `${prefix} ${storey.L}-${String(n).padStart(2, '0')}`
  }

  /** Adds one element to a storey; origin is relative to the storey's floor. */
  const element = (storey, type, name, { origin = [0, 0, 0], axis = Z, ref = X, items, representation = 'SweptSolid', system, extra = '.NOTDEFINED.' }) => {
    const placement = localPlacement(storey.placement, origin, axis, ref)
    const definition = emit(`IFCPRODUCTDEFINITIONSHAPE($,$,(${shape(representation, items)}))`)
    const object = system ? str(system) : '$'
    const id = emit(`${type}(${guid()},${owner},${str(name)},$,${object},${placement},${definition},$,${extra})`)
    storey.elements.push(id)
    return id
  }
  const instance = (storey, type, name, origin, key, make, { ref = X, system, extra } = {}) =>
    element(storey, type, name, { origin, ref, items: [mapped(key, make)], representation: 'MappedRepresentation', system, extra })

  // ---- MEP routing ----

  // A service is what a run is made of: which entity types, how thick, how it is jointed and hung.
  const duct = (system, color, w, h, hang = true) => ({ kind: 'duct', system, color, w, h, radius: Math.max(w, h) * 0.75, joint: 1.5, hang })
  const pipe = (system, color, r, hang = true) => ({ kind: 'pipe', system, color, w: r * 2, h: r * 2, r, radius: Math.max(r * 3, 0.08), joint: 3, hang })
  const flexDuct = (system, color, r) => ({ kind: 'duct', system, color, w: r * 2, h: r * 2, r, radius: r * 1.6, joint: 2, hang: false })
  const tray = (w) => ({ kind: 'tray', system: 'Power and Data', color: 'tray', w, h: 0.1, radius: w, joint: 3, hang: true })
  const conduit = (r = 0.016) => ({ kind: 'conduit', system: 'Branch Power', color: 'conduit', w: r * 2, h: r * 2, r, radius: 0.12, joint: 3, hang: false })
  const SEGMENT = { duct: 'IFCDUCTSEGMENT', pipe: 'IFCPIPESEGMENT', tray: 'IFCCABLECARRIERSEGMENT', conduit: 'IFCCABLECARRIERSEGMENT' }
  const FITTING = { duct: 'IFCDUCTFITTING', pipe: 'IFCPIPEFITTING', tray: 'IFCCABLECARRIERFITTING', conduit: 'IFCCABLECARRIERFITTING' }

  /** One straight length from a to b, along the element's local Z. Local Y is up on level runs. */
  function segment(storey, service, name, a, b) {
    const d = unit(sub(b, a))
    const L = length(sub(b, a))
    const vertical = Math.abs(d[2]) > 0.9
    const ref = vertical ? X : unit(cross(Z, d))
    const { kind, color, w, h } = service
    const items = []
    const rod = (x, y, z) => {
      const top = SOFFIT - a[2] - y
      if (top > 0.05) items.push(cylinder(color, [x, y, z], 0.008, top, Y, X))
    }
    if (kind === 'duct' && service.r) {
      // Flexible duct: a round core with corrugations.
      items.push(extrude(color, circle(service.r), [0, 0, 0], L))
      for (let z = 0.08; z < L - 0.03; z += 0.16) items.push(extrude(color, ring(service.r + 0.012, 0.012), [0, 0, z], 0.03))
    } else if (kind === 'duct') {
      items.push(extrude(color, rect(w, h), [0, 0, 0], L))
      for (const z of [0, L - 0.03]) items.push(extrude(color, rect(w + 0.06, h + 0.06), [0, 0, z], 0.03))
    } else if (kind === 'tray') {
      for (const side of [-1, 1]) items.push(extrude(color, rect(0.025, h), [(side * (w - 0.025)) / 2, 0, 0], L))
      for (let z = 0.15; z < L - 0.03; z += 0.3) items.push(extrude(color, rect(w - 0.05, 0.02), [0, -h / 2 + 0.01, z], 0.04))
    } else {
      items.push(extrude(color, circle(service.r), [0, 0, 0], L))
      if (kind === 'pipe') for (const z of [0, L - 0.05]) items.push(extrude(color, ring(service.r + 0.012, 0.012), [0, 0, z], 0.05))
    }
    if (service.hang && !vertical && L > 0.6) {
      for (let z = L > 2.4 ? 0.3 : L / 2; z < L; z += 2.4) {
        if (kind === 'pipe') {
          items.push(extrude(color, ring(service.r + 0.008, 0.008), [0, 0, z], 0.03))
          rod(0, service.r, z + 0.015)
        } else {
          items.push(extrude(color, rect(w + 0.14, 0.04), [0, -h / 2 - 0.02, z], 0.04))
          for (const side of [-1, 1]) rod(side * (w / 2 + 0.05), -h / 2, z + 0.02)
        }
      }
    }
    element(storey, SEGMENT[kind], name, { origin: a, axis: d, ref, items, system: service.system })
  }

  /** A swept 90 degree bend at the corner c, arriving along d1 and leaving along d2. */
  function elbow(storey, service, name, c, d1, d2, R) {
    const { kind, color, w, h } = service
    // Local X is in the bend plane, so a riser bend turns the profile on its side.
    const riser = Math.abs(d1[2]) > 0.9 || Math.abs(d2[2]) > 0.9
    const profile = !service.r ? rect(riser ? h : w, riser ? w : h) : circle(service.r)
    const axis = emit(`IFCAXIS1PLACEMENT(${point([R, 0, 0])},${direction(Y)})`)
    const solid = emit(`IFCREVOLVEDAREASOLID(${profile},${axis3([0, 0, 0])},${axis},${(Math.PI / 2).toFixed(8)})`)
    element(storey, FITTING[kind], name, { origin: sub(c, mul(d1, R)), axis: d1, ref: d2, items: [styled(solid, color)], system: service.system })
  }

  /** A run through axis-parallel points: straight lengths split at joints, with a bend at every corner. */
  function run(storey, service, prefix, points) {
    const dirs = points.slice(1).map((p, i) => unit(sub(p, points[i])))
    const bends = points.map((_, i) => {
      if (i === 0 || i === points.length - 1 || length(cross(dirs[i - 1], dirs[i])) < 0.5) return 0
      return Math.min(service.radius, length(sub(points[i], points[i - 1])) / 2.2, length(sub(points[i + 1], points[i])) / 2.2)
    })
    dirs.forEach((d, i) => {
      const from = add(points[i], mul(d, bends[i]))
      const to = sub(points[i + 1], mul(d, bends[i + 1]))
      const L = length(sub(to, from))
      if (L > 0.01) {
        const count = Math.ceil(L / service.joint)
        for (let j = 0; j < count; j++) segment(storey, service, label(storey, prefix), add(from, mul(d, (L * j) / count)), add(from, mul(d, (L * (j + 1)) / count)))
      }
      if (bends[i + 1] > 0) elbow(storey, service, label(storey, `${prefix} Elbow`), points[i + 1], d, dirs[i + 1], bends[i + 1])
    })
  }

  /** The body of a branch connection on a run heading along d. */
  function tee(storey, service, prefix, at, d) {
    const { kind, color, w, h } = service
    const axis = unit(d)
    const ref = Math.abs(axis[2]) > 0.9 ? X : unit(cross(Z, axis))
    const size = Math.max(w, 0.1)
    const items =
      kind === 'pipe'
        ? [extrude(color, circle(service.r + 0.02), [0, 0, -size], size * 2), extrude(color, circle(service.r + 0.015), [0, 0, 0], size, X, Y)]
        : [extrude(color, rect(w + 0.08, h + 0.08), [0, 0, -w * 0.6], w * 1.2)]
    element(storey, FITTING[kind], label(storey, `${prefix} Tee`), { origin: at, axis, ref, items, system: service.system })
  }

  // ---- shared terminal and equipment shapes ----

  const diffuserShape = () => {
    const items = [cylinder('hvacTerminal', [0, 0, 0.04], 0.125, 0.14)]
    for (const [i, s] of [0.6, 0.46, 0.32, 0.18].entries()) {
      const z = i * 0.012
      for (const side of [-1, 1]) {
        items.push(box('hvacTerminal', [0, (side * s) / 2, z], s, 0.025, 0.015))
        items.push(box('hvacTerminal', [(side * s) / 2, 0, z], 0.025, s, 0.015))
      }
    }
    items.push(box('hvacTerminal', [0, 0, 0.03], 0.62, 0.62, 0.012))
    return items
  }
  const grilleShape = () => {
    const items = [box('hvacTerminal', [0, 0, 0.05], 0.62, 0.62, 0.1)]
    for (let i = -5; i <= 5; i++) items.push(box('hvacTerminal', [0, i * 0.055, 0], 0.58, 0.018, 0.03))
    for (const side of [-1, 1]) items.push(box('hvacTerminal', [side * 0.3, 0, 0], 0.03, 0.62, 0.04))
    return items
  }
  const trofferShape = () => {
    const items = [box('light', [0, 0, 0.04], 1.2, 0.6, 0.07)]
    for (const y of [-0.18, 0, 0.18]) items.push(cylinder('light', [-0.55, y, 0.025], 0.022, 1.1, X, Y))
    for (const side of [-1, 1]) {
      items.push(box('light', [0, side * 0.29, 0], 1.2, 0.02, 0.05))
      items.push(box('light', [side * 0.59, 0, 0], 0.02, 0.56, 0.05))
    }
    return items
  }
  const downlightShape = () => [extrude('light', ring(0.11, 0.025), [0, 0, 0], 0.03), cylinder('light', [0, 0, 0.02], 0.085, 0.14)]
  const toiletShape = () => [
    cylinder('fixture', [0, 0, 0], 0.12, 0.3),
    cylinder('fixture', [0, 0.05, 0.3], 0.2, 0.1),
    extrude('fixture', ring(0.21, 0.05), [0, 0.05, 0.4], 0.03),
    box('fixture', [0, -0.24, 0.38], 0.45, 0.18, 0.38),
  ]
  const sinkShape = () => [
    box('fixture', [0, 0, 0.78], 0.56, 0.46, 0.06),
    extrude('fixture', ring(0.18, 0.02), [0, 0.02, 0.84], 0.07),
    cylinder('fixture', [0, -0.18, 0.84], 0.015, 0.22),
    cylinder('fixture', [0, -0.18, 1.05], 0.012, 0.15, Y, X),
    cylinder('fixture', [0, 0, 0.45], 0.05, 0.33),
  ]
  const receptacleShape = () => [
    box('device', [0, 0, 0], 0.12, 0.05, 0.12),
    cylinder('device', [0, -0.025, 0.035], 0.018, 0.05, Y, X),
    cylinder('device', [0, -0.025, 0.085], 0.018, 0.05, Y, X),
  ]
  const panelShape = () => {
    const items = [box('panel', [0, 0, 0], 0.8, 0.2, 1.4), box('panel', [0, 0.11, 0.05], 0.74, 0.02, 1.3)]
    for (let row = 0; row < 12; row++) for (const x of [-0.14, 0.14]) items.push(box('device', [x, 0.13, 0.2 + row * 0.085], 0.22, 0.02, 0.05))
    return items
  }

  // ---- structure ----

  function structure(s) {
    for (let i = 0; i <= BAYS_X; i++) {
      for (let j = 0; j <= BAYS_Y; j++) {
        const grid = `${String.fromCharCode(65 + i)}${j + 1}`
        element(s, 'IFCCOLUMN', `Column ${s.L} ${grid}`, {
          origin: [i * BAY, j * BAY, 0],
          items: [extrude('steel', ishape(0.36, 0.36, 0.022, 0.035), [0, 0, 0], SOFFIT), box('steel', [0, 0, 0], 0.56, 0.56, 0.03)],
        })
      }
    }
    const beam = (a, b, w, d, prefix) => {
      const axis = unit(sub(b, a))
      const items = [extrude('steel', ishape(w, d, 0.014, 0.022), [0, 0, 0], length(sub(b, a)))]
      // Shear tabs at both ends.
      for (const z of [0.2, length(sub(b, a)) - 0.21]) items.push(extrude('steel', rect(0.12, d * 0.6), [0, 0, z], 0.012))
      element(s, 'IFCBEAM', label(s, prefix), { origin: a, axis, ref: unit(cross(Z, axis)), items })
    }
    const z = SOFFIT - 0.225
    for (let i = 0; i < BAYS_X; i++) for (let j = 0; j <= BAYS_Y; j++) beam([i * BAY, j * BAY, z], [(i + 1) * BAY, j * BAY, z], 0.2, 0.45, 'Girder')
    for (let i = 0; i <= BAYS_X; i++) for (let j = 0; j < BAYS_Y; j++) beam([i * BAY, j * BAY, z], [i * BAY, (j + 1) * BAY, z], 0.2, 0.45, 'Beam')
    for (let i = 0; i < BAYS_X; i++)
      for (let j = 0; j < BAYS_Y; j++) for (const f of [1 / 3, 2 / 3]) beam([(i + f) * BAY, j * BAY, SOFFIT - 0.15], [(i + f) * BAY, (j + 1) * BAY, SOFFIT - 0.15], 0.14, 0.3, 'Joist')
  }

  // ---- architecture ----

  const materials = new Map()
  const material = (name, thickness) => {
    let entry = materials.get(name)
    if (!entry) {
      const layer = emit(`IFCMATERIALLAYER(${emit(`IFCMATERIAL(${str(name)},$,$)`)},${num(thickness)},$,$,$,$,$)`)
      const set = emit(`IFCMATERIALLAYERSET((${layer}),${str(name)},$)`)
      materials.set(name, (entry = { usage: emit(`IFCMATERIALLAYERSETUSAGE(${set},.AXIS2.,.POSITIVE.,${num(-thickness / 2)},$)`), walls: [] }))
    }
    return entry
  }
  /** A wall from a to b (plan points); parts are [from, to, z0, z1] pieces along it, leaving the openings free. */
  const wall = (s, name, a, b, thickness, color, materialName, parts) => {
    const d = unit(sub(b, a))
    const L = length(sub(b, a))
    const items = (parts ?? [[0, L, 0, SOFFIT]]).map(([u0, u1, z0, z1]) => box(color, [(u0 + u1) / 2, 0, z0], u1 - u0, thickness, z1 - z0))
    material(materialName, thickness).walls.push(element(s, 'IFCWALLSTANDARDCASE', name, { origin: a, ref: d, items }))
  }
  const windowShape = () => {
    const items = [box('glass', [0, 0, 0.05], 2.3, 0.03, 1.6)]
    for (const z of [0, 1.0, 1.65]) items.push(box('frame', [0, 0, z], 2.4, 0.09, 0.05))
    for (const x of [-1.175, -0.4, 0.4, 1.175]) items.push(box('frame', [x, 0, 0.05], 0.05, 0.09, 1.6))
    return items
  }
  const doorShape = () => [
    box('door', [0, 0, 0], 0.95, 0.05, 2.1),
    box('frame', [-0.505, 0, 0], 0.06, 0.16, 2.16),
    box('frame', [0.505, 0, 0], 0.06, 0.16, 2.16),
    box('frame', [0, 0, 2.1], 0.95, 0.16, 0.06),
    cylinder('frame', [0.35, -0.08, 1.0], 0.02, 0.16, Y, X),
  ]
  const window = (s, origin, ref) => instance(s, 'IFCWINDOW', label(s, 'Window'), origin, 'window', windowShape, { ref, extra: '1.7,2.4,.WINDOW.,.NOTDEFINED.,$' })
  const door = (s, origin, ref) => instance(s, 'IFCDOOR', label(s, 'Door'), origin, 'door', doorShape, { ref, extra: '2.16,1.07,.DOOR.,.SINGLE_SWING_LEFT.,$' })

  function architecture(s) {
    // Facade: one wall per half bay with a window in it.
    const sides = [
      ['South', [0, 0, 0], [WIDTH, 0, 0]],
      ['East', [WIDTH, 0, 0], [WIDTH, DEPTH, 0]],
      ['North', [WIDTH, DEPTH, 0], [0, DEPTH, 0]],
      ['West', [0, DEPTH, 0], [0, 0, 0]],
    ]
    for (const [side, a, b] of sides) {
      const d = unit(sub(b, a))
      for (let u = 0; u < length(sub(b, a)); u += ROOM) {
        const start = add(a, mul(d, u))
        const parts = [
          [0, ROOM, 0, 0.9],
          [0, ROOM, 2.6, SOFFIT],
          [0, 0.8, 0.9, 2.6],
          [3.2, ROOM, 0.9, 2.6],
        ]
        wall(s, label(s, `${side} Wall`), start, add(start, mul(d, ROOM)), 0.25, 'wall', 'Exterior wall', parts)
        window(s, add(add(start, mul(d, ROOM / 2)), [0, 0, 0.9]), d)
      }
    }
    // Rooms along both long sides of the building, off a corridor.
    for (const [y, facade] of [[ROOM_DEPTH, 0], [DEPTH - ROOM_DEPTH, DEPTH]]) {
      for (let u = 0; u < WIDTH; u += ROOM) {
        const parts = [
          [0, 1.2, 0, CEILING],
          [2.27, ROOM, 0, CEILING],
          [1.2, 2.27, 2.16, CEILING],
        ]
        wall(s, label(s, 'Corridor Wall'), [u, y, 0], [u + ROOM, y, 0], 0.12, 'wall', 'Partition', parts)
        door(s, [u + 1.735, y, 0], X)
      }
      for (let u = ROOM; u < WIDTH; u += ROOM) wall(s, label(s, 'Partition'), [u, Math.min(y, facade), 0], [u, Math.max(y, facade), 0], 0.12, 'wall', 'Partition', [[0, ROOM_DEPTH, 0, CEILING]])
    }
    // Core: shafts, electrical room and toilets.
    const { x0, x1, y0, y1 } = CORE
    const coreWall = (name, a, b, parts) => wall(s, `${name} ${s.L}`, a, b, 0.2, 'core', 'Core wall', parts)
    coreWall('Core Wall South', [x0, y0, 0], [x1, y0, 0], [[0, 5.4, 0, SOFFIT], [6.47, 8, 0, SOFFIT], [5.4, 6.47, 2.16, SOFFIT]])
    coreWall('Core Wall North', [x0, y1, 0], [x1, y1, 0], [[0, 2.9, 0, SOFFIT], [3.97, 8, 0, SOFFIT], [2.9, 3.97, 2.16, SOFFIT]])
    coreWall('Core Wall West', [x0, y0, 0], [x0, y1, 0])
    coreWall('Core Wall East', [x1, y0, 0], [x1, y1, 0])
    coreWall('Shaft Wall', [18.2, y0, 0], [18.2, y1, 0])
    coreWall('Toilet Wall', [21, y0, 0], [21, y1, 0])
    coreWall('Electrical Room Wall', [18.2, 13, 0], [21, 13, 0])
    door(s, [21.935, y0, 0], X)
    door(s, [19.435, y1, 0], X)

    const slabProfile = (holes) => {
      const loop = (x, y, w, d) => {
        const pts = [[x, y], [x + w, y], [x + w, y + d], [x, y + d], [x, y]].map(point)
        return emit(`IFCPOLYLINE(${list(pts)})`)
      }
      const outer = loop(-0.125, -0.125, WIDTH + 0.25, DEPTH + 0.25)
      return holes.length
        ? emit(`IFCARBITRARYPROFILEDEFWITHVOIDS(.AREA.,$,${outer},${list(holes.map((h) => loop(...h)))})`)
        : emit(`IFCARBITRARYCLOSEDPROFILEDEF(.AREA.,$,${outer})`)
    }
    const shafts = [[16.3, 8.3, 1.7, 7.4], [22.9, 8.3, 0.9, 1.4]]
    const slab = (name, z, holes, extra) => element(s, 'IFCSLAB', name, { origin: [0, 0, z], items: [extrude('slab', slabProfile(holes), [0, 0, 0], SLAB)], extra })
    slab(`Floor Slab ${s.L}`, -SLAB, s.n === 1 ? [] : shafts, '.FLOOR.')
    if (s.n === STOREYS) {
      slab('Roof Slab', SOFFIT, shafts, '.ROOF.')
      for (const [side, a, b] of sides) wall(s, `${side} Parapet`, add(a, [0, 0, FLOOR_HEIGHT]), add(b, [0, 0, FLOOR_HEIGHT]), 0.25, 'wall', 'Exterior wall', [[0, length(sub(b, a)), 0, 1.0]])
    }
  }

  // ---- HVAC ----

  const ROOMS = Array.from({ length: WIDTH / ROOM }, (_, i) => i * ROOM + ROOM / 2)

  function hvac(s) {
    const SUP = 3.0 // supply trunk and branch elevation
    const RET = 2.93
    const trunk = duct('Supply Air', 'supply', 0.7, 0.35)
    const mid = duct('Supply Air', 'supply', 0.5, 0.3)
    const branch = duct('Supply Air', 'supply', 0.3, 0.22)
    const flex = flexDuct('Supply Air', 'supply', 0.11)
    const retTrunk = duct('Return Air', 'return', 0.6, 0.3)
    const retBranch = duct('Return Air', 'return', 0.3, 0.2)

    // Riser in the shaft, air handler on the floor, and two supply mains joined as a loop.
    run(s, duct('Supply Air', 'supply', 0.9, 0.5, false), 'Supply Riser', [[17.2, 10, 0], [17.2, 10, FLOOR_HEIGHT]])
    run(s, duct('Return Air', 'return', 0.9, 0.5, false), 'Return Riser', [[17.2, 14, 0], [17.2, 14, FLOOR_HEIGHT]])
    for (const [y, sign] of [[4.6, -1], [19.4, 1]]) {
      run(s, mid, 'Supply Duct', [[2, y, SUP], [14, y, SUP]])
      run(s, trunk, 'Supply Duct', [[14, y, SUP], [26, y, SUP]])
      run(s, mid, 'Supply Duct', [[26, y, SUP], [38, y, SUP]])
      for (const x of [14, 26]) tee(s, trunk, 'Supply Duct', [x, y, SUP], X)
      for (const x of ROOMS) {
        tee(s, x > 14 && x < 26 ? trunk : mid, 'Supply Duct', [x, y, SUP], X)
        const toFacade = y + sign * 2.4
        const toCorridor = y - sign * (x > CORE.x0 && x < CORE.x1 ? 2.2 : 4.4)
        for (const end of [toFacade, toCorridor]) {
          run(s, branch, 'Supply Branch', [[x, y, SUP], [x, end, SUP]])
          for (const side of [-1, 1]) {
            const at = [x + side, end, CEILING]
            run(s, flex, 'Flex Runout', [[x, end, SUP], [x + side, end, SUP], [x + side, end, CEILING + 0.18]])
            const column = ROOMS.indexOf(x) * 2 + (side + 3) / 2
            const row = [1, 2, 3, 4][(sign > 0 ? 2 : 0) + ((end === toFacade) === sign < 0 ? 0 : 1)]
            instance(s, 'IFCAIRTERMINAL', `Diffuser ${s.L} R${row}-C${column}`, at, 'diffuser', diffuserShape, { system: 'Supply Air', extra: '.DIFFUSER.' })
          }
          tee(s, branch, 'Supply Branch', [x, end, SUP], Y)
        }
        element(s, 'IFCUNITARYEQUIPMENT', label(s, 'VAV Box'), {
          origin: [x, y + sign * 1.0, SUP - 0.2],
          items: [box('hvacEquipment', [0, 0, 0], 0.55, 0.8, 0.4), box('hvacEquipment', [0.32, 0, 0.08], 0.1, 0.3, 0.22), cylinder('hvacEquipment', [0, -0.5, 0.2], 0.14, 0.1, Y, X)],
          system: 'Supply Air',
        })
      }
    }
    run(s, trunk, 'Supply Duct', [[14, 4.6, SUP], [14, 19.4, SUP]])
    run(s, trunk, 'Supply Duct', [[26, 4.6, SUP], [26, 19.4, SUP]])
    run(s, trunk, 'Supply Main', [[17.2, 10, SUP], [14, 10, SUP]])
    run(s, retTrunk, 'Return Main', [[17.2, 14, RET], [24.8, 14, RET], [24.8, 17.4, RET]])

    // Return: a main down each corridor with grilles in the rooms.
    for (const [y, dir] of [[7.45, -1], [16.55, 1]]) {
      run(s, retTrunk, 'Return Duct', [[4, y, RET], [36, y, RET]])
      for (const x of ROOMS.slice(1, -1)) {
        const end = y + dir * 4.6
        tee(s, retTrunk, 'Return Duct', [x + 0.6, y, RET], X)
        run(s, retBranch, 'Return Branch', [[x + 0.6, y, RET], [x + 0.6, end, RET]])
        instance(s, 'IFCAIRTERMINAL', label(s, 'Return Grille'), [x + 0.6, end, CEILING], 'grille', grilleShape, { system: 'Return Air', extra: '.GRILLE.' })
      }
    }
    run(s, retTrunk, 'Return Duct', [[24.8, 16.55, RET], [24.8, 7.45, RET]])

    // Air handling unit for the floor, beside the riser.
    const ahu = [box('hvacEquipment', [0, 0, 0.1], 1.5, 3.2, 1.6), box('steel', [0, 0, 0], 1.6, 3.3, 0.1)]
    for (const y of [-1.05, 0, 1.05]) ahu.push(box('hvacTerminal', [0.77, y, 0.3], 0.04, 0.9, 1.2), cylinder('frame', [0.79, y + 0.35, 0.9], 0.025, 0.05, X, Y))
    element(s, 'IFCUNITARYEQUIPMENT', `Air Handler ${s.L}`, { origin: [19.6, 10.4, 0], items: ahu, system: 'Supply Air', extra: '.AIRHANDLER.' })
    run(s, duct('Supply Air', 'supply', 0.7, 0.4, false), 'AHU Connection', [[19.6, 10.4, 1.7], [19.6, 10.4, SUP], [17.2, 10.4, SUP]])
    for (let i = 0; i < 2; i++) instance(s, 'IFCFAN', label(s, 'Exhaust Fan'), [22.6, 11.5 + i * 2.5, 2.95], 'fan', fanShape, { system: 'Exhaust Air' })
    run(s, duct('Exhaust Air', 'return', 0.25, 0.25), 'Exhaust Duct', [[22.6, 9, 2.95], [22.6, 15, 2.95]])
  }

  const fanShape = () => {
    const items = [box('hvacEquipment', [0, 0, -0.22], 0.7, 0.7, 0.44), cylinder('hvacEquipment', [0, 0, 0.22], 0.24, 0.18), extrude('hvacTerminal', ring(0.3, 0.04), [0, 0, 0.4], 0.06)]
    for (let i = 0; i < 8; i++) {
      const a = (i * Math.PI) / 4
      items.push(extrude('frame', rect(0.22, 0.05), [Math.cos(a) * 0.12, Math.sin(a) * 0.12, 0.41], 0.015, Z, [Math.cos(a), Math.sin(a), 0]))
    }
    return items
  }

  function roofPlant(s) {
    const top = FLOOR_HEIGHT
    for (const [i, x] of [[0, 8], [1, 28]]) {
      const items = [box('steel', [0, 0, 0], 6.2, 3.2, 0.2), box('hvacEquipment', [0, 0, 0.2], 6, 3, 1.9)]
      for (const u of [-2, 0, 2]) items.push(extrude('hvacTerminal', ring(0.7, 0.08), [u, 0, 2.1], 0.2), cylinder('frame', [u, 0, 2.1], 0.12, 0.18))
      for (let k = 0; k < 24; k++) items.push(box('frame', [-2.85 + k * 0.25, -1.52, 0.5], 0.08, 0.04, 1.3))
      element(s, 'IFCUNITARYEQUIPMENT', `Rooftop Unit ${i + 1}`, { origin: [x, 12, top], items, system: 'Supply Air', extra: '.ROOFTOPUNIT.' })
      for (let k = 0; k < 4; k++) instance(s, 'IFCFAN', label(s, 'Roof Fan'), [x - 2.4 + k * 1.6, 19, top + 0.22], 'fan', fanShape, { system: 'Exhaust Air' })
    }
    const z = top + 1.2
    run(s, duct('Supply Air', 'supply', 0.9, 0.5, false), 'Roof Supply Duct', [[11, 12, z], [15, 12, z], [15, 10, z], [17.2, 10, z], [17.2, 10, top]])
    run(s, duct('Return Air', 'return', 0.9, 0.5, false), 'Roof Return Duct', [[25, 12, z], [23, 12, z], [23, 17, z], [17.2, 17, z], [17.2, 14, z], [17.2, 14, top]])
  }

  // ---- plumbing ----

  function plumbing(s) {
    const CW = 3.26
    const cold = pipe('Domestic Cold Water', 'cold', 0.055)
    const hot = pipe('Domestic Hot Water', 'hot', 0.045)
    const recirc = pipe('Hot Water Return', 'hot', 0.025)
    const coldBranch = pipe('Domestic Cold Water', 'cold', 0.022)
    const hotBranch = pipe('Domestic Hot Water', 'hot', 0.022)
    const waste = pipe('Sanitary Waste', 'waste', 0.055)
    const stack = pipe('Sanitary Waste', 'waste', 0.08, false)
    const vent = pipe('Sanitary Vent', 'waste', 0.04, false)

    const riser = (service, name, x, y) => {
      segment(s, { ...service, hang: false }, `${name} ${s.L}`, [x, y, 0], [x, y, FLOOR_HEIGHT])
      tee(s, service, name, [x, y, service.system === 'Sanitary Waste' ? -0.45 : CW], Z)
    }
    riser(cold, 'CW Riser', 23.15, 8.6)
    riser(hot, 'HW Riser', 23.4, 8.6)
    riser(recirc, 'HWR Riser', 23.62, 8.6)
    riser(stack, 'Waste Stack', 23.4, 9.3)
    riser(vent, 'Vent Stack', 23.65, 9.3)

    // A sink against a partition in every perimeter room, fed from mains on both sides.
    for (const [side, main, sinkY, inward] of [
      ['South', 5.75, 0.6, 1],
      ['North', 18.25, DEPTH - 0.6, -1],
    ]) {
      const first = ROOMS[0] - 1
      run(s, cold, `${side} CW Main`, [[23.15, 8.6, CW], [23.15, main, CW], [first, main, CW]])
      run(s, hot, `${side} HW Main`, [[23.4, 8.6, CW - 0.1], [23.4, main + inward * 0.22, CW - 0.1], [first, main + inward * 0.22, CW - 0.1]])
      run(s, recirc, `${side} HWR Main`, [[23.62, 8.6, CW - 0.2], [23.62, main + inward * 0.4, CW - 0.2], [first, main + inward * 0.4, CW - 0.2]])
      run(s, cold, `${side} CW Main`, [[23.15, main, CW], [ROOMS.at(-1) + 1, main, CW]])
      run(s, hot, `${side} HW Main`, [[23.4, main + inward * 0.22, CW - 0.1], [ROOMS.at(-1) + 1, main + inward * 0.22, CW - 0.1]])
      run(s, waste, `${side} Waste Main`, [[first, main, -0.45], [23.4, main, -0.45], [23.4, 9.3, -0.45]])
      run(s, waste, `${side} Waste Main`, [[ROOMS.at(-1) + 1, main, -0.45], [23.4, main, -0.45]])
      for (const x of ROOMS) {
        const sx = x - 1.45
        const wallY = sinkY - inward * 0.3
        const ceiling = 2.98
        run(s, coldBranch, 'CW Branch', [[sx - 0.1, main, CW], [sx - 0.1, wallY, CW], [sx - 0.1, wallY, 0.6], [sx - 0.1, sinkY - inward * 0.15, 0.6]])
        run(s, hotBranch, 'HW Branch', [[sx + 0.1, main + inward * 0.22, CW - 0.1], [sx + 0.1, main + inward * 0.22, ceiling], [sx + 0.1, wallY, ceiling], [sx + 0.1, wallY, 0.55], [sx + 0.1, sinkY - inward * 0.15, 0.55]])
        run(s, pipe('Sanitary Waste', 'waste', 0.028), 'Waste Branch', [[sx, sinkY, 0.5], [sx, sinkY, -0.45], [sx, main, -0.45]])
        run(s, vent, 'Vent Branch', [[sx, sinkY - inward * 0.12, 0.5], [sx, wallY, 0.5], [sx, wallY, 3.15]])
        tee(s, cold, `${side} CW Main`, [sx - 0.1, main, CW], X)
        tee(s, hot, `${side} HW Main`, [sx + 0.1, main + inward * 0.22, CW - 0.1], X)
        tee(s, waste, `${side} Waste Main`, [sx, main, -0.45], X)
        instance(s, 'IFCSANITARYTERMINAL', label(s, 'Exam Sink'), [sx, sinkY, 0], 'sink', sinkShape, { ref: inward > 0 ? X : [-1, 0, 0], system: 'Domestic Water', extra: '.SINK.' })
      }
    }

    // Core toilets: a row of water closets and a row of lavatories.
    run(s, cold, 'Toilet CW', [[23.15, 8.6, CW], [23.15, 10.2, CW], [23.15, 10.2, 1.0], [23.15, 15.2, 1.0]])
    run(s, hot, 'Toilet HW', [[23.4, 8.6, CW - 0.1], [23.4, 9.9, CW - 0.1], [21.3, 9.9, CW - 0.1], [21.3, 9.9, 0.6], [21.3, 15.2, 0.6]])
    run(s, waste, 'Toilet Waste', [[23, 15.2, -0.35], [23, 9.3, -0.35], [23.4, 9.3, -0.35]])
    for (let i = 0; i < 5; i++) {
      const y = 10.8 + i
      instance(s, 'IFCSANITARYTERMINAL', label(s, 'Water Closet'), [22.7, y, 0], 'toilet', toiletShape, { ref: [0, 1, 0], system: 'Sanitary Waste', extra: '.TOILETPAN.' })
      run(s, coldBranch, 'Flush Supply', [[23.15, y + 0.15, 1.0], [22.92, y + 0.15, 1.0], [22.92, y + 0.15, 0.55]])
      run(s, waste, 'WC Waste', [[22.7, y, 0], [22.7, y, -0.35], [23, y, -0.35]])
      instance(s, 'IFCSANITARYTERMINAL', label(s, 'Lavatory'), [21.45, y, 0], 'sink', sinkShape, { ref: [0, -1, 0], system: 'Domestic Water', extra: '.WASHHANDBASIN.' })
      run(s, hotBranch, 'Lavatory HW', [[21.3, y - 0.1, 0.6], [21.45, y - 0.1, 0.6]])
      run(s, pipe('Sanitary Waste', 'waste', 0.028), 'Lavatory Waste', [[21.45, y, 0.45], [21.45, y, -0.35], [23, y, -0.35]])
    }
    if (s.n === 1) {
      for (let i = 0; i < 2; i++) {
        const x = 19 + i * 1.2
        element(s, 'IFCPIPEFITTING', `Water Heater ${i + 1}`, {
          origin: [x, 8.9, 0],
          items: [cylinder('hot', [0, 0, 0.1], 0.42, 1.7), cylinder('hot', [0, 0, 1.8], 0.15, 0.2), extrude('steel', ring(0.46, 0.05), [0, 0, 0], 0.1)],
          system: 'Domestic Hot Water',
        })
        run(s, hot, 'Heater Outlet', [[x, 8.9, 2], [x, 8.9, CW - 0.1], [23.4, 8.9, CW - 0.1], [23.4, 8.6, CW - 0.1]])
      }
    }
    if (s.n === STOREYS) for (const x of [23.4, 23.65]) segment(s, vent, label(s, 'Vent Through Roof'), [x, 9.3, FLOOR_HEIGHT], [x, 9.3, FLOOR_HEIGHT + 0.9])
  }

  // ---- electrical ----

  function electrical(s) {
    const TRAY = 3.24
    const main = tray(0.45)
    const secondary = tray(0.3)
    const lightingConduit = conduit(0.013)

    // Tray loop around the core, fed from the electrical room, with laterals toward the facades.
    run(s, tray(0.3), 'Cable Tray Riser', [[20.6, 15.4, 0], [20.6, 15.4, FLOOR_HEIGHT]])
    run(s, main, 'Cable Tray', [[20.6, 15.4, TRAY], [20.6, 17, TRAY], [37, 17, TRAY], [37, 6.95, TRAY], [3, 6.95, TRAY], [3, 17, TRAY], [20.6, 17, TRAY]])
    for (const x of [6, 14, 26, 34]) {
      for (const [from, to] of [[6.95, 1.6], [17, DEPTH - 1.6]]) {
        tee(s, main, 'Cable Tray', [x, from, TRAY], X)
        run(s, secondary, 'Cable Tray Lateral', [[x, from, TRAY], [x, to, TRAY]])
      }
    }

    // Room power: a home run from the tray down the partition to the switch and outlets.
    for (const [from, facade, inward] of [[6.95, 0, 1], [17, DEPTH, -1]]) {
      const corridorY = from === 6.95 ? ROOM_DEPTH : DEPTH - ROOM_DEPTH
      for (const x of ROOMS) {
        const face = corridorY - inward * 0.1
        const switchX = x + 0.55
        run(s, conduit(), 'Switch Conduit', [[switchX, from, TRAY - 0.08], [switchX, face, TRAY - 0.08], [switchX, face, 1.2]])
        instance(s, 'IFCELECTRICAPPLIANCE', label(s, 'Wall Switch'), [switchX, face, 1.14], 'device', receptacleShape, { system: 'Lighting' })
        for (const [i, dx] of [-1.88, 1.88].entries()) {
          const y = facade + inward * (2.4 + i * 1.6)
          run(s, conduit(), 'Power Conduit', [[x + 1.2, from, TRAY - 0.05 * i], [x + 1.2, y, TRAY - 0.05 * i], [x + dx, y, TRAY - 0.05 * i], [x + dx, y, 0.4]])
          instance(s, 'IFCELECTRICAPPLIANCE', label(s, 'Receptacle'), [x + dx, y, 0.3], 'device', receptacleShape, { ref: [0, 1, 0], system: 'Branch Power' })
        }
      }
    }

    // Lighting: troffers in the rooms, downlights in the corridors, and the conduit that chains them.
    const rows = [1.3, 3.7, 7.55, 11, 13, 16.45, 20.3, 22.7]
    rows.forEach((y, r) => {
      const corridor = r >= 2 && r <= 5
      const xs = []
      for (let x = 2, c = 1; x < WIDTH; x += 2, c++) {
        if (y > CORE.y0 && y < CORE.y1 && x >= CORE.x0 && x <= CORE.x1) continue
        xs.push(x)
        instance(s, 'IFCLIGHTFIXTURE', `${corridor ? 'Downlight' : 'Troffer'} ${s.L} R${r + 1}-C${c}`, [x, y, CEILING], corridor ? 'downlight' : 'troffer', corridor ? downlightShape : trofferShape, {
          system: 'Lighting',
          extra: corridor ? '.POINTSOURCE.' : '.DIRECTIONSOURCE.',
        })
      }
      for (let i = 1; i < xs.length; i++) {
        if (xs[i] - xs[i - 1] > 2) continue
        const z = CEILING + 0.17
        run(s, lightingConduit, 'Lighting Conduit', [[xs[i - 1], y, z], [xs[i - 1], y + 0.2, z], [xs[i], y + 0.2, z], [xs[i], y, z]])
      }
      run(s, lightingConduit, 'Lighting Home Run', [[xs[0], y, CEILING + 0.17], [xs[0] - 0.4, y, CEILING + 0.17], [xs[0] - 0.4, y, TRAY], [3, y, TRAY]])
    })

    // Electrical room.
    for (let i = 0; i < 3; i++) {
      const x = 18.75 + i * 0.95
      instance(s, 'IFCELECTRICDISTRIBUTIONBOARD', `Panel ${s.L}-${['LP', 'PP', 'EP'][i]}`, [x, 15.75, 0.4], 'panel', panelShape, { ref: [-1, 0, 0], system: 'Power Distribution', extra: '.DISTRIBUTIONBOARD.' })
      for (const dx of [-0.2, 0, 0.2]) run(s, conduit(0.027), 'Feeder Conduit', [[x + dx, 15.75, 1.8], [x + dx, 15.75, TRAY - 0.1], [20.6 + dx, 15.75, TRAY - 0.1]])
    }
  }

  for (const s of storeys) {
    structure(s)
    architecture(s)
    hvac(s)
    plumbing(s)
    electrical(s)
  }
  roofPlant(storeys.at(-1))

  for (const { usage, walls } of materials.values()) emit(`IFCRELASSOCIATESMATERIAL(${guid()},${owner},$,$,${list(walls)},${usage})`)
  for (const s of storeys) emit(`IFCRELCONTAINEDINSPATIALSTRUCTURE(${guid()},${owner},$,$,${list(s.elements)},${s.ref})`)

  return [
    'ISO-10303-21;',
    'HEADER;',
    "FILE_DESCRIPTION(('ViewDefinition [ReferenceView]'),'2;1');",
    `FILE_NAME(${str(FILE_NAME)},'2026-11-18T00:00:00',(''),(''),'EasyFTP demo model generator','EasyFTP demo model generator','');`,
    "FILE_SCHEMA(('IFC4'));",
    'ENDSEC;',
    'DATA;',
    ...lines,
    'ENDSEC;',
    'END-ISO-10303-21;',
    '',
  ].join('\n')
}

const output = path.resolve(process.argv[2] ?? DEFAULT_OUTPUT)
const text = build()
fs.mkdirSync(path.dirname(output), { recursive: true })
fs.writeFileSync(output, text)
console.log(`Wrote ${output} (${(text.length / 1e6).toFixed(2)} MB)`)
