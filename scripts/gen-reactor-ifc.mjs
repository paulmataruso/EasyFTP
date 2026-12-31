#!/usr/bin/env node
// SPDX-License-Identifier: AGPL-3.0-only

// Generates the nuclear plant demo model (IFC4, SI metres) used by the CAD preview demo: a generic four-loop
// pressurized-water plant with containment, turbine hall, auxiliary, fuel and diesel buildings, yard and cooling
// towers. It is an invented plant-layout illustration, not engineering data of any real reactor. Self-made, no
// dependencies, and the output is deterministic. Check it with scripts/verify-reactor-ifc.mjs.
//
//   node scripts/gen-reactor-ifc.mjs [output.ifc]
//
// All geometry is tessellated here (IfcTriangulatedFaceSet) and shared through IfcMappedItem. The viewer bakes
// every instance into real vertices (3 per triangle), so triangle counts per shape are kept deliberately low.

/* global console, URL */
import { createHash } from 'node:crypto'
import fs from 'node:fs'
import path from 'node:path'
import process from 'node:process'
import { fileURLToPath } from 'node:url'

export const FILE_NAME = 'Unit 1 Nuclear Plant - Full Plant Model.ifc'
const DEFAULT_OUTPUT = fileURLToPath(new URL(`../web/e2e/fixtures/cad/${FILE_NAME}`, import.meta.url))

const CT = { r: 24, wall: 1.2, height: 46, rpvR: 2.6, sgRadius: 14, loops: [45, 135, 225, 315] }
const TB = { x0: 34, x1: 134, y0: -28, y1: 28, deck: 12, roof: 30, bayX: 10, bayY: 14, axis: 16.5 }
const AB = { x0: -30, x1: 30, y0: 30, y1: 66, roof: 18, bay: 6 }
const FB = { x0: -70, x1: -32, y0: -20, y1: 22, roof: 24, deck: 12 }
const DG = { x0: -70, x1: -32, y0: -66, y1: -30, roof: 9 }
const TOWER = { x: 205, ys: [58, -58], base: 36, throat: 22, top: 25, throatZ: 56, height: 74 }

// name: [r, g, b, transparency]
const COLORS = {
  concrete: [0.74, 0.71, 0.66, 0.78],
  dome: [0.8, 0.77, 0.72, 0.86],
  wall: [0.72, 0.68, 0.6, 0.7],
  cladding: [0.55, 0.66, 0.74, 0.82],
  slab: [0.62, 0.6, 0.56, 0.55],
  basemat: [0.45, 0.43, 0.4, 0],
  grating: [0.4, 0.43, 0.46, 0],
  tower: [0.8, 0.78, 0.73, 0.4],
  road: [0.2, 0.2, 0.22, 0],
  water: [0.1, 0.45, 0.75, 0.55],
  glass: [0.6, 0.8, 0.92, 0.6],
  door: [0.55, 0.38, 0.22, 0],
  steel: [0.38, 0.45, 0.56, 0],
  rail: [0.95, 0.78, 0.1, 0],
  dark: [0.18, 0.2, 0.24, 0],
  metal: [0.66, 0.68, 0.72, 0],
  bolt: [0.3, 0.3, 0.33, 0],
  vessel: [0.58, 0.62, 0.68, 0],
  rcs: [0.82, 0.14, 0.12, 0],
  ms: [0.92, 0.5, 0.16, 0],
  fw: [0.13, 0.4, 0.88, 0],
  cvcs: [0.55, 0.25, 0.75, 0],
  si: [0.55, 0.82, 0.14, 0],
  sw: [0.05, 0.6, 0.46, 0],
  cw: [0.06, 0.34, 0.4, 0],
  sfp: [0.3, 0.75, 0.88, 0],
  turbine: [0.24, 0.55, 0.42, 0],
  generator: [0.2, 0.36, 0.66, 0],
  diesel: [0.72, 0.6, 0.18, 0],
  duct: [0.9, 0.72, 0.18, 0],
  hvacUnit: [0.76, 0.6, 0.2, 0],
  tray: [0.93, 0.42, 0.08, 0],
  cable: [0.1, 0.1, 0.12, 0],
  panel: [0.6, 0.1, 0.08, 0],
  transformer: [0.44, 0.5, 0.48, 0],
  porcelain: [0.5, 0.24, 0.14, 0],
  light: [1.0, 0.94, 0.7, 0],
  beige: [0.82, 0.8, 0.74, 0],
  benchTop: [0.26, 0.28, 0.32, 0],
  screen: [0.1, 0.32, 0.22, 0],
  ledr: [0.95, 0.22, 0.17, 0],
  ledg: [0.3, 0.92, 0.42, 0],
  ledw: [1.0, 0.96, 0.82, 0],
  chair: [0.1, 0.11, 0.13, 0],
  tile: [0.52, 0.54, 0.57, 0],
  ceiling: [0.91, 0.91, 0.88, 0],
  copper: [0.72, 0.45, 0.2, 0],
}

/** System name by the tag that starts every element name. */
const SYSTEMS = {
  RCS: 'RCS',
  MS: 'Main Steam',
  FW: 'Feedwater',
  CVCS: 'CVCS',
  SI: 'Safety Injection',
  SW: 'Service Water',
  EL: 'Electrical',
  HVAC: 'HVAC',
  ST: 'Structural',
  CTMT: 'Containment',
  TG: 'Turbine Generator',
  CW: 'Circulating Water',
  SF: 'Spent Fuel',
  EDG: 'Emergency Power',
}

// ---- vectors -----------------------------------------------------------------------------------------------------

const add = (a, b) => [a[0] + b[0], a[1] + b[1], a[2] + b[2]]
const sub = (a, b) => [a[0] - b[0], a[1] - b[1], a[2] - b[2]]
const mul = (a, s) => [a[0] * s, a[1] * s, a[2] * s]
const dot = (a, b) => a[0] * b[0] + a[1] * b[1] + a[2] * b[2]
const cross = (a, b) => [a[1] * b[2] - a[2] * b[1], a[2] * b[0] - a[0] * b[2], a[0] * b[1] - a[1] * b[0]]
const length = (a) => Math.hypot(a[0], a[1], a[2])
const unit = (a) => mul(a, 1 / length(a))
const X = [1, 0, 0]
const Y = [0, 1, 0]
const Z = [0, 0, 1]
const TAU = Math.PI * 2
const rad = (deg) => (deg * Math.PI) / 180
const polar = (r, deg, z = 0) => [r * Math.cos(rad(deg)), r * Math.sin(rad(deg)), z]
const range = (n) => Array.from({ length: n }, (_, i) => i)
const steps = (from, to, step) => range(Math.floor((to - from) / step + 1e-6) + 1).map((i) => from + i * step)
/** Two unit vectors square to d and to each other, with u × v = d. */
const frame = (d) => {
  const u = unit(cross(Math.abs(d[2]) > 0.9 ? Y : Z, d))
  return [u, cross(d, u)]
}

// ---- mesh builder ------------------------------------------------------------------------------------------------

/** Triangles grouped by colour, outward faces counter-clockwise. */
class Mesh {
  parts = new Map()

  part(color) {
    let p = this.parts.get(color)
    if (!p) this.parts.set(color, (p = { points: [], index: new Map(), faces: [] }))
    return p
  }

  tri(color, a, b, c) {
    const p = this.part(color)
    const id = (v) => {
      const key = v.map((x) => +x.toFixed(3)).join()
      let i = p.index.get(key)
      if (i === undefined) p.index.set(key, (i = p.points.push(key)))
      return i
    }
    const f = [id(a), id(b), id(c)]
    if (f[0] !== f[1] && f[1] !== f[2] && f[0] !== f[2]) p.faces.push(f)
    return this
  }

  quad(color, a, b, c, d) {
    return this.tri(color, a, b, c).tri(color, a, c, d)
  }

  /** A hexahedron from its bottom loop (counter-clockwise from above) and top loop. */
  hexa(color, b, t) {
    this.quad(color, b[3], b[2], b[1], b[0]).quad(color, t[0], t[1], t[2], t[3])
    for (let i = 0; i < 4; i++) this.quad(color, b[i], b[(i + 1) % 4], t[(i + 1) % 4], t[i])
    return this
  }

  /** A box from its centre in plan and its bottom. */
  box(color, [x, y, z], w, d, h) {
    const loop = (zz) => [[x - w / 2, y - d / 2, zz], [x + w / 2, y - d / 2, zz], [x + w / 2, y + d / 2, zz], [x - w / 2, y + d / 2, zz]]
    return this.hexa(color, loop(z), loop(z + h))
  }

  /** A square bar between two points. */
  bar(color, a, b, t, t2 = t) {
    const [u, v] = frame(unit(sub(b, a)))
    const loop = (c) => [[-1, -1], [1, -1], [1, 1], [-1, 1]].map(([i, j]) => add(c, add(mul(u, (i * t) / 2), mul(v, (j * t2) / 2))))
    return this.hexa(color, loop(a), loop(b))
  }

  /** A cone or cylinder from a (radius r0) to b (radius r1). */
  tube(color, a, b, r0, r1 = r0, n = 8, { capA = true, capB = true } = {}) {
    const d = unit(sub(b, a))
    const [u, v] = frame(d)
    const at = (c, r, i) => add(c, add(mul(u, r * Math.cos((i * TAU) / n)), mul(v, r * Math.sin((i * TAU) / n))))
    for (let i = 0; i < n; i++) {
      this.quad(color, at(a, r0, i), at(a, r0, i + 1), at(b, r1, i + 1), at(b, r1, i))
      if (capA && i > 0 && i < n - 1) this.tri(color, at(a, r0, 0), at(a, r0, i + 1), at(a, r0, i))
      if (capB && i > 0 && i < n - 1) this.tri(color, at(b, r1, 0), at(b, r1, i), at(b, r1, i + 1))
    }
    return this
  }

  /** A surface of revolution about the vertical through c; profile is [radius, height] from bottom to top. */
  revolve(color, c, profile, n, from = 0, to = 360) {
    const at = ([r, z], i) => add(c, polar(r, from + ((to - from) * i) / n, z))
    for (let k = 0; k + 1 < profile.length; k++)
      for (let i = 0; i < n; i++) this.quad(color, at(profile[k], i), at(profile[k], i + 1), at(profile[k + 1], i + 1), at(profile[k + 1], i))
    return this
  }

  /** A solid ring sector between two radii and two heights. */
  sector(color, c, r0, r1, z0, z1, from, to, n) {
    for (let i = 0; i < n; i++) {
      const a = from + ((to - from) * i) / n
      const b = from + ((to - from) * (i + 1)) / n
      const loop = (z) => [add(c, polar(r0, a, z)), add(c, polar(r1, a, z)), add(c, polar(r1, b, z)), add(c, polar(r0, b, z))]
      this.hexa(color, loop(z0), loop(z1))
    }
    return this
  }

  /** A torus, or the part of one swept from angle 0, in the plane of u and v. */
  torus(color, c, u, v, R, r, n, m, sweep = TAU) {
    const w = cross(u, v)
    const at = (i, j) => {
      const a = (sweep * i) / n
      const out = add(mul(u, Math.cos(a)), mul(v, Math.sin(a)))
      const b = (j * TAU) / m
      return add(c, add(mul(out, R + r * Math.cos(b)), mul(w, r * Math.sin(b))))
    }
    for (let i = 0; i < n; i++) for (let j = 0; j < m; j++) this.quad(color, at(i, j), at(i + 1, j), at(i + 1, j + 1), at(i, j + 1))
    return this
  }

  /** n bolts on a circle of radius r around p, pointing along d. */
  bolts(p, d, r, n, size, len) {
    const [u, v] = frame(d)
    for (let i = 0; i < n; i++) {
      const c = add(p, add(mul(u, r * Math.cos((i * TAU) / n)), mul(v, r * Math.sin((i * TAU) / n))))
      this.tube('bolt', sub(c, mul(d, len / 2)), add(c, mul(d, len / 2)), size, size, 4)
    }
    return this
  }
}

// ---- model -------------------------------------------------------------------------------------------------------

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
    const s = String(Math.abs(v) < 5e-4 ? 0 : +v.toFixed(3))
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
    let n = BigInt('0x' + createHash('md5').update(`unit-one-plant-${guids++}`).digest('hex'))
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
  const project = emit(`IFCPROJECT(${root('Unit 1 Nuclear Plant (demo)')},$,$,$,(${context}),${unitSet})`)
  const localPlacement = (parent, origin, axis, ref) => emit(`IFCLOCALPLACEMENT(${parent},${axis3(origin, axis, ref)})`)
  const sitePlacement = localPlacement('$', [0, 0, 0])
  const site = emit(`IFCSITE(${root('Plant Site')},$,${sitePlacement},$,$,.ELEMENT.,$,$,$,$,$)`)

  const buildings = []
  const building = (name, levels) => {
    const placement = localPlacement(sitePlacement, [0, 0, 0])
    const ref = emit(`IFCBUILDING(${root(name)},$,${placement},$,$,.ELEMENT.,$,$,$)`)
    const storeys = levels.map(([level, z]) => {
      const full = `${name} - ${level}`
      const at = localPlacement(placement, [0, 0, z])
      return { z, placement: at, ref: emit(`IFCBUILDINGSTOREY(${root(full)},$,${at},$,$,.ELEMENT.,${num(z)})`), elements: [] }
    })
    emit(`IFCRELAGGREGATES(${guid()},${owner},$,$,${ref},${list(storeys.map((s) => s.ref))})`)
    const b = { name, ref, storeys }
    buildings.push(b)
    return b
  }

  const ctmt = building('Containment', [['Basemat -4m', -4], ['Grade 0m', 0], ['Mezzanine +6m', 6], ['Operating Deck +12m', 12], ['Upper +24m', 24], ['Dome +40m', 40]])
  const turb = building('Turbine Hall', [['Grade 0m', 0], ['Mezzanine +6m', 6], ['Turbine Deck +12m', 12], ['Roof +30m', 24]])
  const aux = building('Auxiliary', [['Grade 0m', 0], ['Mezzanine +6m', 6], ['Operating Deck +12m', 12], ['Roof +18m', 17.5]])
  const fuel = building('Fuel Handling', [['Pool Floor -10m', -10], ['Grade 0m', 0], ['Operating Deck +12m', 12], ['Roof +24m', 21]])
  const dgb = building('Diesel Generator', [['Grade 0m', 0], ['Roof +9m', 8]])
  const yard = building('Yard', [['Grade 0m', 0], ['Pipe Racks +6m', 5]])
  const cool = building('Cooling', [['Grade 0m', 0], ['Fill +8m', 6], ['Tower Shell +20m', 16]])

  emit(`IFCRELAGGREGATES(${guid()},${owner},$,$,${project},(${site}))`)
  emit(`IFCRELAGGREGATES(${guid()},${owner},$,$,${site},${list(buildings.map((b) => b.ref))})`)

  // ---- shapes and elements ----
  const styles = {}
  for (const [name, [r, g, b, t]] of Object.entries(COLORS)) {
    const rgb = emit(`IFCCOLOURRGB($,${num(r)},${num(g)},${num(b)})`)
    const rendering = emit(`IFCSURFACESTYLERENDERING(${rgb},${num(t)},$,$,$,$,$,$,.NOTDEFINED.)`)
    styles[name] = emit(`IFCSURFACESTYLE(${str(name)},.BOTH.,(${rendering}))`)
  }

  const shapes = new Map()
  let triangles = 0
  /** The mapped item for a shape: built by make(mesh) the first time its key is seen. */
  const shape = (key, make) => {
    let entry = shapes.get(key)
    if (!entry) {
      const mesh = new Mesh()
      make(mesh)
      let tris = 0
      const items = [...mesh.parts].map(([color, p]) => {
        const points = emit(`IFCCARTESIANPOINTLIST3D((${p.points.map((s) => `(${s.split(',').map((v) => num(+v)).join(',')})`).join(',')}))`)
        const set = emit(`IFCTRIANGULATEDFACESET(${points},$,$,(${p.faces.map((f) => `(${f})`).join(',')}),$)`)
        emit(`IFCSTYLEDITEM(${set},(${styles[color]}),$)`)
        tris += p.faces.length
        return set
      })
      const rep = emit(`IFCSHAPEREPRESENTATION(${context},'Body','Tessellation',${list(items)})`)
      const map = emit(`IFCREPRESENTATIONMAP(${axis3([0, 0, 0])},${rep})`)
      const op = emit(`IFCCARTESIANTRANSFORMATIONOPERATOR3D($,$,${point([0, 0, 0])},1.,$)`)
      const item = emit(`IFCMAPPEDITEM(${map},${op})`)
      const body = emit(`IFCSHAPEREPRESENTATION(${context},'Body','MappedRepresentation',(${item}))`)
      shapes.set(key, (entry = { definition: emit(`IFCPRODUCTDEFINITIONSHAPE($,$,(${body}))`), tris }))
    }
    return entry
  }

  const systems = new Map(Object.keys(SYSTEMS).map((tag) => [tag, []]))
  const counters = new Map()
  const EXTRA = { IFCDOOR: '2.2,1.2,.DOOR.,.SINGLE_SWING_LEFT.,$', IFCWINDOW: '1.6,2.4,.WINDOW.,.NOTDEFINED.,$' }
  let count = 0

  /**
   * One element. `what` is "TAG-KIND" (TAG names the system); at is absolute, and the storey is the one of the
   * building whose elevation is at or below `level` (default: at's height).
   */
  const element = (bld, type, what, at, key, make, { axis = Z, ref = X, level = at[2] } = {}) => {
    const tag = what.slice(0, what.indexOf('-'))
    const n = (counters.get(what) ?? 0) + 1
    counters.set(what, n)
    const storey = bld.storeys.findLast((s) => s.z <= level + 0.05) ?? bld.storeys[0]
    const { definition, tris } = shape(key, make)
    const placement = localPlacement(storey.placement, [at[0], at[1], at[2] - storey.z], axis, ref)
    const extra = type === 'IFCFLOWSTORAGEDEVICE' ? '' : `,${EXTRA[type] ?? '.NOTDEFINED.'}`
    const id = emit(`${type}(${guid()},${owner},'${what}-${String(n).padStart(2, '0')}',$,'${SYSTEMS[tag]}',${placement},${definition},$${extra})`)
    storey.elements.push(id)
    systems.get(tag).push(id)
    triangles += tris
    count++
    return id
  }
  /** A unique element modelled directly in absolute coordinates. */
  let solo = 0
  const fixed = (bld, type, what, level, make) => element(bld, type, what, [0, 0, 0], `solo${solo++}`, make, { level })

  const k = (...v) => v.map((x) => (Array.isArray(x) ? x.map((n) => n.toFixed(3)).join('/') : typeof x === 'number' ? x.toFixed(3) : x)).join(' ')

  // ---- pipes, ducts, trays, steel ----

  const sides = (r) => (r >= 0.7 ? 20 : r >= 0.3 ? 14 : r >= 0.12 ? 10 : 6)

  /**
   * A motor-operated valve (MOV): flanged body and yoke, an electric actuator (gearbox + motor can + limit-switch
   * compartment + override handwheel), a flow transmitter tapped off the body, and a local control conduit running
   * from the actuator to a terminal box and down toward the cable trench — i.e. every valve is powered and wired.
   */
  function valve(bld, tag, color, at, d, r) {
    const up = Math.abs(d[2]) > 0.9 ? Y : Z
    const side = unit(cross(up, d))
    // local frame: up (stem), side (horizontal across the pipe), d (pipe axis); offsets are in units of r.
    const P = (uu, ss, dd) => add(add(mul(up, r * uu), mul(side, r * ss)), mul(d, r * dd))
    element(bld, 'IFCVALVE', `${tag}-VLV`, at, k('valve', color, d, r), (m) => {
      const n = sides(r)
      const n2 = Math.max(6, n)
      const L = r * 1.8
      m.tube(color, mul(d, -L), mul(d, L), r * 1.3, r * 1.3, n)
      for (const s of [-1, 1]) {
        m.tube('metal', mul(d, s * L), mul(d, s * (L + r * 0.3)), r * 1.75, r * 1.75, n)
        m.bolts(mul(d, s * (L + r * 0.15)), d, r * 1.55, 8, r * 0.09, r * 0.55)
      }
      // bonnet, yoke and rising stem
      m.tube(color, [0, 0, 0], mul(up, r * 2.4), r * 0.9, r * 0.6, n)
      m.tube('metal', mul(up, r * 2.4), mul(up, r * 2.7), r * 0.95, r * 0.95, n)
      m.tube('metal', mul(up, r * 2.7), mul(up, r * 4.0), r * 0.16, r * 0.16, 6)
      // electric actuator: gear housing, gearbox barrel, horizontal motor can with fan cowl
      m.tube('metal', P(4.0, 0, 0), P(4.8, 0, 0), r * 0.5, r * 0.78, n2)
      m.tube('generator', P(4.8, 0, 0), P(6.0, 0, 0), r * 0.92, r * 0.92, n2)
      m.tube('metal', P(6.0, 0, 0), P(6.2, 0, 0), r * 0.72, r * 0.72, n2)
      m.tube('generator', P(5.2, 0, 0), P(5.2, 2.5, 0), r * 0.55, r * 0.55, n2)
      m.tube('dark', P(5.2, 2.5, 0), P(5.2, 2.85, 0), r * 0.6, r * 0.52, n2)
      // limit-switch / control compartment on the pipe-axis face (square prism)
      m.tube('dark', P(5.2, 0, -0.75), P(5.2, 0, 0.75), r * 0.5, r * 0.5, 4)
      // declutch override handwheel on top, horizontal
      const hub = P(6.5, 0, 0)
      const v2 = unit(cross(up, side))
      m.torus('rail', hub, side, v2, r * 0.82, r * 0.09, 12, 4)
      for (let i = 0; i < 4; i++) m.bar('rail', hub, add(hub, add(mul(side, r * 0.82 * Math.cos((i * TAU) / 4)), mul(v2, r * 0.82 * Math.sin((i * TAU) / 4)))), r * 0.07)
      // flow transmitter: tap off the body, two-chamber head, signal down to the terminal box
      m.tube('metal', P(0.4, 0, 0.6), P(2.0, -1.3, 0.6), r * 0.14, r * 0.14, 6)
      m.tube('ledw', P(1.7, -1.3, 0.1), P(1.7, -1.3, 1.1), r * 0.42, r * 0.42, n2)
      m.tube('dark', P(1.7, -1.3, 1.1), P(1.7, -1.3, 1.5), r * 0.3, r * 0.3, 6)
      m.tube('cable', P(1.7, -1.3, 0.1), P(1.0, -1.3, -1.4), r * 0.07, r * 0.07, 5, { capA: false, capB: false })
      // local control conduit from the actuator to a terminal box on the body, then a cable drop toward the trench
      m.tube('metal', P(5.0, 0.7, 0), P(0.9, 0.7, 0), r * 0.13, r * 0.13, 6, { capA: false, capB: false })
      m.tube('panel', P(0.2, 0.95, 0), P(1.5, 0.95, 0), r * 0.52, r * 0.52, 4)
      m.tube('cable', P(0.2, 0.95, 0), P(-1.6, 0.95, 0), r * 0.1, r * 0.1, 5, { capA: false, capB: false })
    })
  }

  function flange(bld, tag, color, at, d, r) {
    element(bld, 'IFCPIPEFITTING', `${tag}-FLG`, at, k('flange', color, d, r), (m) => {
      const n = sides(r)
      for (const s of [-1, 1]) m.tube(color, mul(d, s * r * 0.04), mul(d, s * r * 0.3), r * 1.45, r * 1.45, n)
      m.bolts([0, 0, 0], d, r * 1.25, r >= 0.3 ? 16 : 8, r * 0.075, r * 0.85)
    })
  }

  /** A hanger clamp with a pair of rods, or a stanchion down to `floor`. */
  function support(bld, tag, at, d, r, floor) {
    const drop = floor === undefined ? 0 : at[2] - r - floor
    element(bld, 'IFCMEMBER', `${tag}-SUP`, at, k('support', d, r, drop), (m) => {
      const [u, v] = frame(d)
      m.torus('steel', [0, 0, 0], u, v, r * 1.12, Math.max(r * 0.09, 0.012), 10, 4)
      if (drop > 0) {
        m.bar('steel', [0, 0, -r], [0, 0, -r - drop], Math.max(r * 0.35, 0.08))
        m.box('steel', [0, 0, -r - drop], Math.max(r * 1.4, 0.3), Math.max(r * 1.4, 0.3), 0.05)
      } else {
        for (const s of [-1, 1]) m.bar('steel', mul(u, s * r * 1.12), add(mul(u, s * r * 1.12), [0, 0, r + 0.9]), Math.max(r * 0.1, 0.02))
        m.bar('steel', add(mul(u, -r * 1.4), [0, 0, r + 0.9]), add(mul(u, r * 1.4), [0, 0, r + 0.9]), Math.max(r * 0.2, 0.05))
      }
    })
  }

  /**
   * A pipe through the given points: lengths split at joints with weld beads, swept bends, flanges, hangers and
   * in-line valves. opts: joint, flange (every n joints), support (spacing), floor (stanchions), valves (count per
   * straight over 4 m), bend (radius).
   */
  function pipe(bld, tag, color, r, points, { joint = Math.max(1.5, r * 5), flanges = 3, supports = Math.max(2.4, r * 9), floor, valves = 0, bend = r * 2.6 } = {}) {
    const pts = points.filter((p, i) => i === 0 || length(sub(p, points[i - 1])) > 0.05)
    const dirs = pts.slice(1).map((p, i) => unit(sub(p, pts[i])))
    const bends = pts.map((_, i) => {
      if (i === 0 || i === pts.length - 1) return null
      const phi = Math.acos(Math.max(-1, Math.min(1, dot(dirs[i - 1], dirs[i]))))
      if (phi < 0.05 || phi > 3.0) return null
      const half = Math.tan(phi / 2)
      const t = Math.min(bend * half, length(sub(pts[i], pts[i - 1])) * 0.45, length(sub(pts[i + 1], pts[i])) * 0.45)
      return { phi, t, R: t / half }
    })
    let joints = 0
    dirs.forEach((d, i) => {
      const from = add(pts[i], mul(d, bends[i]?.t ?? 0))
      const to = sub(pts[i + 1], mul(d, bends[i + 1]?.t ?? 0))
      const L = length(sub(to, from))
      if (L > 0.02) {
        const parts = Math.ceil(L / joint - 1e-6)
        const each = L / parts
        const ref = frame(d)[0]
        for (let j = 0; j < parts; j++) {
          const a = add(from, mul(d, each * j))
          element(bld, 'IFCPIPESEGMENT', `${tag}-LINE`, a, k('pipe', color, r, each), (m) => {
            m.tube(color, [0, 0, 0], [0, 0, each], r, r, sides(r), { capA: false, capB: false })
            m.tube('metal', [0, 0, each - Math.min(0.05, r * 0.3)], [0, 0, each], r * 1.07, r * 1.07, sides(r), { capA: false, capB: false })
          }, { axis: d, ref })
          joints++
          if (flanges && joints % flanges === 0 && j < parts - 1) flange(bld, tag, color, add(a, mul(d, each)), d, r)
        }
        if (valves && L > 4 && Math.abs(d[2]) < 0.9) for (let j = 1; j <= valves; j++) valve(bld, tag, color, add(from, mul(d, (L * j) / (valves + 1))), d, r)
        if (supports && Math.abs(d[2]) < 0.5) for (let s = supports / 2; s < L; s += supports) support(bld, tag, add(from, mul(d, s)), d, r, floor)
      }
      const next = bends[i + 1]
      if (next) {
        const d2 = dirs[i + 1]
        const { phi, t, R } = next
        element(bld, 'IFCPIPEFITTING', `${tag}-ELB`, pts[i + 1], k('elbow', color, r, R, d, d2), (m) => {
          const nv = unit(sub(d2, mul(d, Math.cos(phi))))
          const center = add(mul(d, -t), mul(nv, R))
          m.torus(color, center, mul(nv, -1), d, R, r, Math.max(3, Math.round(phi * 4)), sides(r), phi)
        })
      }
    })
  }

  /** A rectangular duct, in flanged lengths, with a bend box at each corner and hangers. */
  function duct(bld, points, w, h, { grilles = 0 } = {}) {
    points.slice(1).forEach((b, i) => {
      const a = points[i]
      const d = unit(sub(b, a))
      const L = length(sub(b, a))
      const parts = Math.ceil(L / 1.5)
      const each = L / parts
      const vertical = Math.abs(d[2]) > 0.9
      const ref = vertical ? X : unit(cross(Z, d))
      for (let j = 0; j < parts; j++) {
        const p = add(a, mul(d, each * j))
        element(bld, 'IFCDUCTSEGMENT', 'HVAC-DUCT', p, k('duct', w, h, each), (m) => {
          m.box('duct', [0, 0, 0], w, h, each)
          for (const z of [0, each - 0.05]) m.box('hvacUnit', [0, 0, z], w + 0.1, h + 0.1, 0.05)
          m.bar('hvacUnit', [-w / 2, h / 2 + 0.01, 0], [w / 2, h / 2 + 0.01, each], 0.03)
        }, { axis: d, ref })
        if (!vertical) {
          const hang = add(p, mul(d, each / 2))
          element(bld, 'IFCMEMBER', 'HVAC-HGR', hang, k('dhgr', w, h, ref), (m) => {
            m.bar('steel', add(mul(ref, -w / 2 - 0.1), [0, 0, -h / 2 - 0.08]), add(mul(ref, w / 2 + 0.1), [0, 0, -h / 2 - 0.08]), 0.06)
            for (const s of [-1, 1]) m.bar('steel', add(mul(ref, s * (w / 2 + 0.07)), [0, 0, -h / 2 - 0.08]), add(mul(ref, s * (w / 2 + 0.07)), [0, 0, h / 2 + 0.7]), 0.025)
          })
        }
        if (grilles && !vertical && j % grilles === 1) {
          element(bld, 'IFCAIRTERMINAL', 'HVAC-GRL', add(p, [0, 0, -h / 2 - 0.3]), 'grille', (m) => {
            m.tube('duct', [0, 0, 0.1], [0, 0, 0.3], 0.15, 0.15, 8)
            m.box('hvacUnit', [0, 0, 0.04], 0.6, 0.6, 0.08)
            for (let s = -3; s <= 3; s++) m.box('dark', [0, s * 0.075, 0], 0.54, 0.025, 0.04)
          })
        }
      }
      if (i > 0) {
        element(bld, 'IFCDUCTFITTING', 'HVAC-BEND', a, k('dbend', w, h), (m) => {
          m.box('duct', [0, 0, -h / 2], Math.max(w, h) + 0.06, Math.max(w, h) + 0.06, h)
          m.box('hvacUnit', [0, 0, h / 2], Math.max(w, h) * 0.6, Math.max(w, h) * 0.6, 0.05)
        })
      }
    })
  }

  /** A ladder cable tray with cables, hangers and elbows at corners. */
  function tray(bld, points, w = 0.6, { hang = true, fill = 5 } = {}) {
    points.slice(1).forEach((b, i) => {
      const a = points[i]
      const d = unit(sub(b, a))
      const L = length(sub(b, a))
      const parts = Math.ceil(L / 2)
      const each = L / parts
      const vertical = Math.abs(d[2]) > 0.9
      const ref = vertical ? X : unit(cross(Z, d))
      for (let j = 0; j < parts; j++) {
        element(bld, 'IFCCABLECARRIERSEGMENT', 'EL-TRAY', add(a, mul(d, each * j)), k('tray', w, each, fill), (m) => {
          for (const s of [-1, 1]) m.box('tray', [(s * w) / 2, 0, 0], 0.035, 0.11, each)
          for (let z = 0.15; z < each; z += 0.3) m.box('tray', [0, -0.045, z], w, 0.02, 0.05)
          for (let c = 0; c < fill; c++) {
            const x = -w / 2 + 0.07 + (c * (w - 0.14)) / Math.max(1, fill - 1)
            m.tube(c % 3 === 2 ? 'panel' : 'cable', [x, -0.01, 0], [x, -0.01, each], 0.028, 0.028, 4, { capA: false, capB: false })
          }
        }, { axis: d, ref })
        if (hang && !vertical) {
          element(bld, 'IFCMEMBER', 'EL-HGR', add(a, mul(d, each * (j + 0.5))), k('thgr', w, ref), (m) => {
            m.bar('steel', add(mul(ref, -w / 2 - 0.08), [0, 0, -0.1]), add(mul(ref, w / 2 + 0.08), [0, 0, -0.1]), 0.05)
            for (const s of [-1, 1]) m.bar('steel', add(mul(ref, s * (w / 2 + 0.05)), [0, 0, -0.1]), add(mul(ref, s * (w / 2 + 0.05)), [0, 0, 0.7]), 0.022)
          })
        }
      }
      if (i > 0) element(bld, 'IFCCABLECARRIERFITTING', 'EL-TEE', a, k('tcorner', w), (m) => m.box('tray', [0, 0, -0.06], w * 1.15, w * 1.15, 0.03).box('tray', [0, 0, -0.03], w * 0.5, w * 0.5, 0.1))
    })
  }

  const ishape = (m, color, L, w, d) => {
    for (const s of [-1, 1]) m.box(color, [0, (s * (d - 0.03)) / 2, 0], w, 0.03, L)
    m.box(color, [0, 0, 0], 0.02, d - 0.06, L)
  }
  function column(bld, at, h, w = 0.45, tag = 'ST') {
    element(bld, 'IFCCOLUMN', `${tag}-COL`, at, k('column', w, h), (m) => {
      ishape(m, 'steel', h, w, w)
      m.box('steel', [0, 0, 0], w * 1.7, w * 1.7, 0.05)
      for (const x of [-1, 1]) for (const y of [-1, 1]) m.tube('bolt', [x * w * 0.7, y * w * 0.7, 0], [x * w * 0.7, y * w * 0.7, 0.14], 0.03, 0.03, 6)
    })
  }
  function beam(bld, a, b, d = 0.45, type = 'IFCBEAM', tag = 'ST') {
    const L = length(sub(b, a))
    const axis = unit(sub(b, a))
    const ref = Math.abs(axis[2]) > 0.9 ? X : unit(cross(Z, axis))
    element(bld, type, `${tag}-${type === 'IFCBEAM' ? 'BM' : 'BRC'}`, a, k('beam', type, L, d), (m) => {
      if (type === 'IFCBEAM') {
        ishape(m, 'steel', L, d * 0.45, d)
        for (const z of [0.15, L - 0.17]) m.box('metal', [0, 0, z], d * 0.5, d * 0.7, 0.02)
      } else {
        m.box('steel', [0, 0, 0], d, d * 0.4, L)
        for (const z of [0, L - 0.4]) m.box('metal', [0, 0, z], d * 2.2, 0.02, 0.4)
      }
    }, { axis, ref })
  }

  /** A guard rail from a to b on a level floor: posts, two rails and a toe plate. */
  function railing(bld, a, b, tag = 'ST') {
    const L = length(sub(b, a))
    if (L < 0.2) return
    const d = unit(sub(b, a))
    const parts = Math.ceil(L / 3)
    const each = L / parts
    for (let j = 0; j < parts; j++) {
      element(bld, 'IFCRAILING', `${tag}-RAIL`, add(a, mul(d, each * j)), k('rail', each), (m) => {
        for (const x of [0.02, each / 2, each - 0.02]) m.box('rail', [x, 0, 0], 0.05, 0.05, 1.1)
        for (const z of [0.55, 1.07]) m.bar('rail', [0, 0, z], [each, 0, z], 0.045)
        m.box('rail', [each / 2, 0, 0], each, 0.015, 0.12)
      }, { ref: d })
    }
  }

  /** A straight stair flight rising along dir. */
  function stair(bld, at, rise, dir = X, width = 1.2, tag = 'ST') {
    const n = Math.round(rise / 0.2)
    element(bld, 'IFCSTAIR', `${tag}-STAIR`, at, k('stair', rise, width), (m) => {
      for (let i = 0; i < n; i++) m.box('grating', [i * 0.27 + 0.135, 0, ((i + 1) * rise) / n - 0.04], 0.27, width, 0.04)
      for (const s of [-1, 1]) {
        const y = (s * width) / 2
        m.bar('steel', [0, y, 0], [n * 0.27, y, rise], 0.04, 0.25)
        m.bar('rail', [0, y, 1.05], [n * 0.27, y, rise + 1.05], 0.045)
        for (let i = 0; i <= n; i += 4) m.bar('rail', [i * 0.27, y, (i * rise) / n], [i * 0.27, y, (i * rise) / n + 1.05], 0.04)
      }
    }, { ref: dir })
  }

  /** A grating deck panel: bearing bars in a frame. */
  function grating(bld, at, w, d, tag = 'ST') {
    element(bld, 'IFCSLAB', `${tag}-GRTG`, at, k('grating', w, d), (m) => {
      for (const s of [-1, 1]) {
        m.box('grating', [(s * (w - 0.06)) / 2, 0, -0.08], 0.06, d, 0.08)
        m.box('grating', [0, (s * (d - 0.06)) / 2, -0.08], w - 0.12, 0.06, 0.08)
      }
      for (let x = -w / 2 + 0.22; x < w / 2 - 0.1; x += 0.22) m.box('grating', [x, 0, -0.05], 0.025, d - 0.12, 0.05)
    })
  }

  const slab = (bld, what, x0, y0, x1, y1, z, t, color = 'slab', type = 'IFCSLAB') =>
    element(bld, type, what, [(x0 + x1) / 2, (y0 + y1) / 2, z - t], k('slab', x1 - x0, y1 - y0, t, color), (m) => m.box(color, [0, 0, 0], x1 - x0, y1 - y0, t))

  /** A floor cast in bays, so single bays can be hidden. */
  function floor(bld, what, x0, y0, x1, y1, z, t, bay, color = 'slab', skip = () => false) {
    const nx = Math.ceil((x1 - x0) / bay)
    const ny = Math.ceil((y1 - y0) / bay)
    for (let i = 0; i < nx; i++)
      for (let j = 0; j < ny; j++) {
        const a = [x0 + ((x1 - x0) * i) / nx, y0 + ((y1 - y0) * j) / ny]
        const b = [x0 + ((x1 - x0) * (i + 1)) / nx, y0 + ((y1 - y0) * (j + 1)) / ny]
        if (!skip((a[0] + b[0]) / 2, (a[1] + b[1]) / 2)) slab(bld, what, a[0], a[1], b[0], b[1], z, t, color)
      }
  }

  /** A wall from a to b (plan, 2D [x,y]) in panels. */
  function wall(bld, what, a, b, z, h, t = 0.4, color = 'wall', panel = 6) {
    const L = Math.hypot(b[0] - a[0], b[1] - a[1])
    const d = unit([b[0] - a[0], b[1] - a[1], 0])
    const parts = Math.ceil(L / panel)
    const each = L / parts
    for (let j = 0; j < parts; j++) {
      const p = add([a[0], a[1], z], mul(d, each * j))
      element(bld, 'IFCWALLSTANDARDCASE', what, p, k('wall', each, h, t, color), (m) => {
        m.box(color, [each / 2, 0, 0], each - 0.02, t, h)
        for (const s of [-1, 1]) m.box(color, [each / 2, s * (t / 2 + 0.03), h - 0.35], each - 0.02, 0.06, 0.3)
      }, { ref: d })
    }
  }

  function door(bld, at, ref = X) {
    element(bld, 'IFCDOOR', 'ST-DOOR', at, 'door', (m) => {
      m.box('door', [0, 0, 0], 1.1, 0.55, 2.2)
      for (const s of [-1, 1]) m.box('dark', [s * 0.62, 0, 0], 0.12, 0.62, 2.32)
      m.box('dark', [0, 0, 2.2], 1.12, 0.62, 0.12)
      m.bar('metal', [0.35, -0.34, 0.9], [0.35, -0.34, 1.3], 0.05)
    }, { ref })
  }
  function window(bld, at, ref = X) {
    element(bld, 'IFCWINDOW', 'ST-WIN', at, 'window', (m) => {
      m.box('glass', [0, 0, 0.06], 2.3, 0.5, 1.5)
      for (const z of [0, 1.56]) m.box('dark', [0, 0, z], 2.4, 0.56, 0.07)
      for (const x of [-1.17, 0, 1.17]) m.box('dark', [x, 0, 0.06], 0.06, 0.56, 1.5)
    }, { ref })
  }

  // ---- equipment ----

  /** A vertical vessel with domed heads; base is the bottom of the cylindrical shell. */
  function vessel(bld, type, what, base, r, h, color, { n = 24, skirt = 0, rings = 3, nozzles = 4, ladder = true } = {}) {
    return element(bld, type, what, base, k('vessel', color, r, h, n, skirt, rings, nozzles, ladder), (m) => {
      const head = range(6).map((i) => [r * Math.cos((i * Math.PI) / 12), r * 0.55 * Math.sin((i * Math.PI) / 12)])
      head.push([0.01, r * 0.55])
      m.revolve(color, [0, 0, h], head, n)
      m.revolve(color, [0, 0, 0], head.map(([x, z]) => [x, -z]).reverse(), n)
      m.revolve(color, [0, 0, 0], [[r, 0], [r, h]], n)
      for (let i = 0; i <= rings; i++) m.sector('metal', [0, 0, 0], r - 0.02, r + 0.07, (i * (h - 0.14)) / Math.max(1, rings), (i * (h - 0.14)) / Math.max(1, rings) + 0.14, 0, 360, n)
      for (let i = 0; i < nozzles; i++) {
        const a = (i * 360) / nozzles + 20
        const z = h * (0.2 + (0.6 * i) / Math.max(1, nozzles))
        m.tube(color, polar(r - 0.1, a, z), polar(r + 0.35, a, z), r * 0.14, r * 0.14, 10)
        m.tube('metal', polar(r + 0.35, a, z), polar(r + 0.47, a, z), r * 0.22, r * 0.22, 10)
        m.bolts(polar(r + 0.41, a, z), polar(1, a), r * 0.18, 8, r * 0.015, 0.2)
      }
      m.tube(color, [0, 0, h + r * 0.5], [0, 0, h + r * 0.55 + 0.4], r * 0.18, r * 0.18, 12)
      m.tube('metal', [0, 0, h + r * 0.55 + 0.4], [0, 0, h + r * 0.55 + 0.52], r * 0.27, r * 0.27, 12)
      if (skirt) m.revolve('steel', [0, 0, -skirt], [[r * 1.02, 0], [r * 0.95, skirt]], n)
      if (skirt) m.sector('steel', [0, 0, 0], r * 0.9, r * 1.2, -skirt, -skirt + 0.1, 0, 360, n)
      if (ladder) {
        for (const s of [-0.22, 0.22]) m.bar('rail', [r + 0.18, s, -skirt], [r + 0.18, s, h + 0.8], 0.04)
        for (let z = -skirt + 0.3; z < h + 0.8; z += 0.32) m.bar('rail', [r + 0.18, -0.22, z], [r + 0.18, 0.22, z], 0.025)
      }
    })
  }

  /** A horizontal vessel or shell-and-tube exchanger along dir; at is the centre of the shell. */
  function drum(bld, type, what, at, r, L, color, dir = X, { saddle = r + 0.5, flanged = true } = {}) {
    return element(bld, type, what, at, k('drum', color, r, L, dir, saddle, flanged), (m) => {
      const n = r > 1.2 ? 24 : 16
      const side = cross(Z, dir)
      const p = (x) => mul(dir, x)
      m.tube(color, p(-L / 2), p(L / 2), r, r, n, { capA: false, capB: false })
      for (const s of [-1, 1]) {
        m.tube(color, p((s * L) / 2), p(s * (L / 2 + r * 0.28)), r, r * 0.75, n, { capA: false, capB: false })
        m.tube(color, p(s * (L / 2 + r * 0.28)), p(s * (L / 2 + r * 0.45)), r * 0.75, r * 0.15, n, { capA: false })
        if (flanged) {
          m.tube('metal', p(s * (L / 2 - 0.3)), p(s * (L / 2 - 0.12)), r * 1.12, r * 1.12, n)
          m.bolts(p(s * (L / 2 - 0.21)), dir, r * 1.07, 20, r * 0.03, 0.32)
        }
        const x = p(s * L * 0.3)
        m.bar('steel', add(x, [0, 0, -r * 0.7]), add(x, [0, 0, -saddle]), r * 1.5, 0.25)
        m.bar('basemat', add(x, [0, 0, -saddle]), add(x, [0, 0, -saddle + 0.15]), r * 1.8, 0.6)
        const noz = p(s * L * 0.18)
        for (const up of [1, -1]) {
          m.tube(color, add(noz, [0, 0, up * (r - 0.05)]), add(noz, [0, 0, up * (r + 0.3)]), r * 0.18, r * 0.18, 10)
          m.tube('metal', add(noz, [0, 0, up * (r + 0.3)]), add(noz, [0, 0, up * (r + 0.4)]), r * 0.28, r * 0.28, 10)
        }
      }
      for (const u of [-0.25, 0, 0.25]) m.torus('metal', p(u * L), side, Z, r, r * 0.035, n, 4)
    })
  }

  /** A motor-driven centrifugal pump on a baseplate, driving along dir; at is on the floor under the casing. */
  function pump(bld, tag, at, s, color, dir = X) {
    return element(bld, 'IFCPUMP', `${tag}-PMP`, at, k('pump', color, s, dir), (m) => {
      const d = dir
      const side = cross(Z, d)
      const p = (x, y, z) => add(mul(d, x * s), add(mul(side, y * s), [0, 0, z * s]))
      m.bar('basemat', p(-0.6, 0, 0.1), p(2.6, 0, 0.1), 1.3 * s, 0.2 * s)
      m.torus(color, p(0, 0, 0.9), side, Z, 0.42 * s, 0.22 * s, 16, 8)
      m.tube(color, p(-0.2, 0, 0.9), p(0.25, 0, 0.9), 0.5 * s, 0.5 * s, 16)
      m.tube(color, p(-0.7, 0, 0.9), p(-0.2, 0, 0.9), 0.2 * s, 0.2 * s, 10)
      m.tube('metal', p(-0.8, 0, 0.9), p(-0.7, 0, 0.9), 0.32 * s, 0.32 * s, 10)
      m.bolts(p(-0.75, 0, 0.9), d, 0.27 * s, 8, 0.025 * s, 0.18 * s)
      m.tube(color, p(0, 0, 1.3), p(0, 0, 1.85), 0.18 * s, 0.18 * s, 10)
      m.tube('metal', p(0, 0, 1.85), p(0, 0, 1.95), 0.3 * s, 0.3 * s, 10)
      m.bar(color, p(0, 0, 0.2), p(0, 0, 0.6), 0.5 * s)
      m.tube('metal', p(0.25, 0, 0.9), p(1.1, 0, 0.9), 0.1 * s, 0.1 * s, 8)
      m.tube('rail', p(0.5, 0, 0.9), p(0.95, 0, 0.9), 0.2 * s, 0.2 * s, 10)
      m.tube('generator', p(1.1, 0, 0.9), p(2.3, 0, 0.9), 0.45 * s, 0.45 * s, 16)
      for (let i = 0; i < 8; i++) m.tube('dark', p(1.22 + i * 0.13, 0, 0.9), p(1.27 + i * 0.13, 0, 0.9), 0.5 * s, 0.5 * s, 12)
      m.tube('dark', p(2.3, 0, 0.9), p(2.5, 0, 0.9), 0.34 * s, 0.34 * s, 12)
      m.bar('generator', p(1.7, 0, 1.35), p(1.7, 0, 1.55), 0.4 * s, 0.3 * s)
      m.bar('steel', p(1.3, 0, 0.2), p(1.3, 0, 0.5), 0.7 * s, 0.12 * s)
      m.bar('steel', p(2.1, 0, 0.2), p(2.1, 0, 0.5), 0.7 * s, 0.12 * s)
      // motor terminal box, power conduit down to the baseplate, and a cable leaving toward the trench
      m.bar('panel', p(1.5, 0.5, 0.95), p(1.5, 0.5, 1.4), 0.4 * s, 0.32 * s)
      m.tube('metal', p(1.5, 0.5, 0.95), p(1.5, 0.5, 0.12), 0.06 * s, 0.06 * s, 6, { capA: false, capB: false })
      m.tube('cable', p(1.5, 0.5, 0.12), p(2.4, 0.5, 0.12), 0.05 * s, 0.05 * s, 5, { capA: false, capB: false })
      // discharge flow transmitter on a tap, with its signal cable dropping to the floor
      m.tube('metal', p(0.05, 0.2, 1.55), p(0.05, 0.7, 1.55), 0.05 * s, 0.05 * s, 6)
      m.bar('ledw', p(0.05, 0.78, 1.45), p(0.05, 0.78, 1.68), 0.18 * s)
      m.tube('cable', p(0.05, 0.78, 1.45), p(0.05, 0.78, 0.12), 0.035 * s, 0.035 * s, 5, { capA: false, capB: false })
    })
  }

  function cabinet(bld, at, ref = X, what = 'EL-SWGR') {
    element(bld, 'IFCELECTRICDISTRIBUTIONBOARD', what, at, 'cabinet', (m) => {
      m.box('panel', [0, 0, 0], 0.9, 0.7, 2.2)
      m.box('dark', [0, -0.36, 0.1], 0.82, 0.02, 2.0)
      for (let row = 0; row < 7; row++) for (const x of [-0.2, 0.2]) m.box('metal', [x, -0.38, 0.35 + row * 0.24], 0.24, 0.03, 0.1)
      for (const x of [-0.25, 0, 0.25]) m.tube('light', [x, -0.37, 2.0], [x, -0.4, 2.0], 0.035, 0.035, 6)
      // gland plate and conduit risers leaving the top for the overhead trays
      m.box('metal', [0, 0, 2.21], 0.8, 0.6, 0.04)
      for (const x of [-0.3, 0, 0.3]) m.tube('metal', [x, 0.2, 2.23], [x, 0.2, 2.95], 0.032, 0.032, 6, { capA: false, capB: false })
    }, { ref })
  }

  /** A small local control / gauge station on a stand with a meter, lamps, a handswitch and a conduit to the floor. */
  function localPanel(bld, at, ref = X, what = 'EL-LCS') {
    element(bld, 'IFCELECTRICDISTRIBUTIONBOARD', what, at, 'localpanel', (m) => {
      for (const sx of [-0.22, 0.22]) m.bar('steel', [sx, 0.05, 0], [sx, 0.05, 0.42], 0.05)
      m.box('beige', [0, 0, 0.92], 0.6, 0.3, 1.0) // enclosure
      m.box('dark', [0, -0.16, 1.07], 0.5, 0.02, 0.62) // door
      m.box('dark', [0, -0.17, 1.25], 0.2, 0.01, 0.14)
      m.box('ledw', [0, -0.175, 1.25], 0.17, 0.01, 0.11) // meter face
      for (const sx of [-0.14, 0.14]) m.box(sx < 0 ? 'ledg' : 'ledr', [sx, -0.17, 1.02], 0.05, 0.02, 0.05) // lamps
      m.tube('dark', [-0.05, -0.16, 0.86], [-0.05, -0.24, 0.86], 0.02, 0.02, 6) // handswitch
      m.box('rail', [-0.05, -0.26, 0.86], 0.03, 0.06, 0.03)
      m.tube('metal', [0.2, 0.1, 0.42], [0.2, 0.1, 0.0], 0.03, 0.03, 6, { capA: false, capB: false }) // conduit to floor
    }, { ref })
  }

  function light(bld, at, ref = X) {
    element(bld, 'IFCLIGHTFIXTURE', 'EL-LT', at, 'light', (m) => {
      m.box('metal', [0, 0, 0.05], 1.3, 0.3, 0.1)
      for (const y of [-0.08, 0.08]) m.tube('light', [-0.6, y, 0.02], [0.6, y, 0.02], 0.035, 0.035, 6)
      for (const x of [-0.45, 0.45]) m.bar('dark', [x, 0, 0.15], [x, 0, 0.6], 0.02)
    }, { ref })
  }

  function junction(bld, at, ref = X) {
    element(bld, 'IFCELECTRICAPPLIANCE', 'EL-JB', at, 'jbox', (m) => {
      m.box('metal', [0, 0, 0], 0.5, 0.25, 0.6)
      m.box('panel', [0, -0.14, 0.05], 0.42, 0.03, 0.5)
      for (const x of [-0.12, 0.12]) m.tube('cable', [x, 0, 0.6], [x, 0, 1.3], 0.03, 0.03, 6)
    }, { ref })
  }

  function cableDrop(bld, a, b) {
    const L = length(sub(b, a))
    element(bld, 'IFCCABLESEGMENT', 'EL-CBL', a, k('cable', L), (m) => m.tube('cable', [0, 0, 0], [0, 0, L], 0.04, 0.04, 6), { axis: unit(sub(b, a)), ref: frame(unit(sub(b, a)))[0] })
  }

  function fan(bld, at, s = 1) {
    element(bld, 'IFCFAN', 'HVAC-FAN', at, k('fan', s), (m) => {
      m.box('hvacUnit', [0, 0, 0], 1.4 * s, 1.4 * s, 0.5 * s)
      m.revolve('hvacUnit', [0, 0, 0.5 * s], [[0.65 * s, 0], [0.55 * s, 0.2 * s], [0.6 * s, 0.6 * s]], 16)
      m.torus('dark', [0, 0, 1.1 * s], X, Y, 0.6 * s, 0.04 * s, 16, 4)
      for (let i = 0; i < 7; i++) m.bar('dark', [0, 0, s], polar(0.55 * s, (i * 360) / 7, 1.05 * s), 0.14 * s, 0.02 * s)
      m.tube('generator', [0, 0, 0.6 * s], [0, 0, 1.05 * s], 0.14 * s, 0.14 * s, 8)
    })
  }

  function airUnit(bld, at, ref = X) {
    element(bld, 'IFCUNITARYEQUIPMENT', 'HVAC-AHU', at, 'ahu', (m) => {
      m.box('basemat', [0, 0, 0], 5.2, 2.6, 0.2)
      m.box('hvacUnit', [0, 0, 0.2], 5, 2.4, 2.2)
      for (let i = 0; i < 4; i++) {
        const x = -1.9 + i * 1.25
        m.box('duct', [x, -1.22, 0.35], 1.1, 0.05, 1.9)
        m.bar('dark', [x + 0.4, -1.27, 1.0], [x + 0.4, -1.27, 1.4], 0.05)
      }
      for (let i = 0; i < 14; i++) m.box('dark', [-2.52, 0, 0.45 + i * 0.13], 0.06, 2.0, 0.05)
      for (const x of [-1.2, 1.2]) m.tube('duct', [x, 0, 2.4], [x, 0, 3.1], 0.55, 0.55, 14)
    }, { ref })
  }

  /** A grid of lights with their drop cables. */
  function lighting(bld, x0, y0, x1, y1, z, dx, dy, keep = () => true) {
    for (const x of steps(x0, x1, dx))
      for (const y of steps(y0, y1, dy)) {
        if (!keep(x, y)) continue
        light(bld, [x, y, z])
        cableDrop(bld, [x, y, z + 0.15], [x + dx * 0.5, y, z + 0.15])
      }
  }

  /** An overhead travelling crane spanning along Y between two rails along X. */
  function bridgeCrane(bld, x, y0, y1, z, tag = 'ST') {
    for (const dx of [-1.6, 1.6]) beam(bld, [x + dx, y0, z], [x + dx, y1, z], 1.4, 'IFCBEAM', tag)
    fixed(bld, 'IFCELECTRICAPPLIANCE', `${tag}-CRANE`, z, (m) => {
      const y = y0 + (y1 - y0) * 0.35
      m.box('rail', [x, y, z + 0.75], 4.4, 3, 0.8)
      m.tube('dark', [x - 1.4, y, z + 2], [x + 1.4, y, z + 2], 0.6, 0.6, 16)
      for (const dx of [-0.5, 0.5]) m.bar('cable', [x + dx, y, z + 0.7], [x + dx, y, z - 7], 0.06)
      m.box('rail', [x, y, z - 7.8], 1.4, 0.7, 0.8)
      m.torus('dark', [x, y, z - 8.3], X, Z, 0.45, 0.13, 14, 6, 4.8)
      for (const yy of [y0, y1]) m.box('rail', [x, yy, z - 0.9], 5.2, 1, 0.9)
    })
  }

  // ---- control room, panels and wiring ---------------------------------------------------------------------------

  /** Instrument faces shared by boards: square meters, strip recorders and indicator-lamp banks on a vertical panel. */
  const instruments = (m, L, z0, z1) => {
    const cols = Math.max(1, Math.round(L / 0.42))
    for (let c = 0; c < cols; c++) {
      const x = ((c + 0.5) * L) / cols
      // strip recorder near the top
      m.box('dark', [x, 0.04, z1 - 0.2], 0.34, 0.05, 0.26)
      m.box('glass', [x, 0.005, z1 - 0.2], 0.28, 0.01, 0.2)
      m.box('metal', [x, 0.0, z1 - 0.2], 0.05, 0.02, 0.18)
      // two square edgewise meters
      for (const zz of [z1 - 0.56, z1 - 0.86]) {
        m.box('dark', [x - 0.09, 0.04, zz], 0.15, 0.04, 0.15)
        m.box('ledw', [x - 0.09, 0.01, zz], 0.12, 0.01, 0.12)
        m.box('dark', [x - 0.09, -0.005, zz], 0.1, 0.01, 0.012)
        m.box('dark', [x + 0.09, 0.04, zz], 0.15, 0.04, 0.15)
        m.box('ledg', [x + 0.09, 0.01, zz], 0.12, 0.01, 0.12)
      }
      // indicator-lamp bank
      for (let r = 0; r < 4; r++)
        for (let s = 0; s < 4; s++)
          m.box(((r + s + c) % 3 === 0 ? 'ledr' : (r + c) % 2 ? 'ledg' : 'ledw'), [x - 0.12 + s * 0.08, 0.01, z0 + 0.14 + r * 0.08], 0.05, 0.015, 0.05)
    }
  }

  /** A main-control-board section of length L along ref: kick base, lower cabinet, bench with handswitches,
   *  a sloped mimic/control section, a vertical instrument panel and a lit annunciator cornice. Operator at -localY. */
  function boardFace(bld, at, L, ref = X, what = 'EL-MCB') {
    element(bld, 'IFCELECTRICDISTRIBUTIONBOARD', what, at, k('board', L, what), (m) => {
      const back = 0.95 // cabinet depth into +y
      m.box('dark', [L / 2, back / 2, 0.06], L, back, 0.12) // kick
      m.box('beige', [L / 2, back / 2 + 0.02, 0.56], L - 0.04, back - 0.04, 0.88) // lower cabinet
      for (let c = 1; c < Math.round(L / 1.0); c++) m.box('dark', [(c * L) / Math.round(L / 1.0), back / 2, 0.56], 0.02, back - 0.02, 0.86) // door seams
      m.box('benchTop', [L / 2, -0.26, 0.98], L - 0.03, 0.62, 0.05) // bench overhang toward operator
      m.box('dark', [L / 2, -0.55, 0.78], L - 0.03, 0.03, 0.42) // bench front fascia
      // sloped control/mimic section 1.0..1.35
      m.box('beige', [L / 2, 0.02, 1.18], L - 0.03, 0.26, 0.36)
      // vertical instrument panel 1.35..2.3
      m.box('beige', [L / 2, 0.1, 1.84], L - 0.03, 0.12, 0.92)
      m.box('dark', [L / 2, 0.02, 1.84], L - 0.01, 0.02, 0.92) // bezel frame
      instruments(m, L, 1.36, 2.3)
      // annunciator cornice 2.3..2.62, lit window tiles
      m.box('dark', [L / 2, 0.08, 2.46], L, 0.22, 0.34)
      const tiles = Math.max(2, Math.round(L / 0.2))
      for (let c = 0; c < tiles; c++) {
        const x = ((c + 0.5) * L) / tiles
        m.box((c % 5 === 0 ? 'ledr' : c % 3 === 0 ? 'ledw' : 'ledg'), [x, -0.02, 2.46], (L / tiles) * 0.86, 0.02, 0.26)
        m.box('dark', [x, 0.0, 2.46], (L / tiles) * 0.08, 0.02, 0.28)
      }
      // bench-top handswitches (pistol grips) and pushbuttons
      const sw = Math.max(2, Math.round(L / 0.3))
      for (let c = 0; c < sw; c++) {
        const x = ((c + 0.5) * L) / sw
        m.tube('dark', [x, -0.22, 1.01], [x, -0.22, 1.09], 0.02, 0.02, 6)
        m.box('rail', [x, -0.25, 1.12], 0.04, 0.1, 0.03) // grip
        m.box((c % 2 ? 'ledr' : 'ledg'), [x, -0.4, 1.0], 0.04, 0.04, 0.012) // pushbutton
        m.box('ledw', [x, -0.1, 1.0], 0.06, 0.06, 0.012) // legend
      }
      // cabling: conduits leaving the base down into the raised-floor void
      for (const x of [L * 0.25, L * 0.5, L * 0.75]) m.tube('metal', [x, 0.55, 0.0], [x, 0.55, -0.58], 0.035, 0.035, 6, { capA: false, capB: false })
    }, { ref })
  }

  /** A tall vertical back panel (safety-system / termination cabinet) of length L along ref, with meters and lamps. */
  function backPanel(bld, at, L, ref = X, what = 'EL-PNL') {
    element(bld, 'IFCELECTRICDISTRIBUTIONBOARD', what, at, k('backpanel', L, what), (m) => {
      m.box('dark', [L / 2, 0.3, 0.05], L, 0.6, 0.1)
      m.box('beige', [L / 2, 0.3, 1.3], L - 0.04, 0.58, 2.4)
      for (let c = 1; c < Math.round(L / 0.9); c++) m.box('dark', [(c * L) / Math.round(L / 0.9), 0.3, 1.3], 0.02, 0.6, 2.36) // door seams
      m.box('dark', [L / 2, 0.3, 2.56], L, 0.62, 0.12) // top cap
      instruments(m, L, 0.6, 2.4)
      const h = Math.round(L / 0.9)
      for (let c = 0; c < h; c++) m.box('metal', [((c + 0.5) * L) / h - 0.3, 0.0, 1.1], 0.03, 0.05, 0.08) // door handles
    }, { ref })
  }

  /** A sit-down operator console: desk, kneehole, three flat-panel displays on a brow, keyboard and a chair. */
  function sitConsole(bld, at, ref = X, what = 'EL-CONSOLE') {
    element(bld, 'IFCELECTRICAPPLIANCE', what, at, 'sitconsole', (m) => {
      m.box('benchTop', [0, 0, 0.74], 2.0, 1.0, 0.05) // worktop
      for (const sx of [-0.9, 0.9]) m.box('dark', [sx, 0, 0.37], 0.1, 0.9, 0.74) // end panels
      m.box('dark', [0, 0.42, 0.37], 1.8, 0.08, 0.72) // modesty/back
      m.box('beige', [0, 0.38, 1.05], 1.9, 0.12, 0.5) // display brow
      for (const sx of [-0.62, 0, 0.62]) {
        m.box('dark', [sx, 0.3, 1.12], 0.56, 0.06, 0.4) // monitor bezel
        m.box('screen', [sx, 0.26, 1.12], 0.5, 0.01, 0.34) // screen
        m.box('dark', [sx, 0.33, 0.86], 0.08, 0.08, 0.14) // stand
      }
      m.box('dark', [0, -0.1, 0.77], 0.5, 0.18, 0.03) // keyboard
      m.box('dark', [0.4, -0.12, 0.77], 0.07, 0.11, 0.03) // mouse pad
      for (let c = 0; c < 10; c++) m.box(c % 3 ? 'ledg' : 'ledr', [-0.7 + c * 0.14, 0.33, 0.8], 0.03, 0.03, 0.012) // annunciator strip
      // task chair
      m.box('chair', [0, -0.75, 0.48], 0.52, 0.5, 0.08)
      m.box('chair', [0, -0.98, 0.78], 0.52, 0.08, 0.5)
      m.tube('metal', [0, -0.75, 0.1], [0, -0.75, 0.46], 0.05, 0.05, 8)
      for (let i = 0; i < 5; i++) m.bar('dark', [0, -0.75, 0.1], add([0, -0.75, 0.08], polar(0.32, i * 72, 0)), 0.04)
    }, { ref })
  }

  /** A relay / termination rack: 19-inch frame of relay modules behind a glazed door, with a terminal-block wiring loom. */
  function relayRack(bld, at, ref = X, what = 'EL-RELAY') {
    element(bld, 'IFCELECTRICDISTRIBUTIONBOARD', what, at, 'relayrack', (m) => {
      m.box('steel', [0, 0.3, 0.05], 0.9, 0.6, 0.1)
      m.box('panel', [0, 0.3, 1.25], 0.9, 0.58, 2.3) // body
      m.box('dark', [0, -0.01, 1.3], 0.82, 0.03, 2.1) // door frame
      m.box('glass', [0, 0.0, 1.5], 0.76, 0.01, 1.4) // glazed door
      for (let r = 0; r < 9; r++) {
        const z = 0.45 + r * 0.22
        m.box('metal', [0, 0.18, z], 0.78, 0.4, 0.04) // shelf
        for (let c = 0; c < 8; c++) m.box(c % 2 ? 'dark' : 'metal', [-0.34 + c * 0.095, 0.2, z + 0.1], 0.07, 0.3, 0.14) // relay modules
        for (let c = 0; c < 8; c++) m.box((r + c) % 3 ? 'ledg' : 'ledr', [-0.34 + c * 0.095, 0.03, z + 0.17], 0.015, 0.015, 0.02) // status LEDs
      }
      // terminal blocks and wiring loom down the back
      for (const sx of [-0.3, 0.3]) {
        m.box('beige', [sx, 0.52, 1.3], 0.1, 0.06, 2.0)
        for (let w = 0; w < 24; w++) m.tube(w % 3 === 0 ? 'rail' : w % 3 === 1 ? 'cable' : 'panel', [sx, 0.56, 0.4 + w * 0.08], [sx + (w % 2 ? 0.12 : -0.12), 0.56, 0.4 + w * 0.08 + 0.05], 0.006, 0.006, 4)
      }
    }, { ref })
  }

  /** A bank of parallel conduits (cols x rows) running a straight leg from a to b, on a trapeze support. */
  function conduitBank(bld, a, b, cols = 4, rows = 2, gap = 0.1, what = 'EL-COND') {
    const d = unit(sub(b, a))
    const [u, v] = frame(d)
    const L = length(sub(a, b))
    element(bld, 'IFCCABLECARRIERSEGMENT', what, a, k('conduit', L, cols, rows, gap), (m) => {
      for (let c = 0; c < cols; c++)
        for (let r = 0; r < rows; r++) {
          const o = add(mul(u, (c - (cols - 1) / 2) * gap), mul(v, (r - (rows - 1) / 2) * gap))
          m.tube(c % 2 ? 'metal' : 'steel', add([0, 0, 0], o), add(mul(d, L), o), 0.03, 0.03, 6, { capA: false, capB: false })
        }
      // trapeze hangers every ~2 m
      for (let s = 1.0; s < L; s += 2.0) {
        const c = mul(d, s)
        const w = (cols - 1) * gap
        m.bar('steel', add(c, mul(u, -w / 2 - 0.05)), add(c, mul(u, w / 2 + 0.05)), 0.03)
        for (const sgn of [-1, 1]) m.bar('steel', add(c, mul(u, (sgn * w) / 2)), add(add(c, mul(u, (sgn * w) / 2)), [0, 0, 0.6]), 0.02)
      }
    }, { axis: d, ref: u })
  }

  /** Raised computer floor over a rectangle at z: pedestalled tiles, a few lifted for access. */
  function raisedFloor(bld, x0, y0, x1, y1, z, what = 'ST-RFLOOR') {
    for (let x = x0; x < x1 - 0.1; x += 0.6)
      for (let y = y0; y < y1 - 0.1; y += 0.6) {
        const lift = (Math.round(x * 3) * 7 + Math.round(y * 3) * 5) % 37 === 0
        element(bld, 'IFCSLAB', what, [x + 0.3, y + 0.3, z + 0.3], k('rtile', lift), (m) => {
          if (lift) {
            m.box('dark', [0, 0, 0.14], 0.58, 0.58, 0.02) // open cavity edge
          } else {
            m.box('tile', [0, 0, 0.28], 0.59, 0.59, 0.03)
            m.box('metal', [0, 0, 0.26], 0.59, 0.02, 0.01)
          }
          for (const sx of [-0.28, 0.28]) for (const sy of [-0.28, 0.28]) m.tube('metal', [sx, sy, 0], [sx, sy, 0.27], 0.015, 0.015, 4)
        })
      }
  }

  /** A suspended ceiling grid over a rectangle at z, with recessed light troffers. */
  function dropCeiling(bld, x0, y0, x1, y1, z, what = 'ST-CEIL') {
    let n = 0
    for (let x = x0; x < x1 - 0.1; x += 1.2)
      for (let y = y0; y < y1 - 0.1; y += 1.2) {
        const lit = n++ % 3 === 1
        element(bld, 'IFCSLAB', what, [x + 0.6, y + 0.6, z], k('ctile', lit), (m) => {
          m.box(lit ? 'ledw' : 'ceiling', [0, 0, 0], 1.18, 1.18, 0.04)
          m.box('metal', [0, 0, 0.04], 1.2, 0.03, 0.06)
          m.box('metal', [0, 0, 0.04], 0.03, 1.2, 0.06)
        })
      }
  }

  /** The main control room: horseshoe main control board, back safety panels, sit-down consoles, a shift
   *  supervisor desk, the SPDS wall, raised floor, drop ceiling and the wiring under the floor. */
  function controlRoom(bld, deckZ) {
    const z = deckZ + 0.3 // on the raised floor; the south bay of the aux deck, y 31..41.5
    raisedFloor(bld, -27, 31, 12, 41.5, deckZ)
    dropCeiling(bld, -27, 31, 12, 41.5, deckZ + 3.1)
    // Horseshoe main control board: a back run facing south and two wings turning inward. Operators sit to the south.
    for (let x = -21; x < 1 - 0.1; x += 2.2) boardFace(bld, [x, 40.5, z], 2.2, X)
    for (let y = 40.5; y > 36.5 - 0.1; y -= 2.0) boardFace(bld, [-21.2, y, z], 2.0, [0, -1, 0]) // left wing faces east
    for (let y = 36.5; y < 40.5 - 0.1; y += 2.0) boardFace(bld, [1.2, y, z], 2.0, [0, 1, 0]) // right wing faces west
    // Sit-down operator consoles inside the horseshoe (reactor operator, balance-of-plant), facing the boards.
    for (const x of [-15, -9, -3]) sitConsole(bld, [x, 35, z], X)
    // Shift supervisor desk behind the operators, and the plant-computer / SPDS display wall on the east side.
    sitConsole(bld, [-9, 32.2, z], X, 'EL-SRO')
    element(bld, 'IFCELECTRICAPPLIANCE', 'EL-SPDS', [6, 36.5, z], 'spdswall', (m) => {
      m.box('dark', [0, 0, 1.4], 0.4, 4.4, 2.8)
      for (let r = 0; r < 2; r++) for (let c = 0; c < 3; c++) {
        m.box('metal', [-0.2, -1.4 + c * 1.4, 0.9 + r * 1.0], 0.03, 1.3, 0.9)
        m.box('screen', [-0.22, -1.4 + c * 1.4, 0.9 + r * 1.0], 0.02, 1.2, 0.8)
      }
    }, { ref: [0, 1, 0] })
    // Safety-system vertical panels on the south wall, auxiliary panels on the west wall.
    for (let x = -24; x < 10 - 0.1; x += 2.0) backPanel(bld, [x, 31.2, z], 2.0, X, 'EL-SSPS')
    for (let y = 32; y < 40 - 0.1; y += 2.0) backPanel(bld, [-26.8, y, z], 2.0, [0, -1, 0], 'EL-AUXP')
    // Under-floor cable trays in the raised-floor void, and overhead trays feeding the boards from the ceiling.
    for (const y of [36, 38, 40]) tray(bld, [[-24, y, deckZ + 0.08], [8, y, deckZ + 0.08]], 0.6, { hang: false, fill: 8 })
    for (const x of [-18, -8, 2]) tray(bld, [[x, 32, deckZ + 0.08], [x, 41, deckZ + 0.08]], 0.45, { hang: false, fill: 6 })
    tray(bld, [[-22, 40.9, deckZ + 2.6], [2, 40.9, deckZ + 2.6]], 0.6, { hang: false, fill: 8 })
    for (const x of [-18, -12, -6, 0]) conduitBank(bld, [x, 40.6, deckZ + 2.5], [x, 40.6, z + 2.65], 6, 2, 0.07)
    // Overhead annunciator and station clocks on the south wall, above the safety panels.
    element(bld, 'IFCELECTRICAPPLIANCE', 'EL-ANNUN', [-8, 31.3, deckZ + 2.5], 'wallannun', (m) => {
      m.box('dark', [0, 0, 0], 16, 0.25, 0.8)
      for (let c = 0; c < 72; c++) m.box(c % 7 === 0 ? 'ledr' : c % 3 ? 'ledg' : 'ledw', [-7.8 + c * 0.22, -0.13, 0], 0.18, 0.02, 0.6)
    }, { ref: X })
    for (const x of [-16, 0]) element(bld, 'IFCELECTRICAPPLIANCE', 'EL-CLOCK', [x, 31.3, deckZ + 2.0], 'clock', (m) => {
      m.tube('beige', [0, 0, 0], [0, -0.06, 0], 0.28, 0.28, 16)
      m.tube('glass', [0, -0.06, 0], [0, -0.08, 0], 0.26, 0.26, 16)
      m.bar('dark', [0, -0.09, 0], [0, -0.09, 0.2], 0.02)
      m.bar('dark', [0, -0.09, 0], [0.13, -0.09, 0], 0.02)
    }, { ref: X })
  }

  // ---- containment -----------------------------------------------------------------------------------------------

  function containment() {
    const c = ctmt
    const { r, wall: t, height, rpvR, sgRadius, loops } = CT
    element(c, 'IFCFOOTING', 'CTMT-BASEMAT', [0, 0, -7], 'basemat', (m) => m.sector('basemat', [0, 0, 0], 0.1, r + 2, 0, 3, 0, 360, 48))
    for (let i = 0; i < 12; i++) element(c, 'IFCSLAB', 'CTMT-FLOOR', [0, 0, -0.6], k('ctfloor', i), (m) => m.sector('slab', [0, 0, 0], 6.5, r - t, 0, 0.6, i * 30, i * 30 + 29.8, 3))

    // Shell: panels in lifts, with buttresses, then the dome and its liner stiffeners.
    const lifts = 10
    const lh = (height + 4) / lifts
    for (let j = 0; j < lifts; j++)
      for (let i = 0; i < 24; i++)
        element(c, 'IFCWALLSTANDARDCASE', 'CTMT-SHELL', [0, 0, -4 + j * lh], k('shell', i), (m) => m.sector('concrete', [0, 0, 0], r - t, r, 0, lh - 0.04, i * 15, i * 15 + 14.9, 3), { level: -4 + j * lh })
    for (const a of [0, 120, 240]) fixed(c, 'IFCCOLUMN', 'CTMT-BUTTRESS', 0, (m) => m.sector('concrete', [0, 0, 0], r, r + 1.1, -4, height, a + 52, a + 68, 3))
    const zones = 6
    for (let j = 0; j < zones; j++)
      for (let i = 0; i < 24; i++) {
        element(c, 'IFCROOF', 'CTMT-DOME', [0, 0, height], k('dome', i, j), (m) => {
          const prof = (rr) =>
            range(4).map((s) => {
              const angle = ((j + s / 3) * Math.PI) / 2 / zones
              return [Math.max(0.01, rr * Math.cos(angle)), rr * Math.sin(angle)]
            })
          m.revolve('dome', [0, 0, 0], prof(r), 3, i * 15, i * 15 + 14.9)
          m.revolve('dome', [0, 0, 0], prof(r - t).reverse(), 3, i * 15, i * 15 + 14.9)
        }, { level: height })
      }
    for (let z = 1; z < height; z += 2.5)
      for (let i = 0; i < 24; i++) element(c, 'IFCMEMBER', 'CTMT-STIFF', [0, 0, z], k('stiff', i), (m) => m.sector('metal', [0, 0, 0], r - t - 0.12, r - t, 0, 0.1, i * 15, i * 15 + 15, 4))
    for (let a = 0; a < 360; a += 7.5)
      for (let z = -3; z < height - 4; z += 6) element(c, 'IFCMEMBER', 'CTMT-LINER', polar(r - t - 0.06, a, z), 'liner', (m) => m.box('metal', [0, 0, 0], 0.1, 0.1, 5.9), { ref: polar(1, a) })

    // Reactor pressure vessel, head, control rod drives and supports.
    element(c, 'IFCTANK', 'RCS-RPV', [0, 0, 3], 'rpv', (m) => {
      const n = 40
      const bowl = range(8).map((i) => [rpvR * Math.sin((i * Math.PI) / 16) + 0.01, -rpvR * Math.cos((i * Math.PI) / 16)])
      m.revolve('vessel', [0, 0, 0], [...bowl, [rpvR, 0], [rpvR, 7.6], [rpvR + 0.45, 7.7], [rpvR + 0.45, 8.2], [rpvR, 8.3]], n)
      m.sector('metal', [0, 0, 0], rpvR - 0.1, rpvR + 0.6, 8.3, 8.75, 0, 360, n)
      const lid = range(8).map((i) => [rpvR * Math.cos((i * Math.PI) / 16), 8.75 + rpvR * 0.75 * Math.sin((i * Math.PI) / 16)])
      m.revolve('vessel', [0, 0, 0], [...lid, [0.01, 8.75 + rpvR * 0.75]], n)
      for (let i = 0; i < 54; i++) {
        const p = polar(rpvR + 0.33, (i * 360) / 54)
        m.tube('bolt', add(p, [0, 0, 7.7]), add(p, [0, 0, 9.4]), 0.09, 0.09, 8)
        m.tube('metal', add(p, [0, 0, 8.75]), add(p, [0, 0, 9.0]), 0.14, 0.14, 6)
      }
      for (const z of [1.2, 3.8]) m.torus('metal', [0, 0, z], X, Y, rpvR, 0.08, n, 4)
      for (const a of loops)
        for (const da of [-20, 20]) {
          m.tube('vessel', polar(rpvR - 0.2, a + da, 5), polar(rpvR + 0.8, a + da, 5), 0.75, 0.6, 16)
          m.tube('metal', polar(rpvR + 0.8, a + da, 5), polar(rpvR + 1.0, a + da, 5), 0.68, 0.68, 16)
        }
    })
    for (let x = -1.8; x <= 1.81; x += 0.4)
      for (let y = -1.8; y <= 1.81; y += 0.4) {
        const rr = Math.hypot(x, y)
        if (rr > 1.95) continue
        const z = 3 + 8.75 + rpvR * 0.75 * Math.sqrt(1 - (rr / rpvR) ** 2) - 0.1
        element(c, 'IFCMEMBER', 'RCS-CRDM', [x, y, z], k('crdm', z), (m) => {
          const top = 17.5 - z
          m.tube('metal', [0, 0, 0], [0, 0, top], 0.07, 0.07, 6)
          m.tube('dark', [0, 0, top * 0.35], [0, 0, top * 0.62], 0.15, 0.15, 8)
          m.tube('rcs', [0, 0, top * 0.66], [0, 0, top * 0.74], 0.12, 0.12, 8)
          m.tube('metal', [0, 0, top], [0, 0, top + 2.2], 0.045, 0.045, 6)
          m.box('cable', [0, 0, top + 2.2], 0.12, 0.12, 0.2)
        }, { level: 12 })
      }
    fixed(c, 'IFCMEMBER', 'RCS-CRDMSUP', 12, (m) => {
      m.sector('steel', [0, 0, 0], 2.1, 2.35, 17.3, 17.6, 0, 360, 32)
      for (let a = 0; a < 360; a += 45) m.bar('steel', polar(2.2, a, 12), polar(2.2, a, 17.4), 0.15)
    })
    for (const a of loops) element(c, 'IFCMEMBER', 'RCS-RPVSUP', polar(rpvR + 0.45, a, 0), 'rpvsup', (m) => m.box('steel', [0, 0, 0], 1.1, 1.1, 4.4).box('metal', [0, 0, 4.4], 1.4, 1.4, 0.25), { ref: polar(1, a) })

    // Bioshield around the vessel, open where the loops pass, and the refueling cavity above it.
    for (let i = 0; i < 24; i++) {
      const a = i * 15
      const open = loops.some((l) => Math.abs(((a + 7.5 - l + 540) % 360) - 180) < 30)
      for (const [z0, z1] of open ? [[0, 3.6], [7, 11]] : [[0, 3.6], [3.6, 7], [7, 11]])
        element(c, 'IFCWALLSTANDARDCASE', 'CTMT-BIOSHIELD', [0, 0, z0], k('bio', i, z1 - z0), (m) => m.sector('wall', [0, 0, 0], 4.6, 6.5, 0, z1 - z0 - 0.03, a, a + 14.9, 3))
    }
    for (const [x0, y0, x1, y1] of [[-5, -5.5, 16, -5], [-5, 5, 16, 5.5], [-5.5, -5.5, -5, 5.5], [16, -5.5, 16.5, 5.5]])
      wall(c, 'CTMT-CAVITY', [x0 === -5.5 || x0 === 16 ? (x0 + x1) / 2 : x0, x0 === -5.5 || x0 === 16 ? y0 : (y0 + y1) / 2], [x0 === -5.5 || x0 === 16 ? (x0 + x1) / 2 : x1, x0 === -5.5 || x0 === 16 ? y1 : (y0 + y1) / 2], 11, 3.2, 0.5, 'wall', 3)
    bridgeCrane(c, 10, -5.2, 5.2, 16.2, 'SF')

    // Coolant loops: hot leg, steam generator, crossover leg, pump and cold leg.
    loops.forEach((a, i) => {
      const sg = polar(sgRadius, a - 9, 9)
      const rcp = polar(12.5, a + 26, 3.4)
      element(c, 'IFCHEATEXCHANGER', 'RCS-SG', sg, 'sg', (m) => {
        const n = 36
        const bowl = range(7).map((s) => [2.2 * Math.sin((s * Math.PI) / 14) + 0.01, -2.2 * Math.cos((s * Math.PI) / 14)])
        m.revolve('rcs', [0, 0, 0], [...bowl, [2.2, 0], [2.2, 0.8]], n)
        m.sector('metal', [0, 0, 0], 2.2, 2.55, 0.8, 1.3, 0, 360, n)
        m.revolve('vessel', [0, 0, 0], [[2.3, 1.3], [2.3, 12], [3.0, 14], [3.0, 20]], n)
        const lid = range(7).map((s) => [3 * Math.cos((s * Math.PI) / 14), 20 + 2 * Math.sin((s * Math.PI) / 14)])
        m.revolve('vessel', [0, 0, 0], [...lid, [0.01, 22]], n)
        for (const z of [3.5, 6.5, 9.5, 12, 14, 17, 20]) m.sector('metal', [0, 0, 0], z < 13 ? 2.28 : 2.98, z < 13 ? 2.42 : 3.12, z, z + 0.18, 0, 360, n)
        m.tube('metal', [0, 0, 21.9], [0, 0, 23], 0.55, 0.55, 16)
        for (const [z, rr] of [[4, 2.3], [18, 3]])
          for (const q of [0, 180]) {
            m.tube('metal', polar(rr - 0.1, q, z), polar(rr + 0.25, q, z), 0.45, 0.45, 16)
            m.bolts(polar(rr + 0.27, q, z), polar(1, q), 0.36, 12, 0.04, 0.14)
          }
        for (const q of [-0.3, 0.3]) m.bar('rail', polar(3.4, 90 + q * 8, 1), polar(3.4, 90 + q * 8, 21), 0.06)
        for (let z = 1.3; z < 21; z += 0.35) m.bar('rail', polar(3.4, 87.6, z), polar(3.4, 92.4, z), 0.035)
      })
      for (const q of range(4)) element(c, 'IFCCOLUMN', 'RCS-SGSUP', add(sg, polar(2.2, q * 90 + 45, -9)), 'sgsup', (m) => m.tube('steel', [0, 0, 0], [0, 0, 8.2], 0.28, 0.28, 10).box('steel', [0, 0, 0], 0.9, 0.9, 0.15).box('metal', [0, 0, 8.2], 0.7, 0.7, 0.3))
      for (const [z, rr] of [[18, 3], [26, 3]])
        fixed(c, 'IFCMEMBER', 'RCS-SGRESTR', z, (m) => m.sector('steel', [sg[0], sg[1], 0], rr + 0.15, rr + 0.5, z, z + 0.35, 0, 360, 24))

      element(c, 'IFCPUMP', 'RCS-RCP', rcp, 'rcp', (m) => {
        m.torus('rcs', [0, 0, 0.6], X, Y, 1.05, 0.55, 24, 12)
        m.tube('rcs', [0, 0, -0.1], [0, 0, 1.4], 1.2, 1.1, 24)
        m.tube('metal', [0, 0, 1.4], [0, 0, 1.9], 1.35, 1.35, 24)
        m.bolts([0, 0, 1.95], Z, 1.15, 24, 0.07, 0.35)
        m.tube('vessel', [0, 0, 1.9], [0, 0, 3.6], 0.8, 0.65, 20)
        m.tube('generator', [0, 0, 3.6], [0, 0, 7], 1.05, 1.05, 24)
        for (let z = 3.9; z < 6.8; z += 0.3) m.sector('dark', [0, 0, 0], 1.04, 1.16, z, z + 0.08, 0, 360, 24)
        m.tube('metal', [0, 0, 7], [0, 0, 7.9], 1.2, 1.2, 24)
        m.box('generator', [1.3, 0, 4.4], 0.6, 0.9, 1.2)
      })
      for (const q of range(3)) element(c, 'IFCCOLUMN', 'RCS-RCPSUP', add(rcp, polar(1.3, q * 120, -3.4)), 'rcpsup', (m) => m.tube('steel', [0, 0, 0], [0, 0, 3.4], 0.2, 0.2, 10).box('steel', [0, 0, 0], 0.7, 0.7, 0.12))

      const legs = { joint: 1.6, flanges: 0, supports: 0, bend: 1.1 }
      pipe(c, 'RCS', 'rcs', 0.55, [polar(rpvR + 0.9, a - 20, 8), polar(7.5, a - 14, 8), add(sg, polar(2.6, a + 160, -1.4)), add(sg, polar(1.2, a + 160, -1.6))], legs)
      pipe(c, 'RCS', 'rcs', 0.58, [add(sg, [0, 0, -2]), add(sg, [0, 0, -7.4]), [rcp[0], rcp[1], 1.6], [rcp[0], rcp[1], 3.4]], legs)
      pipe(c, 'RCS', 'rcs', 0.52, [add(rcp, polar(1.3, a + 180, 0.6)), polar(8.5, a + 27, 4), polar(6.8, a + 23, 8), polar(rpvR + 0.9, a + 20, 8)], legs)
      for (const [leg, at] of [['HOT', polar(8, a - 14, 8)], ['COLD', polar(8, a + 25, 5)]])
        fixed(c, 'IFCMEMBER', `RCS-WHIP${leg}`, 6, (m) => {
          m.torus('steel', at, polar(1, a + 90), Z, 0.82, 0.12, 16, 6)
          m.bar('steel', add(at, [0, 0, -0.8]), [at[0], at[1], 0], 0.35)
        })
      // Main steam and feedwater leave each generator for the penetration area on the turbine side.
      const lane = -9 + i * 6
      const up = add(sg, [0, 0, 23])
      pipe(c, 'MS', 'ms', 0.42, [up, add(sg, [0, 0, 26 + i * 0.3]), [16, lane, 35 + i * 0.3], [20.5, lane, 35 + i * 0.3], [20.5, lane, 22], [TB.x0 - 2, lane, 22]], { floor: undefined, supports: 4 })
      pipe(c, 'FW', 'fw', 0.3, [[TB.x0 - 2, lane + 2, 16], [19, lane + 2, 16], [19, lane + 2, 27 + i * 0.4], [sg[0], sg[1] + 4.2, 27 + i * 0.4], add(sg, [0, 4.2, 9]), add(sg, [0, 2.3, 9])], { valves: 1 })
      // Accumulator tank with its injection line into the cold leg.
      const acc = polar(19, a + 45, 8.2)
      vessel(c, 'IFCTANK', 'SI-ACC', acc, 1.6, 4.2, 'si', { skirt: 2.2 })
      pipe(c, 'SI', 'si', 0.14, [add(acc, [0, 0, -1.2]), add(acc, [0, 0, -5.4]), polar(17, a + 40, 2.8), polar(9, a + 30, 2.8), polar(7.6, a + 24, 4.6), polar(6.9, a + 21, 7.4)], { valves: 1 })
    })

    // Pressurizer with surge line to one hot leg, spray line and relief tank.
    const pzr = polar(14.5, 92, 16)
    vessel(c, 'IFCTANK', 'RCS-PZR', pzr, 1.6, 11, 'rcs', { n: 32, skirt: 2.4, rings: 6, nozzles: 6 })
    for (const q of range(4)) column(c, add(pzr, polar(1.8, q * 90 + 45, -16)), 13.6, 0.35, 'RCS')
    pipe(c, 'RCS', 'rcs', 0.18, [add(pzr, [0, 0, -0.9]), add(pzr, [0, 0, -5]), polar(12, 92, 11), polar(12, 108, 10), polar(9, 120, 9.4), polar(8, 121, 8)], { supports: 0 })
    pipe(c, 'RCS', 'rcs', 0.08, [polar(8, 70, 5.5), polar(10, 80, 14), polar(12.5, 90, 31), add(pzr, [0, 0, 13]), add(pzr, [0, 0, 11.9])], { valves: 1 })
    drum(c, 'IFCTANK', 'RCS-PRT', polar(16, 70, 2), 1.3, 5, 'rcs', X, { saddle: 2 })
    pipe(c, 'RCS', 'rcs', 0.15, [add(pzr, [1.4, 0, 11.5]), add(pzr, [4, 0, 11.5]), [polar(16, 70)[0], polar(16, 70)[1], 27.5], polar(16, 70, 3.4)], { valves: 2 })

    // Annular gallery decks, their steel, rails and stairs.
    for (const z of [6, 12, 18, 24, 31]) {
      const inner = z >= 24 ? 19.5 : 18.2
      for (let i = 0; i < 24; i++) {
        element(c, 'IFCSLAB', 'CTMT-DECK', [0, 0, z - 0.1], k('deck', i, inner), (m) => {
          m.sector('grating', [0, 0, 0], inner, inner + 0.12, 0, 0.1, i * 15, i * 15 + 15, 4)
          m.sector('grating', [0, 0, 0], r - t - 0.3, r - t - 0.18, 0, 0.1, i * 15, i * 15 + 15, 4)
          for (let q = 0; q < 24; q++) m.bar('grating', polar(inner, i * 15 + q * 0.62 + 0.3, 0.07), polar(r - t - 0.2, i * 15 + q * 0.62 + 0.3, 0.07), 0.05)
        })
        beam(c, polar(inner, i * 15, z - 0.35), polar(r - t, i * 15, z - 0.35), 0.4)
        beam(c, polar(inner + 0.2, i * 15, z - 0.35), polar(inner + 0.2, i * 15 + 15, z - 0.35), 0.4)
        railing(c, polar(inner + 0.1, i * 15, z), polar(inner + 0.1, i * 15 + 15, z))
      }
      for (let i = 0; i < 16; i++) column(c, polar(inner + 0.4, i * 22.5 + 5, z - 6), 5.6, 0.3)
    }
    for (const [a, z] of [[12, 0], [192, 0], [40, 6], [220, 6], [70, 12], [250, 12], [100, 18], [130, 24]]) stair(c, polar(17.4, a, z), 6, polar(1, a + 90), 1.2)
    // Operating deck slabs inboard of the gallery, open over the cavity, generators and pressurizer.
    const blocked = (x, y) => Math.hypot(x, y) > 17.8 || (x > -7 && x < 18 && Math.abs(y) < 7) || loops.some((a) => Math.hypot(x - polar(sgRadius, a - 9)[0], y - polar(sgRadius, a - 9)[1]) < 4.6) || Math.hypot(x - pzr[0], y - pzr[1]) < 3.4 || Math.hypot(x, y) < 6.5
    floor(c, 'CTMT-OPDECK', -18, -18, 18, 18, 12, 0.35, 3, 'slab', blocked)

    // Polar crane: rail ring, bridge girders, trolley.
    for (let i = 0; i < 48; i++) {
      element(c, 'IFCBEAM', 'ST-CRANERAIL', [0, 0, 36], k('crail', i), (m) => m.sector('rail', [0, 0, 0], r - t - 1.3, r - t - 0.5, 0, 0.9, i * 7.5, i * 7.5 + 7.5, 2))
      element(c, 'IFCMEMBER', 'ST-CORBEL', polar(r - t - 0.55, i * 7.5 + 3, 34.6), 'corbel', (m) => m.box('steel', [0, 0, 0], 1.0, 0.45, 1.4), { ref: polar(1, i * 7.5 + 3) })
    }
    bridgeCrane(c, -9, -19.5, 19.5, 37.6, 'ST')

    // Spray headers and nozzles high in the dome.
    for (const [rr, z] of [[17, 52], [12, 58], [7, 61.5]]) {
      const ring = range(25).map((i) => polar(rr, i * 15, z))
      pipe(c, 'SI', 'si', 0.11, ring, { joint: 5, flanges: 0, supports: 3 })
      for (let i = 0; i < Math.round(rr * 4); i++) element(c, 'IFCVALVE', 'SI-SPRAY', polar(rr, (i * 360) / Math.round(rr * 4), z - 0.45), 'spray', (m) => m.tube('si', [0, 0, 0.45], [0, 0, 0.1], 0.04, 0.04, 6).tube('metal', [0, 0, 0.1], [0, 0, 0], 0.05, 0.11, 8))
    }
    for (const a of [20, 200]) pipe(c, 'SI', 'si', 0.16, [polar(21.5, a, 0.5), polar(21.5, a, 46), polar(17, a, 52)], { supports: 0 })

    // Ventilation, cooling units, trays, lighting and small bore.
    for (const [z, rr] of [[9.5, 21], [21.5, 21]]) duct(c, range(25).map((i) => polar(rr, i * 15, z)), 0.9, 0.55, { grilles: 4 })
    for (const a of [55, 145, 235, 325]) {
      airUnit(c, polar(20.3, a, 24), polar(1, a + 90))
      duct(c, [polar(20.3, a, 27.1), polar(20.3, a, 33), polar(16, a, 33)], 0.8, 0.8)
      fan(c, polar(20.3, a + 9, 24), 1.1)
    }
    for (const z of [4.6, 5.2, 10.4, 16.4, 17, 22.8, 29.5]) {
      tray(c, range(33).map((i) => polar(22.1, i * 11.25, z)), 0.6, { fill: 6 })
      for (let a = 8; a < 360; a += 18) {
        junction(c, polar(22.55, a, z - 1.6), polar(1, a + 90))
        cableDrop(c, polar(22.4, a, z - 1), polar(22.2, a, z))
      }
    }
    for (const z of [5.3, 11.3, 17.3, 23.3, 30.3]) for (let a = 0; a < 360; a += 9) light(c, polar(19.8, a, z), polar(1, a + 90))
    for (const [z, rr, tag, color] of [[3.4, 21.6, 'SW', 'sw'], [8.3, 22, 'CVCS', 'cvcs'], [14.5, 22.2, 'SW', 'sw'], [15.1, 21.6, 'CVCS', 'cvcs'], [20.2, 22.3, 'SI', 'si'], [27, 22, 'SW', 'sw']])
      pipe(c, tag, color, 0.13, range(19).map((i) => polar(rr, i * 18 + z, z)), { joint: 3, supports: 2.6 })
    for (let a = 4; a < 360; a += 15) for (const [tag, color, rr] of [['SW', 'sw', 22.5], ['CVCS', 'cvcs', 22.3]]) pipe(c, tag, color, 0.05, [polar(rr, a, 0), polar(rr, a, 11.5), polar(rr - 2.5, a + 3, 11.5)], { joint: 3, supports: 0 })
    for (let a = 0; a < 360; a += 30) valve(c, 'SI', 'si', polar(21.5, a + 11, 1.2), polar(1, a + 101), 0.14)
    door(c, polar(r - 0.6, 270, 0), X)
    door(c, polar(r - 0.6, 250, 12), polar(1, 340))
  }

  // ---- turbine hall ----------------------------------------------------------------------------------------------

  function turbineHall() {
    const t = turb
    const { x0, x1, y0, y1, deck, roof, bayX, bayY, axis } = TB
    const xs = steps(x0, x1, bayX)
    const ys = steps(y0, y1, bayY)
    floor(t, 'ST-FLOOR', x0, y0, x1, y1, 0, 0.4, 10, 'basemat')
    for (const x of xs)
      for (const y of ys) {
        element(t, 'IFCFOOTING', 'ST-FTG', [x, y, -1.8], 'ftg', (m) => m.box('basemat', [0, 0, 0], 2.4, 2.4, 0.9).box('basemat', [0, 0, 0.9], 1.1, 1.1, 0.5))
        if (y === y0 || y === y1 || x === x0 || x === x1) for (const [z, h] of [[0, 6], [6, 6], [12, 6], [18, 6], [24, roof - 24]]) column(t, [x, y, z], h, 0.6)
      }
    for (const z of [6, 12, 18, 24, roof]) {
      for (const x of xs) for (let j = 0; j + 1 < ys.length; j++) if (z === roof || x === x0 || x === x1) beam(t, [x, ys[j], z - 0.4], [x, ys[j + 1], z - 0.4], z === roof ? 1.1 : 0.6)
      for (const y of [y0, y1]) for (let i = 0; i + 1 < xs.length; i++) beam(t, [xs[i], y, z - 0.4], [xs[i + 1], y, z - 0.4])
    }
    // Wall and roof bracing, girts, cladding, windows.
    for (const y of [y0, y1])
      for (let i = 0; i + 1 < xs.length; i++) {
        if (i % 3 === 0)
          for (const z of [0, 6, 12, 18]) {
            beam(t, [xs[i], y, z], [xs[i + 1], y, z + 6], 0.18, 'IFCMEMBER')
            beam(t, [xs[i + 1], y, z], [xs[i], y, z + 6], 0.18, 'IFCMEMBER')
          }
        for (const z of [3, 9, 15, 21, 27]) beam(t, [xs[i], y, z], [xs[i + 1], y, z], 0.2, 'IFCMEMBER')
      }
    for (const y of [y0 - 0.5, y1 + 0.5]) {
      for (let z = 0; z < roof; z += 6) wall(t, 'ST-CLAD', [x0, y], [x1, y], z, z === 18 ? 6 : 5.95, 0.15, 'cladding', 5)
      for (let x = x0 + 5; x < x1; x += 10) {
        window(t, [x, y, 20], X)
        window(t, [x, y, 14], X)
      }
      door(t, [x0 + 15, y, 0])
      door(t, [x1 - 15, y, 0])
    }
    for (const x of [x0 - 0.5, x1 + 0.5]) for (let z = 0; z < roof; z += 6) wall(t, 'ST-CLAD', [x, y0], [x, y1], z, 5.95, 0.15, 'cladding', 7)
    for (let i = 0; i + 1 < xs.length; i++)
      for (let j = 0; j + 1 < ys.length; j++) {
        element(t, 'IFCROOF', 'ST-ROOF', [(xs[i] + xs[i + 1]) / 2, (ys[j] + ys[j + 1]) / 2, roof], 'troof', (m) => {
          m.box('cladding', [0, 0, 0], bayX - 0.05, bayY - 0.05, 0.12)
          for (let s = -4; s <= 4; s++) m.box('cladding', [s, 0, 0.12], 0.12, bayY - 0.1, 0.08)
        })
        beam(t, [xs[i], ys[j], roof - 1.5], [xs[i + 1], ys[j + 1], roof - 0.4], 0.2, 'IFCMEMBER')
        for (let s = 1; s < 4; s++) beam(t, [xs[i], ys[j] + (bayY * s) / 4, roof - 0.3], [xs[i + 1], ys[j] + (bayY * s) / 4, roof - 0.3], 0.3)
        fan(t, [(xs[i] + xs[i + 1]) / 2, (ys[j] + ys[j + 1]) / 2 + 3.5, roof + 0.2], 1.4)
      }

    // Operating and mezzanine decks, leaving the turbine bay open for the pedestal and condenser.
    const pit = (x, y) => Math.abs(y - (axis - 16.5)) < 8 && x > x0 + 12 && x < x1 - 8
    for (let x = x0 + 1.5; x < x1; x += 3)
      for (let y = y0 + 1.75; y < y1; y += 3.5) {
        if (!pit(x, y)) grating(t, [x, y, deck], 2.95, 3.45)
        if (!pit(x, y) && (Math.abs(y) > 14 || x < x0 + 12)) grating(t, [x, y, 6], 2.95, 3.45)
      }
    for (const z of [6, deck]) {
      for (const x of xs.slice(1, -1)) for (const y of [-14, 14]) column(t, [x, y, z - 6], 5.55, 0.4)
      for (const y of [-21, -14, -9, 9, 14, 21]) for (let i = 0; i + 1 < xs.length; i++) beam(t, [xs[i], y, z - 0.3], [xs[i + 1], y, z - 0.3], 0.4)
      for (const x of xs) for (const [a, b] of [[y0, -9], [9, y1]]) beam(t, [x, a, z - 0.3], [x, b, z - 0.3], 0.4)
    }
    for (const y of [-8.2, 8.2]) railing(t, [x0 + 12, y, deck], [x1 - 8, y, deck])
    for (const x of [x0 + 12, x1 - 8]) railing(t, [x, -8.2, deck], [x, 8.2, deck])
    for (const [x, y] of [[x0 + 3, y0 + 2], [x0 + 3, y1 - 2], [x1 - 9, y0 + 2], [x1 - 9, y1 - 2]]) {
      stair(t, [x, y, 0], 6, X, 1.4)
      stair(t, [x, y + (y < 0 ? 1.6 : -1.6), 6], 6, X, 1.4)
    }
    bridgeCrane(t, 92, y0 + 1, y1 - 1, 24.5)

    // Turbine pedestal.
    for (const x of [48, 58, 70, 82, 94, 106, 116]) for (const y of [-5.5, 5.5]) fixed(t, 'IFCCOLUMN', 'TG-PEDCOL', 0, (m) => m.box('wall', [x, y, 0], 1.8, 1.8, 10.8).box('basemat', [x, y, 0], 3, 3, 0.8))
    for (const y of [-5.5, 5.5]) for (let x = 46; x < 118; x += 8) slab(t, 'TG-PEDESTAL', x, y - 1.6, x + 7.9, y + 1.6, deck, 1.3, 'wall')

    // Shaft line: HP turbine, three LP turbines, generator and exciter.
    const az = deck + 2.6
    const casing = (what, x, len, r, color) => {
      element(t, 'IFCUNITARYEQUIPMENT', what, [x, 0, az], k('casing', len, r, color), (m) => {
        const n = 32
        m.tube(color, [-len / 2 + 1, 0, 0], [len / 2 - 1, 0, 0], r, r, n)
        for (const s of [-1, 1]) {
          m.tube(color, [s * (len / 2 - 1), 0, 0], [s * (len / 2), 0, 0], r, r * 0.55, n, { capA: false })
          m.tube('metal', [s * (len / 2), 0, 0], [s * (len / 2 + 0.6), 0, 0], r * 0.28, r * 0.28, 16)
        }
        for (let q = -len / 2 + 1.2; q < len / 2 - 1; q += 1.1) m.torus('metal', [q, 0, 0], Y, Z, r, 0.07, n, 4)
        for (const s of [-1, 1]) {
          m.box('metal', [0, s * r, -0.2], len - 1.6, 0.35, 0.4)
          for (let q = -len / 2 + 1.2; q < len / 2 - 1; q += 0.45) m.tube('bolt', [q, s * (r + 0.05), -0.35], [q, s * (r + 0.05), 0.35], 0.07, 0.07, 6)
          for (const e of [-1, 1]) m.box('steel', [e * (len / 2 - 1.6), s * (r - 0.2), -2.6], 1.2, 0.9, 1.8)
        }
        m.box(color, [0, 0, r - 0.2], len * 0.45, r * 0.7, 0.55)
      })
      slab(t, 'TG-SOLE', x - len / 2, -4, x + len / 2, -2.6, deck + 0.3, 0.3, 'dark')
      slab(t, 'TG-SOLE', x - len / 2, 2.6, x + len / 2, 4, deck + 0.3, 0.3, 'dark')
    }
    casing('TG-HPT', 53, 7, 2.1, 'turbine')
    casing('TG-LPT', 64.5, 11, 3.4, 'turbine')
    casing('TG-LPT', 78, 11, 3.4, 'turbine')
    casing('TG-LPT', 91.5, 11, 3.4, 'turbine')
    casing('TG-GEN', 106, 11, 2.7, 'generator')
    casing('TG-EXC', 116, 4.5, 1.4, 'generator')
    for (const x of [47.5, 57.8, 71.3, 84.8, 98.8, 113]) element(t, 'IFCUNITARYEQUIPMENT', 'TG-BRG', [x, 0, deck], 'bearing', (m) => m.box('turbine', [0, 0, 0], 1.3, 3, 2.6).tube('turbine', [-0.65, 0, 2.6], [0.65, 0, 2.6], 1.2, 1.2, 20).tube('metal', [-0.8, 0, 2.6], [0.8, 0, 2.6], 0.7, 0.7, 16).bolts([0.7, 0, 2.6], X, 1.0, 16, 0.07, 0.2))

    // Condensers under the LP turbines with tube bundles, water boxes and necks.
    for (const x of [64.5, 78, 91.5]) {
      element(t, 'IFCHEATEXCHANGER', 'TG-COND', [x, 0, 0.8], 'condenser', (m) => {
        for (const sx of [-1, 1]) for (const sy of [-1, 1]) m.box('steel', [sx * 4.8, sy * 3.8, -0.8], 0.6, 0.6, 1.2)
        m.box('vessel', [0, 0, 0.4], 10, 8, 0.15)
        for (const sx of [-1, 1]) m.box('vessel', [sx * 5, 0, 0.4], 0.15, 8, 6)
        for (const sy of [-1, 1]) for (let q = -5; q <= 5; q += 1) m.box('vessel', [q, sy * 4, 0.4], 0.18, 0.25, 6)
        for (const sy of [-1, 1]) m.box('cw', [0, sy * 4.7, 1], 9, 1.3, 4.6)
        for (const sy of [-1, 1]) for (const q of [-3, 0, 3]) m.tube('metal', [q, sy * 5.3, 3], [q, sy * 5.55, 3], 0.8, 0.8, 16).bolts([q, sy * 5.5, 3], Y, 0.68, 12, 0.06, 0.2)
        m.hexa('vessel', [[-4.6, -3.6, 6.4], [4.6, -3.6, 6.4], [4.6, 3.6, 6.4], [-4.6, 3.6, 6.4]], [[-3.6, -2.4, 9], [3.6, -2.4, 9], [3.6, 2.4, 9], [-3.6, 2.4, 9]])
      }, { level: 0 })
      for (let i = 0; i < 12; i++)
        for (let j = 0; j < 8; j++) element(t, 'IFCPIPESEGMENT', 'CW-TUBE', [x - 4.4 + i * 0.8, -4, 1.9 + j * 0.55], 'condtube', (m) => m.tube('metal', [0, 0, 0], [0, 8, 0], 0.09, 0.09, 6, { capA: false, capB: false }), { level: 0 })
    }

    // Moisture separator reheaters on the deck, either side of the LP turbines.
    for (const y of [-15, 15]) drum(t, 'IFCHEATEXCHANGER', 'MS-MSR', [78, y, deck + 3], 2.4, 24, 'ms', X, { saddle: 3 })

    // Main steam: collect from containment, through the stop valves to the HP turbine, then crossunder/over.
    for (let i = 0; i < 4; i++) {
      const lane = -9 + i * 6
      const q = i < 2 ? -1 : 1
      const off = i % 2
      pipe(t, 'MS', 'ms', 0.42, [[x0 - 2, lane, 22], [40 + off * 2.5, lane, 22], [40 + off * 2.5, q * (11 + off * 2), 22], [50.5 + off * 3, q * (11 + off * 2), 22], [50.5 + off * 3, q * (4.5 + off), 22], [50.5 + off * 3, q * (4.5 + off), az], [50.5 + off * 3, q * 2.2, az]], { valves: 2, floor: undefined, supports: 4 })
      vessel(t, 'IFCVALVE', 'MS-MSIV', [38, lane, 21], 0.75, 2, 'ms', { n: 16, rings: 1, nozzles: 0, ladder: false })
    }
    for (const s of [-1, 1]) {
      pipe(t, 'MS', 'ms', 0.6, [[55, s * 2, az - 1], [55, s * 2, 8.5], [58, s * 11, 8.5], [66, s * 15, 8.5], [66, s * 15, deck + 1]], { supports: 3, floor: 0 })
      for (const [i, x] of [64.5, 78, 91.5].entries()) pipe(t, 'MS', 'ms', 0.55, [[70 + i * 8, s * 15, deck + 5.3], [70 + i * 8, s * 15, deck + 8 + i * 0.3], [x, s * 7, deck + 8 + i * 0.3], [x, s * 1, deck + 8 + i * 0.3], [x, s * 0.8, az + 3]], { supports: 0, flanges: 2 })
      pipe(t, 'MS', 'ms', 0.2, [[68, s * 15, deck + 0.6], [68, s * 18.5, 9], [48, s * 18.5, 9], [48, s * 22, 4.2]], { valves: 1 })
    }

    // Feedwater heaters in two trains, pumps, deaerator and the condensate path back to containment.
    for (const [train, y] of [[0, -21], [1, 21]]) {
      for (let i = 0; i < 4; i++) {
        const x = 56 + i * 17
        drum(t, 'IFCHEATEXCHANGER', 'FW-HTR', [x, y, i % 2 ? 8 : 2.4], 1.3, 9, 'fw', X, { saddle: 2 })
        pipe(t, 'MS', 'ms', 0.25, [[x - 1.6, y * 0.34, 5], [x - 1.6, y * 0.6, i % 2 ? 11 : 5], [x - 1.6, y, i % 2 ? 11 : 5], [x - 1.6, y, i % 2 ? 9.6 : 4]], { valves: 1, supports: 3 })
        if (i < 3) pipe(t, 'FW', 'fw', 0.3, [[x + 1.6, y, i % 2 ? 9.4 : 3.8], [x + 1.6, y, i % 2 ? 10.6 : 5.2], [x + 8.5, y, i % 2 ? 10.6 : 5.2], [x + 15.4, y, i % 2 ? 3.8 : 9.4]], { valves: 1 })
        pipe(t, 'FW', 'fw', 0.12, [[x + 1.6, y, i % 2 ? 6.6 : 1], [x + 1.6, y * 1.18, 0.7], [x + 9, y * 1.18, 0.7]], { valves: 1, floor: 0 })
      }
      for (const [i, x] of [42, 47].entries()) {
        pump(t, 'FW', [x, y + (train ? -1 : 1), 0], 1.3, 'fw', Y.map((v) => v * (train ? -1 : 1)))
        pipe(t, 'FW', 'fw', 0.3, [[x, y + (train ? -1 : 1), 2.5], [x, y + (train ? -1 : 1), 14 + i], [x, -9 + (train * 2 + i) * 6 + 2, 14 + i], [x0 - 2, -9 + (train * 2 + i) * 6 + 2, 16]], { valves: 1, supports: 4 })
      }
      pipe(t, 'FW', 'fw', 0.4, [[107, y, 9.4], [110, y, 9.4], [110, y * 1.24, 1.6], [44, y * 1.24, 1.6], [44, y + (train ? -1 : 1), 1.4]], { valves: 2, floor: 0 })
    }
    for (const x of [100, 106, 112]) for (const y of [-6, 6]) pump(t, 'FW', [x + 6, y * 1.9, 0], 1.0, 'fw', X)
    for (const x of [64.5, 78, 91.5]) {
      pipe(t, 'FW', 'fw', 0.3, [[x + 2, 4, 1], [x + 2, 10, 0.8], [118, 10, 0.8], [118, 11.5, 0.9]], { floor: 0, valves: 1 })
      for (const s of [-1, 1]) pipe(t, 'CW', 'cw', 1.1, [[x + s * 2, s * 5.5, 3.8], [x + s * 2, s * 7.5, 3.8], [x + s * 2, s * 7.5, -1.4], [x + s * 2, s * 24, -1.4], [x1 + 3, s * 24 + (x - 78) / 9, -1.4]], { flanges: 2, supports: 0, joint: 4 })
    }
    for (const y of [-20, 20]) drum(t, 'IFCTANK', 'FW-DA', [118, y, deck + 4], 2.2, 14, 'fw', X, { saddle: 4 })
    for (const s of [-1, 1]) pipe(t, 'FW', 'fw', 0.45, [[111, s * 20, deck + 4], [108, s * 20, deck + 4], [108, s * 23, 10], [108, s * 23, 9.4]], { valves: 1 })

    // Lube oil, seal oil, closed cooling and compressed air skids.
    for (let i = 0; i < 6; i++) {
      const x = 98 + i * 5.4
      drum(t, 'IFCTANK', 'TG-LUBE', [x, -12, 1.8], 1.0, 3, 'turbine', Y, { saddle: 1.6 })
      pump(t, 'TG', [x, -9, 0], 0.7, 'turbine', Y)
      drum(t, 'IFCHEATEXCHANGER', 'SW-TBCCW', [x, 12, 1.6], 0.7, 4, 'sw', Y, { saddle: 1.4 })
      pipe(t, 'SW', 'sw', 0.18, [[x, 12, 2.6], [x, 12, 4.4], [x, 25.5, 4.4]], { valves: 1, supports: 3 })
      pipe(t, 'TG', 'turbine', 0.1, [[x, -12, 3], [x, -12, 9], [x, -3, 9], [x, -3, deck]], { valves: 1 })
    }

    // Overhead pipe galleries, small bore, trays, ducts, panels and lights.
    for (const [y, tag, color, rr] of [[-26.5, 'SW', 'sw', 0.25], [-25.6, 'FW', 'fw', 0.18], [-24.8, 'TG', 'turbine', 0.12], [24.8, 'SW', 'sw', 0.12], [25.6, 'MS', 'ms', 0.18], [26.5, 'SW', 'sw', 0.25]])
      for (const z of [4.9, 10.4]) pipe(t, tag, color, rr, [[x0 + 2, y, z], [x1 - 2, y, z]], { supports: 3.3, valves: 3 })
    for (let x = x0 + 4; x < x1 - 2; x += 4)
      for (const s of [-1, 1]) pipe(t, 'SW', 'sw', 0.06, [[x, s * 27.2, 0.2], [x, s * 27.2, 9.5], [x, s * 23, 9.5], [x + 2, s * 23, 11.5]], { supports: 0, valves: 0 })
    for (const y of [-27.3, -23.6, 23.6, 27.3]) for (const z of [5.4, 11, 17]) tray(t, [[x0 + 1, y, z], [x1 - 1, y, z]], 0.6, { fill: 6 })
    for (const x of xs.slice(0, -1)) for (const z of [5.2, 10.8]) tray(t, [[x + 3, -23.6, z], [x + 3, -15, z]], 0.45)
    // Main cable-spreading conduit banks beside the galleries, with risers from the switchgear line up to the trays.
    for (const y of [-22.6, 22.6]) for (const z of [6.1, 11.7]) conduitBank(t, [x0 + 1, y, z], [x1 - 1, y, z], 10, 3, 0.08)
    for (let x = x0 + 14; x < x1 - 2; x += 6) for (const y of [-27, 27]) conduitBank(t, [x, y, 6.6], [x, y, 11], 6, 2, 0.08)
    for (const y of [-19, 19]) {
      duct(t, [[x0 + 2, y, 18.5], [x1 - 2, y, 18.5]], 1.4, 0.9, { grilles: 3 })
      for (const x of [50, 70, 90, 110]) duct(t, [[x, y, 18.5], [x, y + (y < 0 ? -6 : 6), 18.5], [x, y + (y < 0 ? -6 : 6), 14]], 0.7, 0.5, { grilles: 2 })
      for (const x of [56, 96]) airUnit(t, [x, y * 1.25, deck], X)
    }
    for (let x = x0 + 14; x < x1 - 14; x += 1.0) {
      cabinet(t, [x, y0 + 1.2, 6], [-1, 0, 0])
      if (x < 80) cabinet(t, [x, y1 - 1.2, 6], X)
    }
    for (const z of [5.3, 11.3]) lighting(t, x0 + 4, -23, x1 - 4, 23, z, 4, 4.6, (x, y) => Math.abs(y) > 9)
    lighting(t, x0 + 6, -21, x1 - 6, 21, 27, 8, 7)
    for (const x of xs) for (const y of [y0 + 0.6, y1 - 0.6]) for (const z of [1.4, 7.4, 13.4]) junction(t, [x, y, z], X)
  }

  // ---- auxiliary building ----------------------------------------------------------------------------------------

  function auxiliary() {
    const a = aux
    const { x0, x1, y0, y1, roof, bay } = AB
    const xs = steps(x0, x1, bay)
    const ys = steps(y0, y1, bay)
    floor(a, 'ST-BASEMAT', x0, y0, x1, y1, 0, 0.6, bay, 'basemat')
    for (const z of [6, 12]) floor(a, 'ST-FLOOR', x0, y0, x1, y1, z, 0.3, bay / 2, 'slab', (x, y) => x > x0 + 6 && x < x0 + 12 && y > y0 + 6 && y < y0 + 12)
    for (let i = 0; i < xs.length - 1; i++) for (let j = 0; j < ys.length - 1; j++) element(a, 'IFCROOF', 'ST-ROOF', [xs[i] + bay / 2, ys[j] + bay / 2, roof], 'aroof', (m) => m.box('dome', [0, 0, 0], bay - 0.05, bay - 0.05, 0.3))
    for (const z of [0, 6, 12]) {
      for (const x of xs) for (const y of ys) column(a, [x, y, z], 5.7, 0.4)
      for (const x of xs) for (let j = 0; j + 1 < ys.length; j++) beam(a, [x, ys[j], z + 5.45], [x, ys[j + 1], z + 5.45], 0.5)
      for (const y of ys) for (let i = 0; i + 1 < xs.length; i++) beam(a, [xs[i], y, z + 5.45], [xs[i + 1], y, z + 5.45], 0.5)
      for (let i = 0; i + 1 < xs.length; i++) for (let j = 0; j + 1 < ys.length; j++) beam(a, [xs[i] + 3, ys[j], z + 5.55], [xs[i] + 3, ys[j + 1], z + 5.55], 0.3)
      // Exterior walls, windows, doors and cubicle partitions.
      for (const [p, q] of [[[x0, y0], [x1, y0]], [[x1, y0], [x1, y1]], [[x1, y1], [x0, y1]], [[x0, y1], [x0, y0]]]) wall(a, 'ST-EXTWALL', p, q, z, 5.95, 0.5)
      for (let x = x0 + 3; x < x1; x += 6) {
        window(a, [x, y1, z + 2.6], X)
        if (z === 12) window(a, [x, y0, z + 2.6], X)
      }
      for (const y of [y0 + 12, y0 + 24]) {
        for (let x = x0; x < x1; x += 6) {
          wall(a, 'ST-CUBWALL', [x, y], [x + 4.2, y], z, 4.2, 0.3, 'wall', 4.2)
          door(a, [x + 5.1, y, z])
        }
      }
      for (let x = x0 + 12; x < x1; x += 12) wall(a, 'ST-CUBWALL', [x, y0 + 24], [x, y1], z, 4.2, 0.3, 'wall', 6)
      lighting(a, x0 + 2.5, y0 + 3, x1 - 2.5, y1 - 3, z + 4.7, 3.6, 6)
      // Services along the two corridors.
      for (const y of [y0 + 10, y0 + 22]) {
        duct(a, [[x0 + 1.5, y, z + 4.6], [x1 - 1.5, y, z + 4.6]], 0.8, 0.45, { grilles: 3 })
        tray(a, [[x0 + 1.5, y + 1, z + 4.4], [x1 - 1.5, y + 1, z + 4.4]], 0.6, { fill: 6 })
        tray(a, [[x0 + 1.5, y + 1, z + 3.9], [x1 - 1.5, y + 1, z + 3.9]], 0.45)
        for (const [dy, tag, color, rr] of [[-1.0, 'SW', 'sw', 0.14], [-1.45, 'CVCS', 'cvcs', 0.08], [-1.8, 'SI', 'si', 0.1], [-2.15, 'SF', 'sfp', 0.07]])
          pipe(a, tag, color, rr, [[x0 + 1.5, y + dy, z + 4.1], [x1 - 1.5, y + dy, z + 4.1]], { valves: 2, supports: 2.5 })
        for (let x = x0 + 4; x < x1; x += 4.5) {
          junction(a, [x, y + 1.5, z + 1.3])
          cableDrop(a, [x, y + 1.5, z + 2.6], [x, y + 1, z + 4.4])
        }
      }
      for (let x = x0 + 3; x < x1; x += 6) duct(a, [[x, y0 + 10, z + 4.6], [x, y0 + 3, z + 4.6], [x, y0 + 3, z + 3.6]], 0.4, 0.3)
    }
    for (const z of [0, 6, 12]) stair(a, [x0 + 6.2, y0 + 9, z], 6, X, 1.4)
    for (let x = x0; x < x1; x += 6) for (const y of [y0 - 0.4, y1 + 0.4]) railing(a, [x, y, roof + 0.3], [x + 6, y, roof + 0.3])
    for (let x = x0 + 5; x < x1; x += 10) {
      airUnit(a, [x, y0 + 8, roof + 0.3], X)
      for (const dx of [-2.4, 0, 2.4]) fan(a, [x + dx, y0 + 16, roof + 0.3])
      duct(a, [[x - 1.2, y0 + 8, roof + 3.4], [x - 1.2, y0 + 8, roof + 4.2], [x - 1.2, y0 + 26, roof + 4.2], [x - 1.2, y0 + 26, roof + 0.3]], 0.9, 0.7)
    }

    // Grade level: safety injection, charging, RHR and their exchangers.
    const rows = [
      ['SI', 'si', 'SI-HHSI', y0 + 3],
      ['CVCS', 'cvcs', 'CVCS-CHG', y0 + 15],
      ['SI', 'si', 'SI-RHR', y0 + 27],
    ]
    for (const [tag, color, , y] of rows)
      for (let i = 0; i < 7; i++) {
        const x = x0 + 14 + i * 6.2
        if (x > x1 - 4) continue
        pump(a, tag, [x, y, 0], 0.95, color, Y)
        pipe(a, tag, color, 0.14, [[x, y, 1.85], [x, y, 3.0], [x + 1.6, y, 3.0], [x + 1.6, y + 3.6, 3.0], [x + 1.6, y + 3.6, 5.2]], { valves: 1 })
        pipe(a, tag, color, 0.18, [[x, y - 0.8, 0.85], [x, y - 2, 0.85], [x - 1.8, y - 2, 0.85], [x - 1.8, y - 2, 5.2]], { valves: 1, floor: 0 })
        cabinet(a, [x + 2.6, y - 1.6, 0], X, 'EL-LCP')
      }
    for (let i = 0; i < 5; i++) {
      const x = x0 + 6 + i * 11
      drum(a, 'IFCHEATEXCHANGER', 'SI-RHRHX', [x, y1 - 4, 1.8], 0.9, 6, 'si', X, { saddle: 1.6 })
      drum(a, 'IFCHEATEXCHANGER', 'SW-CCWHX', [x, y1 - 1.8, 3.9], 0.75, 6, 'sw', X, { saddle: 3.7 })
      pipe(a, 'SW', 'sw', 0.2, [[x + 1, y1 - 1.8, 4.9], [x + 1, y1 - 1.8, 5.2], [x + 1, y0 + 21, 5.2]], { valves: 1 })
    }

    // Mezzanine: CVCS tanks, demineralizers, filters and boric acid.
    for (let i = 0; i < 6; i++) {
      const x = x0 + 14 + i * 7.5
      vessel(a, 'IFCTANK', 'CVCS-DEMIN', [x, y0 + 16, 7.4], 0.9, 2.2, 'cvcs', { skirt: 1.4 })
      vessel(a, 'IFCTANK', 'CVCS-BAT', [x, y0 + 29, 7], 1.6, 2.6, 'cvcs', { skirt: 1 })
      pipe(a, 'CVCS', 'cvcs', 0.09, [[x, y0 + 16, 11.1], [x, y0 + 16, 11.3], [x + 2, y0 + 16, 11.3], [x + 2, y0 + 29, 11.3], [x, y0 + 29, 11.3], [x, y0 + 29, 10.8]], { valves: 1 })
      pipe(a, 'CVCS', 'cvcs', 0.07, [[x, y0 + 16, 6.4], [x, y0 + 14, 6.4], [x, y0 + 14, 10.2], [x, y0 + 8.3, 10.2]], { valves: 1, floor: 6 })
      pump(a, 'CVCS', [x, y0 + 33, 6], 0.7, 'cvcs', X)
    }
    for (let i = 0; i < 14; i++) vessel(a, 'IFCTANK', 'CVCS-FILT', [x0 + 15 + i * 2.9, y0 + 3.5, 6.9], 0.4, 1.3, 'metal', { n: 14, skirt: 0.8, rings: 1, nozzles: 2, ladder: false })
    for (const y of [y0 + 1.6, y0 + 5.4]) pipe(a, 'CVCS', 'cvcs', 0.08, [[x0 + 14, y, 7], [x1 - 6, y, 7]], { valves: 6, floor: 6 })

    // Operating deck: the main control room, then the relay room, switchgear, battery rooms and their wiring.
    controlRoom(a, 12)
    for (const y of [y0 + 13.5, y0 + 15])
      for (let x = x0 + 4; x < x1 - 4; x += 1.0) relayRack(a, [x, y, 12], y < y0 + 14 ? [0, -1, 0] : [0, 1, 0])
    for (const y of [y0 + 20, y0 + 23, y0 + 26]) for (let x = x0 + 2; x < x1 - 2; x += 1.0) cabinet(a, [x, y, 12], X, 'EL-SWGR')
    for (let x = x0 + 5; x < x1 - 5; x += 4) conduitBank(a, [x, y0 + 16, 13.6], [x, y0 + 19, 13.6], 6, 2) // relay → switchgear
    for (let x = x0 + 8; x < x1 - 8; x += 7) conduitBank(a, [x, y0 + 21, 14.6], [x, y0 + 21, 11.6], 8, 3) // riser drops to the deck
    for (let x = x0 + 2; x < x1 - 2; x += 1.6)
      for (const y of [y0 + 29, y0 + 32, y0 + 35])
        element(a, 'IFCELECTRICAPPLIANCE', 'EL-BATT', [x, y, 12], 'battery', (m) => {
          for (const z of [0.3, 1.1]) {
            m.box('steel', [0, 0, z - 0.08], 1.45, 0.9, 0.06)
            for (let q = 0; q < 6; q++) {
              m.box('glass', [-0.6 + q * 0.24, 0, z], 0.2, 0.7, 0.45)
              m.box('panel', [-0.6 + q * 0.24, 0.2, z + 0.45], 0.06, 0.06, 0.07)
            }
          }
          for (const sx of [-0.72, 0.72]) m.box('steel', [sx, 0, 0], 0.06, 0.9, 1.6)
        })
  }

  // ---- fuel handling ---------------------------------------------------------------------------------------------

  function fuelBuilding() {
    const f = fuel
    const { x0, x1, y0, y1, roof, deck } = FB
    const pool = { x0: x0 + 8, x1: x1 - 6, y0: y0 + 10, y1: y1 - 10, z: 0 }
    const inPool = (x, y) => x > pool.x0 && x < pool.x1 && y > pool.y0 && y < pool.y1
    floor(f, 'ST-BASEMAT', x0, y0, x1, y1, pool.z, 0.8, 4, 'basemat')
    // Pool walls, liner, water and the gates.
    for (const [p, q] of [[[pool.x0, pool.y0], [pool.x1, pool.y0]], [[pool.x1, pool.y0], [pool.x1, pool.y1]], [[pool.x1, pool.y1], [pool.x0, pool.y1]], [[pool.x0, pool.y1], [pool.x0, pool.y0]]]) {
      wall(f, 'SF-POOLWALL', p, q, pool.z, deck - pool.z, 1.2, 'wall', 4)
      for (let z = 1; z < deck; z += 1.5) beam(f, [p[0], p[1], z], [q[0], q[1], z], 0.14, 'IFCMEMBER', 'SF')
    }
    floor(f, 'SF-LINER', pool.x0 + 0.6, pool.y0 + 0.6, pool.x1 - 0.6, pool.y1 - 0.6, pool.z + 0.1, 0.1, 3, 'metal')
    element(f, 'IFCFLOWSTORAGEDEVICE', 'SF-WATER', [(pool.x0 + pool.x1) / 2, (pool.y0 + pool.y1) / 2, deck - 1.2], 'water', (m) => m.box('water', [0, 0, 0], pool.x1 - pool.x0 - 1.3, pool.y1 - pool.y0 - 1.3, 0.05))
    wall(f, 'SF-CASKWALL', [pool.x0 + 6, pool.y0], [pool.x0 + 6, pool.y1], pool.z, deck - 2, 0.6, 'wall', 4)
    // Fuel racks: modules of square cells, some holding assemblies.
    let module = 0
    for (let x = pool.x0 + 8.2; x < pool.x1 - 1.8; x += 2.05)
      for (let y = pool.y0 + 2; y < pool.y1 - 1.8; y += 2.05) {
        const filled = module++ % 3
        element(f, 'IFCFLOWSTORAGEDEVICE', 'SF-RACK', [x, y, 0.3], k('rack', filled), (m) => {
          m.box('metal', [0, 0, 0], 1.9, 1.9, 0.12)
          for (let i = 0; i <= 5; i++) {
            const u = -0.9 + i * 0.36
            for (const z of [1.4, 2.8, 4.2]) {
              m.box('metal', [u, 0, z], 0.025, 1.82, 0.12)
              m.box('metal', [0, u, z], 1.82, 0.025, 0.12)
            }
            for (let j = 0; j <= 5; j += 5) m.box('metal', [u, -0.9 + j * 0.36, 0.1], 0.04, 0.04, 4.25)
          }
          for (let i = 0; i < 5; i++)
            for (let j = 0; j < 5; j++)
              if ((i * 2 + j * 3) % 3 <= filled) {
                const c = [-0.72 + i * 0.36, -0.72 + j * 0.36, 0]
                m.box('sfp', add(c, [0, 0, 0.2]), 0.21, 0.21, 3.9)
                m.box('dark', add(c, [0, 0, 4.1]), 0.24, 0.24, 0.14)
              }
        }, { level: -10 })
      }
    for (const y of [pool.y0 - 1, pool.y1 + 1]) beam(f, [pool.x0 - 2, y, deck + 0.2], [pool.x1 + 2, y, deck + 0.2], 0.4, 'IFCBEAM', 'SF')
    fixed(f, 'IFCELECTRICAPPLIANCE', 'SF-FHB', deck, (m) => {
      const x = pool.x0 + 14
      for (const dx of [-0.8, 0.8]) m.bar('rail', [x + dx, pool.y0 - 1, deck + 1], [x + dx, pool.y1 + 1, deck + 1], 0.35, 0.6)
      for (let y = pool.y0; y < pool.y1; y += 1.2) m.bar('rail', [x - 0.8, y, deck + 1.3], [x + 0.8, y, deck + 1.3], 0.12)
      for (const dx of [-1, 1]) for (const dy of [-1, 1]) m.box('rail', [x + dx * 0.8, 1 + dy, deck + 1.3], 0.2, 0.2, 3)
      m.box('generator', [x, 1, deck + 4.3], 2.4, 2.6, 0.8)
      m.tube('metal', [x, 1, deck + 4.3], [x, 1, 5.5], 0.28, 0.28, 14)
      m.tube('dark', [x, 1, 5.5], [x, 1, 4.8], 0.35, 0.2, 10)
    })

    // Deck around the pool, columns, walls, roof, crane and services.
    for (let x = x0 + 1.5; x < x1; x += 3) for (let y = y0 + 1.5; y < y1; y += 3) if (!inPool(x, y)) slab(f, 'ST-DECK', x - 1.48, y - 1.48, x + 1.48, y + 1.48, deck, 0.4)
    for (const [p, q] of [[[pool.x0 - 0.8, pool.y0 - 0.8], [pool.x1 + 0.8, pool.y0 - 0.8]], [[pool.x1 + 0.8, pool.y0 - 0.8], [pool.x1 + 0.8, pool.y1 + 0.8]], [[pool.x1 + 0.8, pool.y1 + 0.8], [pool.x0 - 0.8, pool.y1 + 0.8]], [[pool.x0 - 0.8, pool.y1 + 0.8], [pool.x0 - 0.8, pool.y0 - 0.8]]]) railing(f, [...p, deck], [...q, deck], 'SF')
    const xs = range(6).map((i) => x0 + ((x1 - x0) * i) / 5)
    const ys = range(7).map((i) => y0 + ((y1 - y0) * i) / 6)
    for (const x of xs) for (const y of [y0, y1]) for (const [z, h] of [[0, 12], [12, 12]]) column(f, [x, y, z], h, 0.6)
    for (const x of xs) {
      beam(f, [x, y0, roof - 0.5], [x, y1, roof - 0.5], 1.0)
      for (let j = 0; j + 1 < ys.length; j++) beam(f, [x, ys[j], roof - 2], [x, ys[j + 1], roof - 0.6], 0.2, 'IFCMEMBER')
    }
    for (let i = 0; i + 1 < xs.length; i++)
      for (let j = 0; j + 1 < ys.length; j++) element(f, 'IFCROOF', 'ST-ROOF', [(xs[i] + xs[i + 1]) / 2, (ys[j] + ys[j + 1]) / 2, roof], 'froof', (m) => m.box('dome', [0, 0, 0], (x1 - x0) / 5 - 0.05, 6.95, 0.25))
    for (const [p, q] of [[[x0, y0], [x1, y0]], [[x1, y0], [x1, y1]], [[x1, y1], [x0, y1]], [[x0, y1], [x0, y0]]]) for (const z of [0, 6, 12, 18]) wall(f, 'ST-EXTWALL', p, q, z, 5.95, 0.6, 'cladding', 6)
    bridgeCrane(f, x0 + 12, y0 + 1, y1 - 1, 19.5, 'SF')
    stair(f, [x0 + 2, y0 + 2, 0], 12, X, 1.4)
    door(f, [x0 + 30, y0, 0])

    // Pool cooling and cleanup: pumps, exchangers and filters.
    for (let i = 0; i < 4; i++) {
      const x = x0 + 8 + i * 8
      pump(f, 'SF', [x, y0 + 3, 0], 0.9, 'sfp', Y)
      localPanel(f, [x + 2.2, y0 + 3, 0], [0, 1, 0], 'EL-LCS')
      drum(f, 'IFCHEATEXCHANGER', 'SF-HX', [x, y1 - 4, 1.8], 0.9, 5, 'sfp', X, { saddle: 1.6 })
      vessel(f, 'IFCTANK', 'SF-DEMIN', [x + 3.2, y1 - 6.5, 1.8], 0.8, 2, 'sfp', { skirt: 1.2 })
      pipe(f, 'SF', 'sfp', 0.18, [[x, y0 + 3, 1.75], [x, y0 + 3, 4], [x, y0 + 6, 4], [x, y0 + 7, 9], [x, pool.y0 - 1.2, 9], [x, pool.y0 - 1.2, deck + 0.6], [x, pool.y0 + 1.6, deck + 0.6], [x, pool.y0 + 1.6, 6]], { valves: 1, floor: 0 })
      pipe(f, 'SF', 'sfp', 0.16, [[x, pool.y1 - 1.6, 8], [x, pool.y1 - 1.6, deck + 0.5], [x, pool.y1 + 2, deck + 0.5], [x, y1 - 4, 5], [x, y1 - 4, 2.9]], { valves: 1 })
      pipe(f, 'SW', 'sw', 0.14, [[x - 1, y1 - 4, 0.6], [x - 1, y1 - 1.2, 0.6], [x1 - 1, y1 - 1.2, 0.6 + i * 0.4]], { valves: 1, floor: 0 })
    }
    for (const y of [y0 + 1.2, y1 - 1.2]) {
      duct(f, [[x0 + 1.5, y, 17.5], [x1 - 1.5, y, 17.5]], 1.0, 0.6, { grilles: 2 })
      tray(f, [[x0 + 1, y, 10], [x1 - 1, y, 10]], 0.6, { fill: 6 })
      tray(f, [[x0 + 1, y, 16], [x1 - 1, y, 16]], 0.45)
      conduitBank(f, [x0 + 1, y + 0.9, 9.5], [x1 - 1, y + 0.9, 9.5], 6, 2, 0.08)
      for (let x = x0 + 2; x < x1; x += 3) {
        junction(f, [x, y, 13.4])
        cableDrop(f, [x, y, 14.6], [x, y, 16])
      }
    }
    for (let x = x0 + 4; x < x1 - 2; x += 6) conduitBank(f, [x, y0 + 7.5, 2.3], [x, y0 + 7.5, 9.5], 6, 2, 0.08) // MCC risers
    for (let x = x0 + 4; x < x1; x += 4) for (let y = y0 + 4; y < y1; y += 6) light(f, [x, y, 20.6])
    lighting(f, x0 + 3, y0 + 2.5, x1 - 3, y0 + 7, 10.6, 3, 4)
    for (let x = x0 + 3; x < x1 - 3; x += 1.0) cabinet(f, [x, y0 + 7.5, 0], X, 'EL-MCC')
    for (const y of [y0 + 5, y1 - 5]) for (let x = x0 + 4; x < x1; x += 9) airUnit(f, [x, y, roof + 0.3], X)
  }

  // ---- diesel generators -----------------------------------------------------------------------------------------

  function dieselBuilding() {
    const g = dgb
    const { x0, x1, y0, y1, roof } = DG
    floor(g, 'ST-BASEMAT', x0, y0, x1, y1, 0, 0.4, 6, 'basemat')
    for (const [p, q] of [[[x0, y0], [x1, y0]], [[x1, y0], [x1, y1]], [[x1, y1], [x0, y1]], [[x0, y1], [x0, y0]]]) wall(g, 'ST-EXTWALL', p, q, 0, roof, 0.5, 'wall', 6)
    const bay = (x1 - x0) / 2
    wall(g, 'ST-TRAINWALL', [x0 + bay, y0], [x0 + bay, y1], 0, roof, 0.6, 'wall', 6)
    for (let x = x0; x < x1; x += bay / 2) for (let y = y0; y < y1; y += 6) slab(g, 'ST-ROOFSLAB', x, y, x + bay / 2 - 0.05, y + 5.95, roof + 0.3, 0.3, 'dome', 'IFCROOF')
    for (const x of [x0, x0 + bay, x1]) for (const y of steps(y0, y1, 9)) column(g, [x, y, 0], roof - 0.6, 0.45)
    for (const y of steps(y0, y1, 9)) beam(g, [x0, y, roof - 0.4], [x1, y, roof - 0.4], 0.7)
    for (let train = 0; train < 2; train++) {
      const cx = x0 + bay * train + bay / 2
      const cy = y0 + 17
      slab(g, 'EDG-PAD', cx - 4, cy - 10, cx + 4, cy + 8, 0.6, 0.6, 'basemat')
      element(g, 'IFCELECTRICGENERATOR', 'EDG-ENGINE', [cx, cy, 0.6], 'engine', (m) => {
        m.box('diesel', [0, 0, 0], 2.4, 9, 1.4)
        for (const s of [-1, 1])
          for (let i = 0; i < 8; i++) {
            const y = -3.9 + i * 1.1
            m.tube('diesel', [s * 0.5, y, 1.4], [s * 1.25, y, 2.5], 0.42, 0.42, 16)
            m.tube('metal', [s * 1.25, y, 2.5], [s * 1.5, y, 2.87], 0.46, 0.46, 16)
            m.bolts([s * 1.5, y, 2.87], unit([s * 0.56, 0, 0.83]), 0.36, 8, 0.045, 0.14)
            m.tube('dark', [s * 1.15, y, 2.9], [s * 0.25, y, 3.4], 0.13, 0.13, 8)
          }
        for (const x of [-0.25, 0.25]) m.tube('metal', [x, -4.2, 3.4], [x, 4.2, 3.4], 0.3, 0.3, 14)
        for (const y of [-4.9, 4.9]) m.tube('dark', [0, y - 0.3, 1.5], [0, y + 0.3, 1.5], 1.3, 1.3, 24)
        for (const s of [-1, 1]) for (let i = 0; i < 8; i++) m.box('metal', [s * 1.22, -3.9 + i * 1.1, 0.3], 0.08, 0.8, 0.8)
      })
      element(g, 'IFCELECTRICGENERATOR', 'EDG-GEN', [cx, cy - 7.6, 0.6], 'alternator', (m) => {
        m.tube('generator', [0, -1.7, 1.6], [0, 1.7, 1.6], 1.5, 1.5, 28)
        for (let y = -1.4; y <= 1.4; y += 0.28) m.torus('dark', [0, y, 1.6], X, Z, 1.5, 0.05, 28, 4)
        m.box('generator', [0, 0, 0], 2.6, 3.6, 0.5)
        m.box('generator', [1.5, 0, 1.6], 0.6, 1.4, 1.2)
        m.tube('metal', [0, 1.7, 1.6], [0, 2.5, 1.6], 0.3, 0.3, 12)
      })
      drum(g, 'IFCTANK', 'EDG-DAYTANK', [cx - 6.5, cy + 8, 5.5], 1.1, 4, 'diesel', Y, { saddle: 5.5 })
      drum(g, 'IFCHEATEXCHANGER', 'EDG-LOHX', [cx + 6, cy + 2, 1.5], 0.6, 4, 'sw', Y, { saddle: 1.3 })
      for (const dx of [-3, 3]) {
        vessel(g, 'IFCTANK', 'EDG-AIRRCV', [cx + dx * 2, cy - 11, 1], 0.6, 2.4, 'metal', { n: 14, skirt: 0.8, rings: 1, nozzles: 2, ladder: false })
        pump(g, 'EDG', [cx + dx * 1.9, cy + 9, 0], 0.55, 'diesel', Y)
        pipe(g, 'EDG', 'diesel', 0.08, [[cx - 6.5, cy + 8, 4.4], [cx + dx * 1.9, cy + 8, 4.4], [cx + dx * 1.9, cy + 9, 1.1]], { valves: 1 })
        pipe(g, 'EDG', 'metal', 0.07, [[cx + dx * 2, cy - 11, 3.9], [cx + dx * 2, cy - 11, 4.6], [cx + dx * 0.4, cy - 4, 4.6], [cx + dx * 0.4, cy - 4, 4]], { valves: 1 })
        pipe(g, 'EDG', 'dark', 0.45, [[cx + dx * 0.1, cy + dx * 0.5, 4.1], [cx + dx * 0.3, cy + dx * 0.5, 6.8], [cx + dx * 0.3, y1 - 3, 6.8], [cx + dx * 0.3, y1 - 3, roof + 6]], { supports: 2.5, flanges: 2 })
      }
      pipe(g, 'SW', 'sw', 0.16, [[cx + 6, cy + 2, 2.4], [cx + 6, cy + 2, 3.2], [cx + 2.2, cy + 2, 3.2], [cx + 1.4, cy + 2, 1.6]], { valves: 1 })
      for (let i = 0; i < 9; i++) cabinet(g, [cx - 4 + i, y0 + 1.4, 0], [-1, 0, 0], 'EDG-CTRL')
      conduitBank(g, [cx - 4, y0 + 2.2, 2.3], [cx + 4, y0 + 2.2, 2.3], 8, 2, 0.08)
      for (let i = 0; i < 4; i++) conduitBank(g, [cx - 3 + i * 2, y0 + 2.2, 2.3], [cx - 3 + i * 2, cy - 2, 2.3], 5, 2, 0.08)
      duct(g, [[cx - 7, y0 + 3, 7], [cx - 7, y1 - 3, 7]], 1.0, 0.7, { grilles: 2 })
      tray(g, [[cx + 7.5, y0 + 1.5, 5], [cx + 7.5, y1 - 1.5, 5]], 0.6, { fill: 6 })
      tray(g, [[cx + 7.5, y0 + 1.5, 4.4], [cx + 7.5, y1 - 1.5, 4.4]], 0.45)
      for (let y = y0 + 4; y < y1 - 2; y += 4) for (const dx of [-5, 0, 5]) light(g, [cx + dx, y, 7.6], Y)
      for (let i = 0; i < 3; i++) fan(g, [cx - 4 + i * 4, y1 - 6, roof + 0.3], 1.3)
      door(g, [cx, y0, 0])
      drum(g, 'IFCTANK', 'EDG-FOST', [cx, y0 - 8, 2.4], 2.0, 11, 'diesel', X, { saddle: 2.4 })
      pipe(g, 'EDG', 'diesel', 0.1, [[cx, y0 - 8, 4.6], [cx, y0 - 8, 5.4], [cx - 6.5, y0 - 8, 5.4], [cx - 6.5, cy + 6, 6.8]], { valves: 1, supports: 3 })
    }
  }

  // ---- yard ------------------------------------------------------------------------------------------------------

  function yardWorks() {
    const s = yard
    // Roads and ground paving.
    for (let x = -90; x < 170; x += 10) slab(s, 'ST-ROAD', x, -98, x + 9.95, -91, 0.05, 0.3, 'road')
    for (let x = -90; x < 140; x += 10) slab(s, 'ST-ROAD', x, 74, x + 9.95, 81, 0.05, 0.3, 'road')
    for (let y = -91; y < 74; y += 10) slab(s, 'ST-ROAD', -90, y, -83, Math.min(y + 9.95, 74), 0.05, 0.3, 'road')

    // Water storage tanks.
    const tanks = [
      ['SI-RWST', 'si', 'SI', -16, -46, 7, 13],
      ['FW-CST', 'fw', 'FW', 2, -46, 6, 11],
      ['FW-DEMIN', 'fw', 'FW', 18, -46, 5, 10],
      ['SW-FIREW', 'sw', 'SW', -16, -68, 6, 9],
      ['CVCS-RMW', 'cvcs', 'CVCS', 2, -68, 5, 9],
      ['SW-RAW', 'sw', 'SW', 18, -68, 5, 8],
    ]
    for (const [what, color, tag, x, y, r, h] of tanks) {
      element(s, 'IFCTANK', what, [x, y, 0.4], k('bigtank', color, r, h), (m) => {
        m.revolve(color, [0, 0, 0], [[r, 0], [r, h], [r * 0.7, h + r * 0.18], [0.01, h + r * 0.26]], 40)
        for (let z = 0; z <= h; z += h / 5) m.torus('metal', [0, 0, z], X, Y, r, 0.08, 40, 4)
        for (let i = 0; i < 40; i++) {
          const a = i * 9
          m.bar('rail', polar(r - 0.15, a, h), polar(r - 0.15, a, h + 1.1), 0.05)
          m.bar('rail', polar(r - 0.15, a, h + 1.1), polar(r - 0.15, a + 9, h + 1.1), 0.05)
        }
        // Spiral stair.
        for (let i = 0; i < h / 0.25; i++) {
          m.box('grating', polar(r + 0.55, i * 4, i * 0.25), 0.9, 0.5, 0.05)
          if (i % 3 === 0) m.bar('rail', polar(r + 0.95, i * 4, i * 0.25), polar(r + 0.95, i * 4, i * 0.25 + 1), 0.05)
        }
      })
      element(s, 'IFCFOOTING', 'ST-TANKPAD', [x, y, -0.4], k('pad', r), (m) => m.sector('basemat', [0, 0, 0], 0.1, r + 0.8, 0, 0.8, 0, 360, 32))
      for (const dx of [-2, 2]) {
        pump(s, tag, [x + dx, y + r + 4, 0], 0.8, color, Y)
        pipe(s, tag, color, 0.2, [[x + dx, y + r - 0.2, 0.9], [x + dx, y + r + 3.3, 0.9]], { valves: 0, floor: 0 })
        pipe(s, tag, color, 0.16, [[x + dx, y + r + 4, 1.5], [x + dx, y + r + 4, 5.4], [x + dx, -30.5, 5.4], [x + dx, -28, 5.4]], { valves: 1, floor: 0, supports: 4 })
      }
    }

    // Pipe racks: auxiliary to turbine hall along the north side, and tank farm to the buildings.
    const rack = (x0, x1, y, width) => {
      for (let x = x0; x <= x1; x += 6) {
        for (const dy of [0, width]) {
          column(s, [x, y + dy, 0], 9.6, 0.35)
          element(s, 'IFCFOOTING', 'ST-FTG', [x, y + dy, -0.9], 'rackftg', (m) => m.box('basemat', [0, 0, 0], 1.2, 1.2, 0.9))
        }
        for (const z of [4.6, 7.0, 9.4]) beam(s, [x, y, z], [x, y + width, z], 0.3)
        if (x + 6 <= x1)
          for (const dy of [0, width]) {
            for (const z of [4.6, 7.0, 9.4]) beam(s, [x, y + dy, z], [x + 6, y + dy, z], 0.25)
            beam(s, [x, y + dy, 0.2], [x + 6, y + dy, 4.4], 0.14, 'IFCMEMBER')
          }
      }
      const lines = [
        ['SW', 'sw', 0.35], ['FW', 'fw', 0.25], ['CVCS', 'cvcs', 0.12], ['SI', 'si', 0.18], ['SF', 'sfp', 0.12], ['SW', 'sw', 0.2], ['FW', 'fw', 0.12], ['MS', 'ms', 0.2],
      ]
      lines.forEach(([tag, color, r], i) => {
        const yy = y + 0.6 + ((i % 4) * (width - 1.2)) / 3
        const z = (i < 4 ? 4.75 : 7.15) + r
        pipe(s, tag, color, r, [[x0 - 0.5, yy, z], [x1 + 0.5, yy, z]], { supports: 3, valves: 2, flanges: 3 })
      })
      tray(s, [[x0, y + 1, 9.75], [x1, y + 1, 9.75]], 0.6, { fill: 6 })
      tray(s, [[x0, y + width - 1, 9.75], [x1, y + width - 1, 9.75]], 0.6, { fill: 6 })
    }
    rack(34, 130, 36, 5)
    rack(-28, 26, -32, 5)
    rack(-28, 26, 68, 4)

    // Main and auxiliary transformers with radiators, bushings and fire walls.
    for (const [i, x] of [112, 124, 136, 148].entries()) {
      const y = -42
      slab(s, 'EL-XFMRPAD', x - 4.5, y - 4.5, x + 4.5, y + 4.5, 0.5, 0.5, 'basemat')
      element(s, 'IFCELECTRICAPPLIANCE', i < 3 ? 'EL-MXFMR' : 'EL-UAT', [x, y, 0.5], 'xfmr', (m) => {
        m.box('transformer', [0, 0, 0], 4, 5, 4.2)
        m.box('transformer', [0, 0, 4.2], 4.3, 5.3, 0.25)
        for (const sx of [-1, 1]) for (let q = 0; q < 16; q++) m.box('metal', [sx * 2.75, -2.2 + q * 0.29, 0.6], 1.1, 0.07, 3.1)
        for (const sx of [-1, 1]) for (const z of [0.9, 3.4]) m.bar('transformer', [sx * 2.75, -2.3, z], [sx * 2.75, 2.3, z], 0.25)
        for (const sx of [-1.2, 0, 1.2]) {
          m.tube('porcelain', [sx, -1.4, 4.4], [sx, -2.2, 7], 0.18, 0.1, 12)
          for (let q = 0; q < 9; q++) {
            const u = 0.08 + q * 0.1
            m.tube('porcelain', [sx, -1.4 - 0.8 * u, 4.4 + 2.6 * u], [sx, -1.4 - 0.8 * (u + 0.03), 4.4 + 2.6 * (u + 0.03)], 0.34, 0.34, 10)
          }
        }
        m.tube('transformer', [-1.8, 1.6, 5.2], [1.8, 1.6, 5.2], 0.6, 0.6, 18)
      })
      wall(s, 'ST-FIREWALL', [x + 6, y - 5], [x + 6, y + 5], 0, 8, 0.4, 'wall', 5)
      for (const dx of [-1.2, 0, 1.2]) pipe(s, 'EL', 'metal', 0.12, [[x + dx, y - 2.2, 7.4], [x + dx, y - 2.2, 10], [x + dx, -66, 10]], { supports: 0, flanges: 0, joint: 3 })
    }
    pipe(s, 'EL', 'metal', 0.5, [[120, -1, 9], [137, -1, 9], [137, -30, 9], [124, -30, 9], [124, -38, 9], [124, -40, 5]], { supports: 4, floor: 0 })

    // Switchyard: gantries, buses, disconnects and breakers.
    for (const y of [-58, -70, -82]) {
      for (let x = 46; x <= 154; x += 12) {
        for (const dx of [-0.4, 0.4]) column(s, [x + dx, y, 0], 11, 0.2, 'EL')
        for (let z = 0; z < 10; z += 1.2) beam(s, [x - 0.4, y, z], [x + 0.4, y, z + 1.2], 0.07, 'IFCMEMBER', 'EL')
      }
      for (let x = 46; x < 154; x += 12) for (const z of [10.6, 11.2]) beam(s, [x, y, z], [x + 12, y, z], 0.2, 'IFCBEAM', 'EL')
      for (let x = 48; x < 152; x += 3) {
        for (const dy of [3, 6, 9]) {
          element(s, 'IFCELECTRICAPPLIANCE', 'EL-DISC', [x, y - dy, 0], 'insulator', (m) => {
            m.box('steel', [0, 0, 0], 0.25, 0.25, 2.6)
            for (let q = 0; q < 8; q++) m.tube('porcelain', [0, 0, 2.6 + q * 0.2], [0, 0, 2.72 + q * 0.2], 0.22, 0.14, 8)
            m.box('metal', [0, 0, 4.2], 0.15, 0.7, 0.12)
          })
        }
      }
      for (const dy of [3, 6, 9]) for (let x = 48; x < 150; x += 3) element(s, 'IFCCABLESEGMENT', 'EL-BUS', [x, y - dy, 4.4], 'bus', (m) => m.tube('metal', [0, 0, 0], [3, 0, 0], 0.07, 0.07, 6))
    }
    for (let x = 52; x < 150; x += 12)
      element(s, 'IFCELECTRICAPPLIANCE', 'EL-BKR', [x, -52, 0], 'breaker', (m) => {
        for (const dx of [-1.6, 0, 1.6]) {
          m.box('steel', [dx, 0, 0], 0.3, 0.3, 1.6)
          m.tube('metal', [dx, -0.9, 2], [dx, 0.9, 2], 0.45, 0.45, 16)
          for (const dy of [-0.6, 0.6]) for (let q = 0; q < 7; q++) m.tube('porcelain', [dx, dy, 2.4 + q * 0.2], [dx, dy, 2.52 + q * 0.2], 0.24, 0.16, 8)
        }
        m.box('transformer', [2.6, 0, 0], 0.8, 1, 1.6)
      })

    // Perimeter fence, light masts and hydrants.
    const fence = [[-94, -102], [176, -102], [176, -96], [248, -108], [248, 108], [-94, 108], [-94, -102]]
    fence.slice(1).forEach((q, i) => railing(s, [...fence[i], 0], [...q, 0]))
    const mast = (x, y) => {
      column(s, [x, y, 0], 14, 0.3, 'EL')
      for (const d of [-0.8, 0.8]) light(s, [x + d, y, 14])
    }
    for (let x = -80; x <= 170; x += 20) {
      mast(x, -88)
      if (x < 145) mast(x, 84)
    }
    for (let x = -80; x < 140; x += 14)
      for (const y of [-89.5, 72.5]) element(s, 'IFCPIPEFITTING', 'SW-HYD', [x, y, 0], 'hydrant', (m) => m.tube('rcs', [0, 0, 0], [0, 0, 0.9], 0.16, 0.16, 10).tube('rcs', [-0.3, 0, 0.6], [0.3, 0, 0.6], 0.1, 0.1, 8).tube('metal', [0, 0, 0.9], [0, 0, 1.05], 0.18, 0.05, 10))
  }

  // ---- intake and cooling towers ---------------------------------------------------------------------------------

  function cooling() {
    const c = cool
    // Circulating water pump house between the turbine hall and the towers.
    floor(c, 'ST-BASEMAT', 140, -28, 160, 28, 0, 0.6, 7, 'basemat')
    for (const x of [140, 150, 160]) for (const y of steps(-28, 28, 9.333)) column(c, [x, y, 0], 9, 0.45)
    for (const y of steps(-28, 28, 9.333)) beam(c, [140, y, 9.2], [160, y, 9.2], 0.6)
    for (let x = 140; x < 160; x += 5) for (let y = -28; y < 27; y += 7) slab(c, 'ST-PHROOF', x, y, x + 4.95, y + 6.95, 9.8, 0.2, 'dome', 'IFCROOF')
    for (const [p, q] of [[[140, -28.5], [160, -28.5]], [[140, 28.5], [160, 28.5]]]) wall(c, 'ST-PHWALL', p, q, 0, 9, 0.3, 'cladding', 5)
    bridgeCrane(c, 150, -27, 27, 7.6)
    ;[-21, -7, 7, 21].forEach((y, i) => {
      element(c, 'IFCPUMP', 'CW-CWP', [148, y, 0], 'cwp', (m) => {
        m.tube('cw', [0, 0, 0], [0, 0, 3], 1.8, 1.6, 28)
        m.torus('cw', [0, 0, 1.4], X, Y, 1.8, 0.5, 28, 10)
        m.tube('metal', [0, 0, 3], [0, 0, 3.4], 2.0, 2.0, 28)
        m.bolts([0, 0, 3.45], Z, 1.75, 24, 0.09, 0.4)
        m.tube('generator', [0, 0, 3.4], [0, 0, 6.6], 1.3, 1.3, 28)
        for (let z = 3.7; z < 6.4; z += 0.3) m.torus('dark', [0, 0, z], X, Y, 1.3, 0.07, 28, 4)
        m.tube('generator', [0, 0, 6.6], [0, 0, 7.3], 1.3, 0.6, 28)
      })
      pipe(c, 'CW', 'cw', 1.1, [[146, y, 1.4], [141, y, 1.4], [141, y, -1.4], [136, y * 1.1, -1.4]], { supports: 0, joint: 3 })
      vessel(c, 'IFCTANK', 'CW-SCREEN', [156, y, 1.6], 1.6, 2.4, 'metal', { skirt: 1.6 })
      pipe(c, 'CW', 'cw', 0.9, [[154.5, y, 2], [149.5, y, 2]], { supports: 0, joint: 2 })
      const ty = TOWER.ys[i < 2 ? 1 : 0]
      pipe(c, 'CW', 'cw', 1.1, [[TOWER.x - TOWER.base - 4, ty + (i % 2 ? 5 : -5), 0.8], [166, ty + (i % 2 ? 5 : -5), 0.8], [166, y, 0.8], [157.5, y, 0.8]], { supports: 6, floor: 0, flanges: 2, joint: 4 })
      pump(c, 'SW', [143, y + 5, 0], 1.0, 'sw', Y)
      localPanel(c, [151, y, 0], [0, 1, 0], 'EL-LCS')
      pipe(c, 'SW', 'sw', 0.3, [[143, y + 5, 1.9], [143, y + 5, 6], [138, y + 5, 6], [134.5, y + 5, 6]], { valves: 1 })
      for (let q = 0; q < 6; q++) cabinet(c, [152 + q, y + 4, 0], X, 'EL-CWMCC')
    })
    // Buried header joining the pump discharges to the condenser inlet and outlet lines.
    pipe(c, 'CW', 'cw', 1.3, [[136.6, -25.5, -1.4], [136.6, 25.5, -1.4]], { supports: 0, joint: 3 })
    for (const y of [-26, 26]) tray(c, [[141, y, 6], [159, y, 6]], 0.6, { fill: 6 })
    lighting(c, 143, -24, 158, 24, 8, 5, 6)

    // Hyperbolic towers on raked legs, with basin, fill, distribution piping and drift fans.
    const { x, ys, base, throat, top, throatZ, height } = TOWER
    const radius = (z) => {
      const span = z < throatZ ? base : top
      const h = z < throatZ ? throatZ : height - throatZ
      return Math.sqrt(throat * throat + (span * span - throat * throat) * ((z - throatZ) / h) ** 2)
    }
    for (const y of ys) {
      const at = [x, y, 0]
      for (let i = 0; i < 16; i++) element(c, 'IFCWALLSTANDARDCASE', 'CW-BASIN', at, k('basin', i), (m) => m.sector('wall', [0, 0, 0], base + 2, base + 3, -1, 1.6, i * 22.5, i * 22.5 + 22.4, 4), { level: 0 })
      element(c, 'IFCFLOWSTORAGEDEVICE', 'CW-BASINW', [x, y, 0.4], 'basinwater', (m) => m.sector('water', [0, 0, 0], 0.1, base + 2, 0, 0.1, 0, 360, 48), { level: 0 })
      element(c, 'IFCFOOTING', 'ST-TWRFTG', [x, y, -2], 'towerftg', (m) => m.sector('basemat', [0, 0, 0], base - 2, base + 3, 0, 1, 0, 360, 48), { level: 0 })
      const legTop = 8
      for (let i = 0; i < 40; i++) {
        const a = i * 9
        for (const s of [-1, 1]) beam(c, add(at, polar(base + 0.5, a + s * 4.5, 0)), add(at, polar(radius(legTop), a, legTop)), 0.6, 'IFCMEMBER', 'CW')
      }
      const lifts = 22
      const lh = (height - legTop) / lifts
      for (let j = 0; j < lifts; j++) {
        const z0 = legTop + j * lh
        for (let i = 0; i < 24; i++)
          element(c, 'IFCWALLSTANDARDCASE', 'CW-SHELL', [x, y, z0], k('shellt', i, j), (m) => m.revolve('tower', [0, 0, 0], [[radius(z0), 0], [radius(z0 + lh / 2), lh / 2], [radius(z0 + lh), lh - 0.05]], 3, i * 15, i * 15 + 14.93), { level: z0 })
      }
      for (const z of [legTop, throatZ, height]) for (let i = 0; i < 24; i++) element(c, 'IFCMEMBER', 'CW-STIFFRING', [x, y, z], k('tring', i, z), (m) => m.sector('wall', [0, 0, 0], radius(z) - 0.2, radius(z) + 0.6, -0.3, 0.3, i * 15, i * 15 + 15, 4))
      // Fill packs on a column grid with spray piping above.
      for (let gx = -30; gx <= 30; gx += 3)
        for (let gy = -30; gy <= 30; gy += 3) {
          if (Math.hypot(gx, gy) > 31) continue
          element(c, 'IFCHEATEXCHANGER', 'CW-FILL', [x + gx, y + gy, 6], 'fill', (m) => {
            for (let q = -5; q <= 5; q++) m.box('cw', [q * 0.26, 0, 0], 0.05, 2.85, 0.9)
          })
          if (gx % 6 === 0 && gy % 6 === 0) column(c, [x + gx, y + gy, 0], 6, 0.35, 'CW')
          element(c, 'IFCVALVE', 'CW-NOZZLE', [x + gx, y + gy, 7.6], 'towernozzle', (m) => m.tube('metal', [0, 0, 0.6], [0, 0, 0.1], 0.06, 0.06, 6).tube('metal', [0, 0, 0.1], [0, 0, 0], 0.08, 0.3, 8))
        }
      for (let gy = -30; gy <= 30; gy += 3) {
        const half = Math.floor(Math.sqrt(31 * 31 - gy * gy) / 3) * 3
        if (half > 0) pipe(c, 'CW', 'cw', 0.18, [[x - half, y + gy, 8.2], [x + half, y + gy, 8.2]], { supports: 0, joint: 3, flanges: 0 })
      }
      pipe(c, 'CW', 'cw', 1.0, [[x - base - 4, y - 5, 0.8], [x - base - 4, y - 5, 8.6], [x + 28, y - 5, 8.6]], { supports: 6, floor: 0, joint: 3 })
      pipe(c, 'CW', 'cw', 1.0, [[x - base - 4, y + 5, 0.8], [x - base - 4, y + 5, 8.6], [x + 28, y + 5, 8.6]], { supports: 6, floor: 0, joint: 3 })
      for (let i = 0; i < 60; i++) light(c, add(at, polar(base + 2.5, i * 6, 2.6)), polar(1, i * 6 + 90))
      for (let i = 0; i < 60; i++) railing(c, add(at, polar(base + 2.5, i * 6, 1.6)), add(at, polar(base + 2.5, i * 6 + 6, 1.6)), 'CW')
    }
  }

  containment()
  turbineHall()
  auxiliary()
  fuelBuilding()
  dieselBuilding()
  yardWorks()
  cooling()

  // ---- relationships ----
  for (const b of buildings) for (const s of b.storeys) if (s.elements.length) emit(`IFCRELCONTAINEDINSPATIALSTRUCTURE(${guid()},${owner},$,$,${list(s.elements)},${s.ref})`)
  for (const [tag, members] of systems) {
    if (!members.length) continue
    const system = emit(`IFCSYSTEM(${root(SYSTEMS[tag])},$)`)
    emit(`IFCRELASSIGNSTOGROUP(${guid()},${owner},$,$,${list(members)},$,${system})`)
  }

  const text = [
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
  return { text, count, triangles, shapes: shapes.size }
}

const output = path.resolve(process.argv[2] ?? DEFAULT_OUTPUT)
const { text, count, triangles, shapes } = build()
fs.mkdirSync(path.dirname(output), { recursive: true })
fs.writeFileSync(output, text)
console.log(`Wrote ${output} (${(text.length / 1e6).toFixed(2)} MB)`)
console.log(`${count} elements, ${shapes} shared shapes, ${triangles.toLocaleString('en-US')} triangles (${(triangles * 3).toLocaleString('en-US')} viewer vertices)`)
