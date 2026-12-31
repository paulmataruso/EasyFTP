#!/usr/bin/env node
// SPDX-License-Identifier: AGPL-3.0-only

// Generates the substation demo model (IFC4, SI metres) used by the CAD preview demo: a generic air-insulated
// 230/115 kV switching and transformer station with line gantries, buses, bay equipment, power transformers, a
// control house, control wiring, grounding and yard lighting. It is an invented illustration, not engineering data
// of any real installation. Self-made, no dependencies, and the output is deterministic. Check it with
// scripts/verify-substation-ifc.mjs.
//
//   node scripts/gen-substation-ifc.mjs [output.ifc]
//
// All geometry is tessellated here (IfcTriangulatedFaceSet) and shared through IfcMappedItem. The viewer bakes
// every instance into real vertices (3 per triangle), so triangle counts per shape are kept deliberately low.

/* global console, URL */
import { createHash } from 'node:crypto'
import fs from 'node:fs'
import path from 'node:path'
import process from 'node:process'
import { fileURLToPath } from 'node:url'

export const FILE_NAME = 'Riverside 230kV Substation - Full Model.ifc'
const DEFAULT_OUTPUT = fileURLToPath(new URL(`../web/e2e/fixtures/cad/${FILE_NAME}`, import.meta.url))

/** Voltage yards: s scales the equipment, T is the common height of device terminals, pitch the phase spacing. */
const KV230 = { tag: 'HV', s: 1, T: 6.2, pitch: 4.5, bus: 8, busY: [18, 15.5, 13] }
const KV115 = { tag: 'LV', s: 0.66, T: 4.4, pitch: 3, bus: 6, busY: [-26, -28, -30] }
const BAYS = [-54, -30, -6] // line and transformer bay centres
const CAP_BAY = 18
const HOUSE = { x0: 50, x1: 70, y0: -18, y1: -6, split: 62, floor: 0.5, h: 4.4 }
const SITE = { x0: -78, x1: 76, y0: -60, y1: 57 }

// name: [r, g, b, transparency]
const COLORS = {
  gravel: [0.56, 0.53, 0.48, 0.22],
  gravel2: [0.46, 0.44, 0.4, 0],
  concrete: [0.74, 0.72, 0.68, 0],
  brick: [0.66, 0.34, 0.24, 0.4],
  wall: [0.72, 0.7, 0.64, 0.4],
  roof: [0.36, 0.38, 0.42, 0.7],
  slab: [0.6, 0.59, 0.56, 0],
  tile: [0.52, 0.54, 0.57, 0],
  glass: [0.6, 0.8, 0.92, 0.6],
  door: [0.3, 0.4, 0.5, 0],
  cladding: [0.55, 0.62, 0.68, 0.4],
  galv: [0.62, 0.66, 0.7, 0],
  steel: [0.42, 0.47, 0.55, 0],
  metal: [0.72, 0.74, 0.78, 0],
  alum: [0.82, 0.84, 0.86, 0],
  bolt: [0.3, 0.3, 0.33, 0],
  dark: [0.16, 0.18, 0.22, 0],
  rail: [0.95, 0.78, 0.1, 0],
  porcelain: [0.45, 0.2, 0.12, 0],
  polymer: [0.55, 0.58, 0.62, 0],
  discglass: [0.3, 0.62, 0.55, 0.15],
  copper: [0.76, 0.45, 0.2, 0],
  conductor: [0.3, 0.32, 0.36, 0],
  conduit: [0.55, 0.57, 0.6, 0],
  tray: [0.93, 0.42, 0.08, 0],
  trench: [0.66, 0.64, 0.6, 0],
  cable: [0.08, 0.08, 0.1, 0],
  cred: [0.8, 0.12, 0.1, 0],
  cblue: [0.1, 0.3, 0.85, 0],
  cyellow: [0.95, 0.8, 0.05, 0],
  cgreen: [0.1, 0.6, 0.2, 0],
  transformer: [0.44, 0.52, 0.5, 0],
  radiator: [0.54, 0.6, 0.58, 0],
  equip: [0.68, 0.72, 0.74, 0],
  panel: [0.6, 0.1, 0.08, 0],
  beige: [0.82, 0.8, 0.74, 0],
  light: [1.0, 0.94, 0.7, 0],
  screen: [0.1, 0.32, 0.22, 0],
  ledr: [0.95, 0.22, 0.17, 0],
  ledg: [0.3, 0.92, 0.42, 0],
  ledw: [1.0, 0.96, 0.82, 0],
  battery: [0.75, 0.82, 0.88, 0.35],
  firered: [0.82, 0.14, 0.12, 0],
  water: [0.1, 0.45, 0.75, 0],
  motor: [0.2, 0.36, 0.66, 0],
}

/** System name by the tag that starts every element name. */
const SYSTEMS = {
  HV: '230kV Switchyard',
  LV: '115kV Switchyard',
  XFMR: 'Power Transformers',
  LINE: 'Transmission Lines',
  CTRL: 'Control and Protection',
  DC: 'Station DC and Batteries',
  AC: 'Station AC Service',
  GND: 'Grounding Grid',
  LT: 'Lighting',
  FIRE: 'Fire Protection',
  ST: 'Structural Steel and Foundations',
  SITE: 'Site and Civil',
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
    let n = BigInt('0x' + createHash('md5').update(`riverside-substation-${guids++}`).digest('hex'))
    let out = ''
    for (let i = 0; i < 22; i++, n >>= 6n) out = GUID_CHARS[Number(n & 63n)] + out
    return `'${out}'`
  }

  // ---- header entities ----
  const person = emit("IFCPERSON($,'Demo',$,$,$,$,$,$)")
  const org = emit("IFCORGANIZATION($,'Riverside Grid Services',$,$,$)")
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
  const project = emit(`IFCPROJECT(${root('Riverside 230kV Substation (demo)')},$,$,$,(${context}),${unitSet})`)
  const localPlacement = (parent, origin, axis, ref) => emit(`IFCLOCALPLACEMENT(${parent},${axis3(origin, axis, ref)})`)
  const sitePlacement = localPlacement('$', [0, 0, 0])
  const site = emit(`IFCSITE(${root('Substation Site')},$,${sitePlacement},$,$,.ELEMENT.,$,$,$,$,$)`)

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

  // ---- generic helpers -------------------------------------------------------------------------------------------

  const sides = (r) => (r >= 0.7 ? 20 : r >= 0.3 ? 14 : r >= 0.12 ? 10 : 6)

  /** A solid tube element from a to b; the shape is shared by every run with the same vector. */
  function rod(bld, type, what, a, b, r, color, { n = 6, level, caps = false } = {}) {
    const d = sub(b, a)
    if (length(d) < 0.02) return
    return element(bld, type, what, a, k('rod', d, r, color, n, caps), (m) => m.tube(color, [0, 0, 0], d, r, r, n, { capA: caps, capB: caps }), { level: level ?? a[2] })
  }

  /** A polyline of rods cut into pieces of at most `seg`, with a fitting at each corner when `elbow` is set. */
  function run(bld, type, what, pts, r, color, { seg = 2, elbow, n = 6, level } = {}) {
    pts.slice(1).forEach((b, i) => {
      const a = pts[i]
      const L = length(sub(b, a))
      if (L < 0.02) return
      const parts = Math.ceil(L / seg - 1e-6)
      for (let j = 0; j < parts; j++) rod(bld, type, what, add(a, mul(sub(b, a), j / parts)), add(a, mul(sub(b, a), (j + 1) / parts)), r, color, { n, level })
      if (elbow && i > 0) element(bld, elbow, `${what}ELB`, a, k('elb', r, color), (m) => m.box(color, [0, 0, -r * 1.4], r * 2.8, r * 2.8, r * 2.8), { level: level ?? a[2] })
    })
  }

  const wire = (bld, tag, pts, color = 'cable', r = 0.02, seg = 1.6) => run(bld, 'IFCCABLESEGMENT', `${tag}-WIRE`, pts, r, color, { seg, n: 4 })
  const conduit = (bld, tag, pts, r = 0.045, seg = 1.5) => run(bld, 'IFCCABLECARRIERSEGMENT', `${tag}-COND`, pts, r, 'conduit', { seg, elbow: 'IFCCABLECARRIERFITTING' })

  /** A sagging conductor from a to b drawn as n short lengths. */
  function sag(bld, tag, a, b, drop, n = 6, r = 0.035, color = 'alum', kind = 'COND') {
    const at = (i) => {
      const t = i / n
      return add(add(a, mul(sub(b, a), t)), [0, 0, -4 * drop * t * (1 - t)])
    }
    for (let i = 0; i < n; i++) rod(bld, 'IFCCABLESEGMENT', `${tag}-${kind}`, at(i), at(i + 1), r, color)
  }

  /** A bolted terminal clamp where a conductor lands. */
  const clamp = (bld, tag, at) => element(bld, 'IFCCABLECARRIERFITTING', `${tag}-CLMP`, at, 'clamp', (m) => {
    m.box('alum', [0, 0, -0.06], 0.16, 0.24, 0.12)
    for (const y of [-0.08, 0.08]) m.tube('bolt', [0, y, -0.09], [0, y, 0.1], 0.02, 0.02, 5)
  })

  // ---- steel, concrete, walls (from the plant generator) ----------------------------------------------------------

  const ishape = (m, color, L, w, d) => {
    for (const s of [-1, 1]) m.box(color, [0, (s * (d - 0.03)) / 2, 0], w, 0.03, L)
    m.box(color, [0, 0, 0], 0.02, d - 0.06, L)
  }
  function column(bld, at, h, w = 0.45, tag = 'ST') {
    element(bld, 'IFCCOLUMN', `${tag}-COL`, at, k('column', w, h), (m) => {
      ishape(m, 'galv', h, w, w)
      m.box('galv', [0, 0, 0], w * 1.7, w * 1.7, 0.05)
      for (const x of [-1, 1]) for (const y of [-1, 1]) m.tube('bolt', [x * w * 0.7, y * w * 0.7, 0], [x * w * 0.7, y * w * 0.7, 0.14], 0.03, 0.03, 6)
    })
  }
  function beam(bld, a, b, d = 0.45, type = 'IFCBEAM', tag = 'ST') {
    const L = length(sub(b, a))
    const axis = unit(sub(b, a))
    const ref = Math.abs(axis[2]) > 0.9 ? X : unit(cross(Z, axis))
    element(bld, type, `${tag}-${type === 'IFCBEAM' ? 'BM' : 'BRC'}`, a, k('beam', type, L, d), (m) => {
      if (type === 'IFCBEAM') {
        ishape(m, 'galv', L, d * 0.45, d)
        for (const z of [0.15, L - 0.17]) m.box('metal', [0, 0, z], d * 0.5, d * 0.7, 0.02)
      } else {
        m.box('galv', [0, 0, 0], d, d * 0.4, L)
        for (const z of [0, L - d * 2]) m.box('metal', [0, 0, z], d * 1.6, 0.02, d * 2)
      }
    }, { axis, ref })
  }

  const slab = (bld, what, x0, y0, x1, y1, z, t, color = 'slab', type = 'IFCSLAB') =>
    element(bld, type, what, [(x0 + x1) / 2, (y0 + y1) / 2, z - t], k('slab', x1 - x0, y1 - y0, t, color), (m) => m.box(color, [0, 0, 0], x1 - x0, y1 - y0, t))

  /** A wall from a to b (plan) in panels, with brick course lines. */
  function wall(bld, what, a, b, z, h, t = 0.4, color = 'wall', panel = 6) {
    const run = [b[0] - a[0], b[1] - a[1], 0]
    const L = length(run)
    const d = unit(run)
    const parts = Math.ceil(L / panel)
    const each = L / parts
    for (let j = 0; j < parts; j++) {
      const p = add([a[0], a[1], z], mul(d, each * j))
      element(bld, 'IFCWALLSTANDARDCASE', what, p, k('wall', each, h, t, color), (m) => {
        m.box(color, [each / 2, 0, 0], each - 0.02, t, h)
        for (const s of [-1, 1]) for (let c = 0.4; c < h; c += 0.4) m.box('concrete', [each / 2, s * (t / 2 + 0.005), c], each - 0.04, 0.01, 0.015)
      }, { ref: d })
    }
  }

  function door(bld, at, ref = X) {
    element(bld, 'IFCDOOR', 'ST-DOOR', at, 'door', (m) => {
      m.box('door', [0, 0, 0], 1.1, 0.4, 2.2)
      for (const s of [-1, 1]) m.box('dark', [s * 0.62, 0, 0], 0.12, 0.46, 2.32)
      m.box('dark', [0, 0, 2.2], 1.12, 0.46, 0.12)
      for (const s of [-1, 1]) m.bar('metal', [0.35, s * 0.27, 0.9], [0.35, s * 0.27, 1.3], 0.05)
      m.box('rail', [0, -0.21, 1.7], 0.3, 0.01, 0.22)
    }, { ref })
  }
  function window(bld, at, ref = X) {
    element(bld, 'IFCWINDOW', 'ST-WIN', at, 'window', (m) => {
      m.box('glass', [0, 0, 0.06], 2.3, 0.36, 1.2)
      for (const z of [0, 1.26]) m.box('dark', [0, 0, z], 2.4, 0.42, 0.07)
      for (const x of [-1.17, 0, 1.17]) m.box('dark', [x, 0, 0.06], 0.06, 0.42, 1.2)
    }, { ref })
  }

  function light(bld, at, ref = X) {
    element(bld, 'IFCLIGHTFIXTURE', 'LT-FIX', at, 'light', (m) => {
      m.box('metal', [0, 0, 0.05], 1.3, 0.3, 0.1)
      for (const y of [-0.08, 0.08]) m.tube('light', [-0.6, y, 0.02], [0.6, y, 0.02], 0.035, 0.035, 6)
      for (const x of [-0.45, 0.45]) m.bar('dark', [x, 0, 0.15], [x, 0, 0.5], 0.02)
    }, { ref })
  }

  function junction(bld, at, ref = X, tag = 'CTRL') {
    element(bld, 'IFCELECTRICAPPLIANCE', `${tag}-JB`, at, 'jbox', (m) => {
      m.box('metal', [0, 0, 0], 0.34, 0.2, 0.4)
      m.box('dark', [0, -0.11, 0.04], 0.28, 0.02, 0.32)
      for (const x of [-0.08, 0.08]) m.tube('dark', [x, 0, -0.08], [x, 0, 0], 0.035, 0.035, 6)
      for (const [x, z] of [[-0.12, 0.07], [0.12, 0.07], [-0.12, 0.33], [0.12, 0.33]]) m.tube('bolt', [x, -0.11, z], [x, -0.135, z], 0.012, 0.012, 5)
    }, { ref })
  }

  /** A ladder cable tray with cables, hangers and tee pieces at corners. */
  function tray(bld, points, w = 0.6, { hang = true, fill = 5 } = {}) {
    points.slice(1).forEach((b, i) => {
      const a = points[i]
      const d = unit(sub(b, a))
      const L = length(sub(b, a))
      const parts = Math.ceil(L / 1.5)
      const each = L / parts
      const vertical = Math.abs(d[2]) > 0.9
      const ref = vertical ? X : unit(cross(Z, d))
      for (let j = 0; j < parts; j++) {
        element(bld, 'IFCCABLECARRIERSEGMENT', 'CTRL-TRAY', add(a, mul(d, each * j)), k('tray', w, each, fill), (m) => {
          for (const s of [-1, 1]) m.box('tray', [(s * w) / 2, 0, 0], 0.035, 0.11, each)
          for (let z = 0.15; z < each; z += 0.3) m.box('tray', [0, -0.045, z], w, 0.02, 0.05)
          for (let c = 0; c < fill; c++) {
            const x = -w / 2 + 0.07 + (c * (w - 0.14)) / Math.max(1, fill - 1)
            m.tube(['cable', 'cable', 'cred', 'cblue', 'cyellow'][c % 5], [x, -0.01, 0], [x, -0.01, each], 0.028, 0.028, 4, { capA: false, capB: false })
          }
        }, { axis: d, ref })
        if (hang && !vertical) {
          element(bld, 'IFCMEMBER', 'ST-HGR', add(a, mul(d, each * (j + 0.5))), k('thgr', w, ref), (m) => {
            m.bar('steel', add(mul(ref, -w / 2 - 0.08), [0, 0, -0.1]), add(mul(ref, w / 2 + 0.08), [0, 0, -0.1]), 0.05)
            for (const s of [-1, 1]) m.bar('steel', add(mul(ref, s * (w / 2 + 0.05)), [0, 0, -0.1]), add(mul(ref, s * (w / 2 + 0.05)), [0, 0, 0.7]), 0.022)
          })
        }
      }
      if (i > 0) element(bld, 'IFCCABLECARRIERFITTING', 'CTRL-TEE', a, k('tcorner', w), (m) => m.box('tray', [0, 0, -0.06], w * 1.15, w * 1.15, 0.03).box('tray', [0, 0, -0.03], w * 0.5, w * 0.5, 0.1))
    })
  }

  // ---- foundations, stands, lattice steel -------------------------------------------------------------------------

  /** A concrete pedestal with anchor bolts, its buried pad, and a ground riser from the grid. */
  function pedestal(bld, at, w = 1.1, tag = 'ST') {
    element(bld, 'IFCFOOTING', `${tag}-PED`, [at[0], at[1], 0], k('ped', w), (m) => {
      m.box('concrete', [0, 0, -0.9], w * 1.5, w * 1.5, 0.3)
      m.box('concrete', [0, 0, -0.6], w, w, 0.9)
      m.box('metal', [0, 0, 0.3], w * 0.8, w * 0.8, 0.03)
      for (const x of [-1, 1]) for (const y of [-1, 1]) {
        m.tube('bolt', [x * w * 0.32, y * w * 0.32, 0.33], [x * w * 0.32, y * w * 0.32, 0.45], 0.022, 0.022, 6)
        m.tube('bolt', [x * w * 0.32, y * w * 0.32, 0.33], [x * w * 0.32, y * w * 0.32, 0.37], 0.045, 0.045, 6)
      }
    }, { level: -1 })
  }

  function groundRiser(bld, x, y, top = 0.7) {
    run(bld, 'IFCCABLESEGMENT', 'GND-RISER', [[x + 0.9, y + 0.9, -0.4], [x + 0.66, y + 0.66, -0.4], [x + 0.56, y + 0.56, 0.02], [x + 0.3, y + 0.3, 0.33], [x + 0.2, y + 0.2, top]], 0.018, 'copper', { seg: 1.5, level: -1 })
    element(bld, 'IFCCABLECARRIERFITTING', 'GND-LUG', [x + 0.2, y + 0.2, top], 'lug', (m) => m.box('copper', [0, 0, -0.04], 0.09, 0.09, 0.08).tube('bolt', [0, -0.06, 0], [0, 0.06, 0], 0.015, 0.015, 6))
  }

  /** A square lattice stand of height h standing on the pedestal at `at`. */
  function stand(bld, at, h, w = 0.7, tag = 'ST') {
    pedestal(bld, at, w + 0.5, tag)
    element(bld, 'IFCCOLUMN', `${tag}-STAND`, [at[0], at[1], 0.33], k('stand', h, w), (m) => {
      const top = h - 0.33
      for (const x of [-1, 1]) for (const y of [-1, 1]) m.bar('galv', [(x * w) / 2, (y * w) / 2, 0], [(x * w) / 2, (y * w) / 2, top], 0.08)
      const panels = Math.max(2, Math.round(top / 0.8))
      for (let i = 0; i < panels; i++) {
        const z0 = (top * i) / panels
        const z1 = (top * (i + 1)) / panels
        const c = [[-w / 2, -w / 2], [w / 2, -w / 2], [w / 2, w / 2], [-w / 2, w / 2]]
        for (let f = 0; f < 4; f++) {
          const p = c[f]
          const q = c[(f + 1) % 4]
          m.bar('galv', [...(i % 2 ? p : q), z0], [...(i % 2 ? q : p), z1], 0.035)
          m.bar('galv', [...p, z1], [...q, z1], 0.035)
        }
      }
      m.box('galv', [0, 0, top - 0.05], w + 0.25, w + 0.25, 0.05)
    })
  }

  /** A lattice tower built member by member. Width tapers from w0 at grade to w1 at height h. */
  function tower(bld, x, y, w0, w1, h, panels, tag = 'ST') {
    const corner = (i, q) => {
      const t = i / panels
      const w = (w0 + (w1 - w0) * t) / 2
      return [x + (q === 0 || q === 3 ? -w : w), y + (q < 2 ? -w : w), 0.3 + h * t]
    }
    for (let q = 0; q < 4; q++) {
      pedestal(bld, corner(0, q), 0.8)
      groundRiser(bld, corner(0, q)[0], corner(0, q)[1])
    }
    for (let i = 0; i < panels; i++)
      for (let q = 0; q < 4; q++) {
        const r = (q + 1) % 4
        rod(bld, 'IFCCOLUMN', `${tag}-LEG`, corner(i, q), corner(i + 1, q), i < panels / 2 ? 0.09 : 0.07, 'galv', { n: 4, caps: true })
        beam(bld, corner(i + 1, q), corner(i + 1, r), 0.08, 'IFCMEMBER', tag)
        beam(bld, corner(i, q), corner(i + 1, r), 0.06, 'IFCMEMBER', tag)
        beam(bld, corner(i, r), corner(i + 1, q), 0.06, 'IFCMEMBER', tag)
        element(bld, 'IFCMEMBER', `${tag}-GUSSET`, corner(i + 1, q), 'gusset', (m) => {
          m.box('metal', [0, 0, -0.12], 0.24, 0.24, 0.02)
          for (const [a, b] of [[-0.07, -0.07], [0.07, -0.07], [0.07, 0.07], [-0.07, 0.07]]) m.tube('bolt', [a, b, -0.14], [a, b, -0.06], 0.016, 0.016, 5)
        })
      }
    // step bolts up one leg
    for (let i = 0; i < panels; i++)
      element(bld, 'IFCMEMBER', `${tag}-STEPBOLT`, corner(i, 1), k('stepb', sub(corner(i + 1, 1), corner(i, 1))), (m) => {
        const d = sub(corner(i + 1, 1), corner(i, 1))
        for (let s = 0; s < 6; s++) m.tube('bolt', mul(d, s / 6), add(mul(d, s / 6), [0.22, 0, 0]), 0.012, 0.012, 4)
      })
  }

  /** A box-truss gantry beam between two points at height z. */
  function truss(bld, a, b, depth = 0.9, tag = 'ST') {
    const L = length(sub(b, a))
    const d = unit(sub(b, a))
    const side = unit(cross(Z, d))
    const n = Math.round(L / 1.5)
    const at = (i, s, z) => add(add(a, mul(d, (L * i) / n)), add(mul(side, (s * depth) / 2), [0, 0, z]))
    for (let i = 0; i < n; i++) {
      for (const s of [-1, 1]) {
        beam(bld, at(i, s, 0), at(i + 1, s, 0), 0.09, 'IFCMEMBER', tag)
        beam(bld, at(i, s, depth), at(i + 1, s, depth), 0.09, 'IFCMEMBER', tag)
        beam(bld, at(i, s, 0), at(i, s, depth), 0.05, 'IFCMEMBER', tag)
        beam(bld, at(i, s, i % 2 ? depth : 0), at(i + 1, s, i % 2 ? 0 : depth), 0.05, 'IFCMEMBER', tag)
      }
      beam(bld, at(i, -1, 0), at(i, 1, 0), 0.05, 'IFCMEMBER', tag)
      beam(bld, at(i, -1, depth), at(i, 1, depth), 0.05, 'IFCMEMBER', tag)
      beam(bld, at(i, -1, 0), at(i + 1, 1, 0), 0.04, 'IFCMEMBER', tag)
    }
  }

  // ---- insulators -------------------------------------------------------------------------------------------------

  /** Stacked sheds on a core, from base upward; adds to a mesh. */
  function postStack(m, base, h, R = 0.2, color = 'porcelain', dir = Z) {
    const at = (t) => add(base, mul(dir, t))
    const [u, v] = frame(dir)
    const n = 12
    m.tube(color, at(0), at(h), R * 0.42, R * 0.42, n, { capA: false, capB: false })
    for (const t of [0, h - 0.1]) m.tube('metal', at(t), at(t + 0.1), R * 0.7, R * 0.7, n)
    const sheds = Math.max(4, Math.round((h - 0.3) / 0.14))
    for (let i = 0; i < sheds; i++) {
      const z = 0.15 + ((h - 0.3) * i) / sheds
      const ring = (r, t, j) => add(at(t), add(mul(u, r * Math.cos((j * TAU) / n)), mul(v, r * Math.sin((j * TAU) / n))))
      for (let j = 0; j < n; j++) {
        m.quad(color, ring(R * 0.42, z, j + 1), ring(R * 0.42, z, j), ring(R, z + 0.015, j), ring(R, z + 0.015, j + 1))
        m.quad(color, ring(R, z + 0.015, j), ring(R, z + 0.015, j + 1), ring(R * 0.42, z + 0.07, j + 1), ring(R * 0.42, z + 0.07, j))
      }
    }
  }

  /** A string of suspension discs from a toward b, one element per disc, with the fittings at each end. */
  function discString(bld, tag, a, b, discs = 14) {
    const d = unit(sub(b, a))
    const L = length(sub(b, a))
    const step = L / (discs + 2)
    rod(bld, 'IFCCABLECARRIERFITTING', `${tag}-LINK`, a, add(a, mul(d, step)), 0.035, 'steel')
    for (let i = 0; i < discs; i++) {
      element(bld, 'IFCELECTRICAPPLIANCE', `${tag}-DISC`, add(a, mul(d, step * (i + 1))), k('disc', d, step), (m) => {
        m.tube('metal', [0, 0, 0], mul(d, step * 0.4), 0.05, 0.05, 6)
        m.tube('discglass', mul(d, step * 0.4), mul(d, step * 0.62), 0.06, 0.15, 14)
        m.tube('discglass', mul(d, step * 0.62), mul(d, step * 0.72), 0.15, 0.05, 14)
        m.tube('metal', mul(d, step * 0.72), mul(d, step), 0.025, 0.025, 6)
      })
    }
    rod(bld, 'IFCCABLECARRIERFITTING', `${tag}-YOKE`, add(a, mul(d, step * (discs + 1))), b, 0.04, 'steel')
  }

  const ring = (m, c, R, r = 0.025, n = 16) => {
    m.torus('alum', c, X, Y, R, r, n, 4)
    for (let i = 0; i < 3; i++) m.bar('alum', c, add(c, polar(R, i * 120)), r)
  }

  // ---- bay equipment ----------------------------------------------------------------------------------------------

  /** Cable from a device box down its stand, along grade to the bay marshalling box at (mx, my). */
  function toBox(yard, V, from, mx, my, lane) {
    const [x, y, z] = from
    const gz = 0.05 + lane * 0.035
    const bx = x + 0.42
    conduit(yard, V.tag, [[x + 0.22, y, z], [bx, y + 0.42, z - 0.1], [bx, y + 0.42, gz + 0.2], [bx, y + 1.0 + lane * 0.09, gz], [mx - 0.5 - lane * 0.08, y + 1.0 + lane * 0.09, gz], [mx - 0.5 - lane * 0.08, my, gz], [mx, my, 0.45]])
    for (let h = 0.7; h < z - 0.2; h += 0.7)
      element(yard, 'IFCMEMBER', `${V.tag}-CLIP`, [bx, y + 0.42, h], 'clip', (m) => m.box('steel', [-0.04, -0.02, 0], 0.14, 0.09, 0.04))
  }

  function disconnect(yard, V, x, y) {
    const s = V.s
    const hs = V.T - 2.75 * s
    for (const dy of [-1.2 * s, 1.2 * s]) stand(yard, [x, y + dy, 0], hs, 0.5 * s)
    element(yard, 'IFCELECTRICAPPLIANCE', `${V.tag}-DS`, [x, y, hs], k('ds', s), (m) => {
      m.box('galv', [0, 0, 0], 0.3 * s, 3 * s, 0.2 * s)
      for (const dy of [-1.2 * s, 1.2 * s]) {
        m.tube('steel', [0, dy, 0.2 * s], [0, dy, 0.35 * s], 0.18 * s, 0.18 * s, 10)
        m.bolts([0, dy, 0.36 * s], Z, 0.14 * s, 6, 0.016, 0.06)
        postStack(m, [0, dy, 0.35 * s], 2.2 * s, 0.19 * s)
        m.tube('metal', [0, dy, 2.55 * s], [0, dy, 2.75 * s], 0.11 * s, 0.11 * s, 10)
        const out = Math.sign(dy)
        m.box('alum', [0, dy + out * 0.14 * s, 2.7 * s], 0.14 * s, 0.3 * s, 0.1 * s)
        m.tube('alum', [0, dy, 2.75 * s], [0, out * 0.05, 2.75 * s], 0.055 * s, 0.055 * s, 8)
        m.torus('alum', [0, dy, 2.72 * s], X, Y, 0.3 * s, 0.022, 14, 4)
      }
      for (const dx of [-0.06, 0.06]) m.box('copper', [dx * s, 0, 2.69 * s], 0.04 * s, 0.22 * s, 0.12 * s)
      m.bar('steel', [0.2 * s, -1.2 * s, 0.1 * s], [0.2 * s, 1.2 * s, 0.1 * s], 0.05)
    })
    // earthing switch blade on the line side, folded down
    element(yard, 'IFCELECTRICAPPLIANCE', `${V.tag}-ES`, [x - 0.3 * s, y + 1.2 * s, hs], k('es', s), (m) => {
      m.tube('copper', [0, 0, 0.15], [0, -1.6 * s, 0.25], 0.035, 0.035, 8)
      m.box('copper', [0, -1.65 * s, 0.2], 0.14, 0.12, 0.1)
      m.tube('steel', [-0.1, 0, 0.15], [0.25, 0, 0.15], 0.07, 0.07, 8)
    })
    clamp(yard, V.tag, [x, y - 1.35 * s, V.T])
    clamp(yard, V.tag, [x, y + 1.35 * s, V.T])
    groundRiser(yard, x, y - 1.2 * s)
  }

  /** Three phases of a disconnect with their shared motor operator, drive rods and position switch wiring. */
  function disconnectSet(yard, V, bx, y, mx, my, lane) {
    const s = V.s
    const hs = V.T - 2.75 * s
    for (let p = 0; p < 3; p++) disconnect(yard, V, bx + (p - 1) * V.pitch, y)
    const x = bx - V.pitch - 0.75
    element(yard, 'IFCELECTRICDISTRIBUTIONBOARD', `${V.tag}-MOD`, [x, y - 1.2 * s, 0.9], 'motorop', (m) => {
      m.box('equip', [0, 0, 0], 0.55, 0.42, 0.75)
      m.box('dark', [0, -0.22, 0.08], 0.46, 0.02, 0.58)
      m.box('ledg', [-0.1, -0.24, 0.55], 0.05, 0.02, 0.05)
      m.box('ledr', [0.1, -0.24, 0.55], 0.05, 0.02, 0.05)
      m.tube('dark', [0, -0.23, 0.35], [0, -0.3, 0.35], 0.06, 0.06, 8)
      m.tube('motor', [-0.22, 0.1, 0.82], [0.12, 0.1, 0.82], 0.09, 0.09, 10)
      m.tube('steel', [0.18, 0.1, 0.75], [0.18, 0.1, 1.0], 0.07, 0.07, 8)
    })
    conduit(yard, V.tag, [[x, y - 1.2 * s, 0.9], [x, y - 1.2 * s, 0.1], [x, y - 1.2 * s - 0.5, 0.06], [mx - 0.7, y - 1.2 * s - 0.5, 0.06], [mx - 0.7, my, 0.06], [mx, my, 0.45]])
    run(yard, 'IFCMEMBER', `${V.tag}-DRIVE`, [[x + 0.18, y - 1.2 * s + 0.1, 1.9], [x + 0.18, y - 1.2 * s + 0.1, hs + 0.1], [bx - V.pitch, y - 1.2 * s, hs + 0.1]], 0.04, 'steel', { seg: 1.2, elbow: 'IFCMEMBER' })
    run(yard, 'IFCMEMBER', `${V.tag}-LINKAGE`, [[bx - V.pitch, y - 1.2 * s + 0.2, hs + 0.1], [bx + V.pitch, y - 1.2 * s + 0.2, hs + 0.1]], 0.035, 'steel', { seg: 1.5 })
    wire(yard, V.tag, [[x, y - 1.2 * s + 0.2, 1.65], [x, y - 1.2 * s + 0.2, hs], [bx - V.pitch, y - 1.2 * s + 0.1, hs]], 'cyellow', 0.014)
    element(yard, 'IFCELECTRICAPPLIANCE', `${V.tag}-AUXSW`, [bx - V.pitch, y - 1.2 * s - 0.2, hs - 0.02], 'auxsw', (m) => m.box('motor', [0, 0, 0], 0.18, 0.14, 0.14).tube('dark', [0, -0.07, 0.07], [0, -0.14, 0.07], 0.03, 0.03, 6))
  }

  function ctSet(yard, V, bx, y, mx, my, lane) {
    const s = V.s
    const hs = V.T - 3.0 * s
    for (let p = 0; p < 3; p++) {
      const x = bx + (p - 1) * V.pitch
      stand(yard, [x, y, 0], hs, 0.65 * s)
      element(yard, 'IFCELECTRICAPPLIANCE', `${V.tag}-CT`, [x, y, hs], k('ct', s), (m) => {
        m.box('equip', [0, 0, 0], 0.65 * s, 0.65 * s, 0.4 * s)
        m.bolts([0, 0, 0.41 * s], Z, 0.3 * s, 10, 0.016, 0.06)
        postStack(m, [0, 0, 0.4 * s], 2.15 * s, 0.25 * s)
        m.tube('equip', [0, -0.42 * s, 3.0 * s], [0, 0.42 * s, 3.0 * s], 0.34 * s, 0.34 * s, 14)
        m.tube('equip', [0, 0, 2.5 * s], [0, 0, 2.95 * s], 0.2 * s, 0.26 * s, 12)
        for (const d of [-1, 1]) {
          m.tube('alum', [0, d * 0.42 * s, 3.0 * s], [0, d * 0.62 * s, 3.0 * s], 0.05, 0.05, 8)
          m.torus('metal', [0, d * 0.4 * s, 3.0 * s], Z, X, 0.34 * s, 0.022, 14, 4)
        }
        m.tube('glass', [0.34 * s, 0, 3.0 * s], [0.38 * s, 0, 3.0 * s], 0.08, 0.08, 10)
        m.box('dark', [0, -0.34 * s, 0.08 * s], 0.3 * s, 0.03, 0.2 * s)
      })
      junction(yard, [x, y - 0.5 * s, hs - 0.65], X, V.tag)
      wire(yard, V.tag, [[x + 0.1, y - 0.34 * s, hs], [x + 0.1, y - 0.5 * s, hs - 0.25]], 'cred', 0.014)
      groundRiser(yard, x, y)
      toBox(yard, V, [x, y - 0.5 * s, hs - 0.6], mx, my, lane + p)
      for (const d of [-1, 1]) clamp(yard, V.tag, [x, y + d * 0.55 * s, V.T])
    }
  }

  function cvtSet(yard, V, bx, y, mx, my, lane, what = 'CVT') {
    const s = V.s
    const hs = V.T - 3.6 * s
    for (let p = 0; p < 3; p++) {
      const x = bx + (p - 1) * V.pitch
      stand(yard, [x, y, 0], hs, 0.6 * s)
      element(yard, 'IFCELECTRICAPPLIANCE', `${V.tag}-${what}`, [x, y, hs], k('cvt', s), (m) => {
        m.box('equip', [0, 0, 0], 0.7 * s, 0.7 * s, 0.6 * s)
        m.box('dark', [0, -0.36 * s, 0.1 * s], 0.5 * s, 0.03, 0.4 * s)
        m.tube('glass', [0.36 * s, 0, 0.3 * s], [0.39 * s, 0, 0.3 * s], 0.07, 0.07, 10)
        postStack(m, [0, 0, 0.6 * s], 1.4 * s, 0.22 * s)
        postStack(m, [0, 0, 2.0 * s], 1.4 * s, 0.2 * s)
        m.tube('equip', [0, 0, 3.4 * s], [0, 0, 3.6 * s], 0.2 * s, 0.14 * s, 12)
        ring(m, [0, 0, 3.35 * s], 0.42 * s, 0.028)
      })
      wire(yard, V.tag, [[x + 0.15, y - 0.36 * s, hs + 0.1], [x + 0.15, y - 0.5 * s, hs - 0.25]], 'cblue', 0.014)
      junction(yard, [x, y - 0.5 * s, hs - 0.65], X, V.tag)
      groundRiser(yard, x, y)
      toBox(yard, V, [x, y - 0.5 * s, hs - 0.6], mx, my, lane + p)
      clamp(yard, V.tag, [x, y, V.T])
    }
  }

  function arresterSet(yard, V, bx, y, mx, my, lane) {
    const s = V.s
    const hs = V.T - 2.9 * s
    for (let p = 0; p < 3; p++) {
      const x = bx + (p - 1) * V.pitch
      stand(yard, [x, y, 0], hs, 0.5 * s)
      element(yard, 'IFCELECTRICAPPLIANCE', `${V.tag}-LA`, [x, y, hs], k('la', s), (m) => {
        m.tube('metal', [0, 0, 0], [0, 0, 0.12 * s], 0.24 * s, 0.24 * s, 12)
        postStack(m, [0, 0, 0.12 * s], 1.35 * s, 0.2 * s, 'polymer')
        postStack(m, [0, 0, 1.47 * s], 1.35 * s, 0.2 * s, 'polymer')
        m.tube('alum', [0, 0, 2.82 * s], [0, 0, 2.9 * s], 0.1 * s, 0.1 * s, 10)
        ring(m, [0, 0, 2.6 * s], 0.5 * s, 0.03)
      })
      element(yard, 'IFCELECTRICAPPLIANCE', `${V.tag}-SCTR`, [x, y - 0.3 * s, hs - 0.5], 'surgectr', (m) => {
        m.box('equip', [0, 0, 0], 0.2, 0.14, 0.26)
        m.tube('glass', [0, -0.07, 0.15], [0, -0.09, 0.15], 0.06, 0.06, 10)
        m.bar('dark', [0, -0.095, 0.15], [0.03, -0.095, 0.19], 0.008)
      })
      wire(yard, V.tag, [[x, y - 0.22 * s, hs], [x, y - 0.3 * s, hs - 0.24]], 'copper', 0.02)
      wire(yard, V.tag, [[x, y - 0.3 * s, hs - 0.5], [x + 0.2, y + 0.2, 0.7]], 'copper', 0.02)
      groundRiser(yard, x, y)
      toBox(yard, V, [x, y - 0.3 * s, hs - 0.45], mx, my, lane + p)
      clamp(yard, V.tag, [x, y, V.T])
    }
  }

  /** SF6 dead-tank breaker: three poles with bushings and CTs, a mechanism cabinet, gas piping and sensors. */
  function breakerSet(yard, V, bx, y, mx, my, lane) {
    const s = V.s
    const hs = 2.0 * s
    for (let p = 0; p < 3; p++) {
      const x = bx + (p - 1) * V.pitch
      for (const dy of [-0.75 * s, 0.75 * s]) stand(yard, [x, y + dy, 0], hs, 0.45 * s)
      element(yard, 'IFCELECTRICAPPLIANCE', `${V.tag}-BKR`, [x, y, hs], k('bkr', s, V.T), (m) => {
        const zc = 0.55 * s
        const R = 0.52 * s
        m.box('galv', [0, 0, -0.02], 0.5 * s, 2 * s, 0.1)
        m.tube('equip', [0, -1.0 * s, zc], [0, 1.0 * s, zc], R, R, 18)
        for (const d of [-1, 1]) {
          m.tube('equip', [0, d * 1.0 * s, zc], [0, d * 1.15 * s, zc], R, R * 0.6, 18)
          m.tube('metal', [0, d * 0.95 * s, zc], [0, d * 1.02 * s, zc], R * 1.12, R * 1.12, 18)
          m.bolts([0, d * 1.03 * s, zc], Y, R * 1.05, 16, 0.014, 0.05)
          const base = [0, d * 0.7 * s, zc + R * 0.8]
          const tip = [0, d * 1.6 * s, V.T - hs]
          const dir = unit(sub(tip, base))
          const L = length(sub(tip, base))
          m.tube('equip', base, add(base, mul(dir, 0.7 * s)), 0.24 * s, 0.22 * s, 14)
          m.tube('metal', add(base, mul(dir, 0.62 * s)), add(base, mul(dir, 0.72 * s)), 0.29 * s, 0.29 * s, 14)
          postStack(m, add(base, mul(dir, 0.7 * s)), L - 0.85 * s, 0.21 * s, 'porcelain', dir)
          m.tube('alum', add(base, mul(dir, L - 0.15 * s)), tip, 0.06, 0.06, 8)
          const [u, v] = frame(dir)
          m.torus('alum', add(base, mul(dir, L - 0.35 * s)), u, v, 0.34 * s, 0.025, 14, 4)
        }
        m.tube('steel', [0, 0, zc + R], [0, 0, zc + R + 0.12], 0.16 * s, 0.16 * s, 10)
        m.box('metal', [R, 0, zc - 0.1], 0.02, 0.36, 0.22)
      })
      element(yard, 'IFCELECTRICAPPLIANCE', `${V.tag}-SF6DM`, [x + 0.3 * s, y, hs + 0.05], 'sf6gauge', (m) => {
        m.tube('steel', [0, 0, 0], [0.18, 0, 0], 0.03, 0.03, 6)
        m.tube('beige', [0.18, 0, 0], [0.26, 0, 0], 0.1, 0.1, 12)
        m.tube('glass', [0.26, 0, 0], [0.27, 0, 0], 0.085, 0.085, 12)
        m.bar('cred', [0.275, 0, 0], [0.275, 0.05, 0.05], 0.008)
      })
      wire(yard, V.tag, [[x + 0.5 * s, y, hs + 0.05], [x + 0.5 * s, y + 0.3, hs - 0.15], [bx + V.pitch + 0.9 * s, y + 0.3, hs - 0.15]], p === 0 ? 'cred' : p === 1 ? 'cyellow' : 'cblue', 0.014)
      element(yard, 'IFCVALVE', `${V.tag}-SF6VLV`, [x - 0.2, y, hs + 0.02], 'sf6valve', (m) => {
        m.tube('metal', [-0.12, 0, 0], [0.12, 0, 0], 0.05, 0.05, 8)
        m.tube('metal', [0, 0, 0], [0, 0, 0.12], 0.02, 0.02, 6)
        m.torus('firered', [0, 0, 0.13], X, Y, 0.07, 0.01, 10, 4)
      })
      groundRiser(yard, x, y - 0.75 * s)
      for (const d of [-1, 1]) clamp(yard, V.tag, [x, y + d * 1.6 * s, V.T])
    }
    run(yard, 'IFCPIPESEGMENT', `${V.tag}-SF6PIPE`, [[bx - V.pitch - 0.2, y, hs], [bx + V.pitch + 0.9 * s, y, hs]], 0.025, 'copper', { seg: 1.5 })
    const cx = bx + V.pitch + 1.2 * s
    pedestal(yard, [cx, y, 0], 0.9)
    element(yard, 'IFCELECTRICDISTRIBUTIONBOARD', `${V.tag}-BKRMECH`, [cx, y, 0.33], k('mech', s), (m) => {
      for (const d of [-0.25, 0.25]) m.bar('galv', [d, 0, 0], [d, 0, 0.5], 0.08)
      m.box('equip', [0, 0, 0.5], 0.8 * s + 0.2, 0.7, 1.4)
      m.box('dark', [0, -0.36, 0.6], 0.66 * s + 0.15, 0.02, 1.2)
      m.box('glass', [0, -0.375, 1.4], 0.25, 0.01, 0.18)
      m.box('ledr', [-0.14, -0.38, 1.2], 0.06, 0.02, 0.06)
      m.box('ledg', [0.14, -0.38, 1.2], 0.06, 0.02, 0.06)
      for (let i = 0; i < 4; i++) m.box('metal', [0, -0.375, 0.7 + i * 0.06], 0.4, 0.01, 0.025)
      m.tube('rail', [0.2, -0.36, 1.0], [0.2, -0.45, 1.0], 0.04, 0.04, 8)
      m.box('galv', [0, 0, 1.9], 0.9 * s + 0.25, 0.82, 0.05)
    })
    groundRiser(yard, cx, y)
    conduit(yard, V.tag, [[cx, y + 0.2, 0.83], [cx, y + 0.2, 0.12], [cx, y + 1.0, 0.08], [mx, y + 1.0, 0.08], [mx, my, 0.45]], 0.06)
  }

  /** The bay marshalling kiosk and its duct into the branch trench. */
  function marshalling(yard, V, mx, my, tx) {
    pedestal(yard, [mx, my, 0], 0.9)
    element(yard, 'IFCELECTRICDISTRIBUTIONBOARD', `${V.tag}-MK`, [mx, my, 0.33], 'kiosk', (m) => {
      for (const x of [-0.35, 0.35]) m.bar('galv', [x, 0, 0], [x, 0, 0.25], 0.08)
      m.box('equip', [0, 0, 0.25], 0.95, 0.5, 1.15)
      for (const x of [-0.235, 0.235]) {
        m.box('dark', [x, -0.26, 0.32], 0.44, 0.02, 1.0)
        m.box('metal', [x * 0.2, -0.28, 0.85], 0.03, 0.03, 0.18)
      }
      for (let i = 0; i < 10; i++) m.box(i % 2 ? 'beige' : 'dark', [-0.38 + i * 0.085, -0.28, 1.15], 0.06, 0.01, 0.08)
      m.box('galv', [0, 0, 1.4], 1.1, 0.66, 0.05)
      m.box('rail', [0.25, -0.28, 0.45], 0.2, 0.005, 0.14)
    })
    for (const dz of [0, 1, 2]) conduit(yard, V.tag, [[mx + 0.1 * dz - 0.1, my + 0.15, 0.5], [mx + 0.1 * dz - 0.1, my + 0.55, 0.12 + dz * 0.04], [tx, my + 0.55, 0.12 + dz * 0.04]], 0.04)
    groundRiser(yard, mx, my)
  }

  function waveTrap(yard, V, x, y, hang, z) {
    discString(yard, 'LINE', [x, y, hang], [x, y, z + 0.75], 8)
    element(yard, 'IFCELECTRICAPPLIANCE', 'LINE-WTRAP', [x, y, z - 0.75], k('wtrap', V.s), (m) => {
      const R = 0.55 * V.s + 0.1
      for (let i = 0; i < 12; i++) m.torus('alum', [0, 0, 0.12 + i * 0.11], X, Y, R, 0.04, 16, 4)
      for (const t of [0, 1.45]) for (let i = 0; i < 4; i++) m.bar('steel', [0, 0, t], polar(R + 0.05, i * 90 + 45, t), 0.07)
      for (let i = 0; i < 6; i++) m.bar('dark', polar(R + 0.04, i * 60, 0.05), polar(R + 0.04, i * 60, 1.4), 0.04)
      m.tube('porcelain', [0, 0, 0.1], [0, 0, 1.35], 0.1, 0.1, 10)
      m.tube('steel', [0, 0, 1.45], [0, 0, 1.55], 0.1, 0.06, 8)
    })
    clamp(yard, V.tag, [x, y, z - 0.75])
  }

  /** A rigid tubular bus along X on post insulators, three phases. */
  function rigidBus(yard, V, x0, x1) {
    V.busY.forEach((y, p) => {
      for (let x = x0; x < x1 - 0.01; x += 2) {
        rod(yard, 'IFCCABLESEGMENT', `${V.tag}-BUS`, [x, y, V.bus], [Math.min(x + 2, x1), y, V.bus], 0.09 * V.s + 0.02, 'alum', { n: 8 })
      }
      for (let x = x0 + 1 + p * 0.9; x < x1; x += 8) {
        const hs = V.bus - 2.4 * V.s - 0.1
        stand(yard, [x, y, 0], hs, 0.45)
        element(yard, 'IFCELECTRICAPPLIANCE', `${V.tag}-BPI`, [x, y, hs], k('bpi', V.s), (m) => {
          postStack(m, [0, 0, 0], 2.4 * V.s, 0.19 * V.s)
          m.box('alum', [0, 0, 2.4 * V.s - 0.02], 0.34, 0.18, 0.14)
          for (const d of [-0.13, 0.13]) m.tube('bolt', [d, 0, 2.4 * V.s], [d, 0, 2.4 * V.s + 0.18], 0.018, 0.018, 6)
        })
        groundRiser(yard, x, y)
      }
      for (const x of [x0, x1]) element(yard, 'IFCCABLECARRIERFITTING', `${V.tag}-BUSCAP`, [x, y, V.bus], 'buscap', (m) => ring(m, [0, 0, 0], 0.2, 0.03, 12))
    })
  }

  /** An end gantry and the strung transfer bus above the rigid bus. */
  function strainBus(yard, V, x0, x1, z, droppers) {
    const ys = V.busY
    for (const x of [x0, x1]) {
      for (const y of [ys[0] + 3, ys[2] - 3]) tower(yard, x, y, 1.3, 0.8, z + 0.9, 8)
      truss(yard, [x, ys[2] - 3, z + 0.3], [x, ys[0] + 3, z + 0.3], 0.6)
    }
    for (const y of ys) {
      discString(yard, V.tag, [x0, y, z + 0.3], [x0 + 2.4, y, z], 12)
      discString(yard, V.tag, [x1, y, z + 0.3], [x1 - 2.4, y, z], 12)
      sag(yard, V.tag, [x0 + 2.4, y, z], [x1 - 2.4, y, z], 0.8, 48, 0.035, 'conductor', 'STRAIN')
    }
    for (const bx of droppers)
      for (let p = 0; p < 3; p++) {
        const x = bx + (p - 1) * V.pitch + 0.5
        const t = (x - x0 - 2.4) / (x1 - x0 - 4.8)
        sag(yard, V.tag, [x, ys[p], z - 3.2 * t * (1 - t)], [x, ys[p], V.bus], 0, 4, 0.025, 'conductor', 'DROP')
        clamp(yard, V.tag, [x, ys[p], V.bus + 0.1])
      }
  }

  /** Conductor between consecutive terminals of all three phases of a bay. */
  const span = (yard, V, bx, y0, z0, y1, z1, drop = 0.25) => {
    for (let p = 0; p < 3; p++) sag(yard, V.tag, [bx + (p - 1) * V.pitch, y0, z0], [bx + (p - 1) * V.pitch, y1, z1], drop, 5)
  }
  const busTap = (yard, V, bx, y, drop = -0.15) => {
    for (let p = 0; p < 3; p++) {
      const x = bx + (p - 1) * V.pitch
      sag(yard, V.tag, [x, y, V.T], [x, V.busY[p], V.bus], drop, 5)
      clamp(yard, V.tag, [x, V.busY[p], V.bus + 0.08])
    }
  }

  // ---- buildings --------------------------------------------------------------------------------------------------

  const hv = building('230kV Yard', [['Foundations -1m', -1], ['Grade 0m', 0], ['Equipment +3m', 3], ['Bus +7m', 7], ['Overhead +12m', 12]])
  const lv = building('115kV Yard', [['Foundations -1m', -1], ['Grade 0m', 0], ['Equipment +2m', 2], ['Bus +5m', 5], ['Overhead +9m', 9]])
  const tx = building('Transformer Area', [['Foundations -1m', -1], ['Grade 0m', 0], ['Upper +4m', 4]])
  const house = building('Control House', [['Floor 0m', 0], ['Equipment 0.5m', 0.45], ['Ceiling +3m', 3], ['Roof +4.4m', 4.3]])
  const lines230 = building('Transmission Lines', [['Foundations -1m', -1], ['Grade 0m', 0], ['Conductors +9m', 9]])
  const civil = building('Site and Civil', [['Below Grade -1m', -1], ['Grade 0m', 0], ['Masts +8m', 8]])

  emit(`IFCRELAGGREGATES(${guid()},${owner},$,$,${project},(${site}))`)
  emit(`IFCRELAGGREGATES(${guid()},${owner},$,$,${site},${list(buildings.map((b) => b.ref))})`)

  const trenchX = (bx) => bx + 8.5

  // ---- 230 kV yard ------------------------------------------------------------------------------------------------

  function yard230() {
    const V = KV230
    BAYS.forEach((bx) => {
      const mx = bx + 7.2
      // line side: CVT, arrester, line disconnect, CT, breaker, bus disconnect
      marshalling(hv, V, mx, 33.5, trenchX(bx))
      cvtSet(hv, V, bx, 43.5, mx, 33.5, 0)
      arresterSet(hv, V, bx, 40.8, mx, 33.5, 3)
      disconnectSet(hv, V, bx, 36.8, mx, 33.5, 0)
      ctSet(hv, V, bx, 32.6, mx, 33.5, 1)
      breakerSet(hv, V, bx, 28.2, mx, 33.5, 0)
      disconnectSet(hv, V, bx, 22.2, mx, 33.5, 1)
      for (let p = 0; p < 3; p++) waveTrap(hv, V, bx + (p - 1) * V.pitch, 47.2, 15, 9.6)
      span(hv, V, bx, 47.2, 8.85, 43.5, V.T, 0.1)
      span(hv, V, bx, 43.5, V.T, 40.8, V.T)
      span(hv, V, bx, 40.8, V.T, 38.15, V.T, 0.1)
      span(hv, V, bx, 35.45, V.T, 33.15, V.T, 0.15)
      span(hv, V, bx, 32.05, V.T, 29.8, V.T, 0.15)
      span(hv, V, bx, 26.6, V.T, 23.55, V.T)
      busTap(hv, V, bx, 20.85)

      // transformer side: bus disconnect, breaker, CT, arrester
      marshalling(hv, V, mx, 3.0, trenchX(bx))
      disconnectSet(hv, V, bx, 9.6, mx, 3.0, 0)
      breakerSet(hv, V, bx, 5.4, mx, 3.0, 1)
      ctSet(hv, V, bx, 2.0, mx, 3.0, 2)
      arresterSet(hv, V, bx, -0.8, mx, 3.0, 5)
      busTap(hv, V, bx, 10.95)
      span(hv, V, bx, 8.25, V.T, 7.0, V.T, 0.1)
      span(hv, V, bx, 3.8, V.T, 2.55, V.T, 0.1)
      span(hv, V, bx, 1.45, V.T, -0.8, V.T, 0.2)
      for (let p = 0; p < 3; p++) sag(hv, V.tag, [bx + (p - 1) * V.pitch, -0.8, V.T], [bx + (p - 1) * 1.6, -5.9, 7.6], 0.2, 8)
    })
    // line gantry
    for (const x of [-66, -42, -18, 6]) tower(hv, x, 51, 2.4, 1.2, 16, 12)
    for (const [a, b] of [[-66, -42], [-42, -18], [-18, 6]]) truss(hv, [a, 51, 15], [b, 51, 15], 1.0)
    // shield wires along the gantry peaks
    for (const [a, b] of [[-66, -42], [-42, -18], [-18, 6]]) sag(hv, 'LINE', [a, 51, 17.2], [b, 51, 17.2], 0.3, 12, 0.012, 'conductor', 'SHIELD')
    for (const x of [-66, -42, -18, 6]) rod(hv, 'IFCCOLUMN', 'ST-PEAK', [x, 51, 16.3], [x, 51, 17.2], 0.07, 'galv')

    rigidBus(hv, V, -64, 31)
    strainBus(hv, V, -69, 35, 12.6, [...BAYS, CAP_BAY])
    capacitorBank()
  }

  function capacitorBank() {
    const V = KV230
    const bx = CAP_BAY
    const mx = bx + 7.2
    marshalling(hv, V, mx, 33.5, trenchX(bx))
    disconnectSet(hv, V, bx, 22.2, mx, 33.5, 0)
    breakerSet(hv, V, bx, 28.2, mx, 33.5, 1)
    ctSet(hv, V, bx, 32.6, mx, 33.5, 2)
    busTap(hv, V, bx, 20.85)
    span(hv, V, bx, 23.55, V.T, 26.6, V.T)
    span(hv, V, bx, 29.8, V.T, 32.05, V.T, 0.15)
    for (let p = 0; p < 3; p++) {
      const x = bx + (p - 1) * V.pitch
      // series current-limiting reactor, then a tiered capacitor rack
      stand(hv, [x, 36.5, 0], 3.2, 0.8)
      element(hv, 'IFCELECTRICAPPLIANCE', 'HV-REACTOR', [x, 36.5, 3.2], 'reactor', (m) => {
        for (const a of [0, 90, 180, 270]) postStack(m, polar(0.55, a + 45, 0), 0.9, 0.12)
        for (let i = 0; i < 14; i++) m.torus('alum', [0, 0, 1.0 + i * 0.1], X, Y, 0.7, 0.04, 18, 4)
        for (const z of [0.95, 2.4]) for (let i = 0; i < 6; i++) m.bar('alum', [0, 0, z], polar(0.72, i * 60, z), 0.06)
        m.tube('alum', [0, 0, 2.4], [0, 0, 3.0], 0.06, 0.06, 8)
      })
      groundRiser(hv, x, 36.5)
      sag(hv, 'HV', [x, 33.15, V.T], [x, 36.5, 6.2], 0.15, 5)
      for (const dy of [-1.1, 1.1]) for (const dx of [-0.9, 0.9]) {
        pedestal(hv, [x + dx, 41 + dy, 0], 0.6)
        element(hv, 'IFCELECTRICAPPLIANCE', 'HV-CAPPOST', [x + dx, 41 + dy, 0.33], 'cappost', (m) => postStack(m, [0, 0, 0], 2.2, 0.17))
      }
      for (let tier = 0; tier < 4; tier++) {
        const z = 2.55 + tier * 0.95
        for (const dy of [-1.1, 1.1]) beam(hv, [x - 1.0, 41 + dy, z], [x + 1.0, 41 + dy, z], 0.12, 'IFCBEAM', 'ST')
        for (let c = 0; c < 8; c++) {
          element(hv, 'IFCELECTRICAPPLIANCE', 'HV-CAPCAN', [x - 0.82 + c * 0.235, 41, z + 0.06], 'capcan', (m) => {
            m.box('equip', [0, 0, 0], 0.17, 0.85, 0.55)
            for (const d of [-0.22, 0.22]) {
              m.tube('porcelain', [0, d, 0.55], [0, d, 0.72], 0.04, 0.025, 8)
              m.tube('copper', [0, d, 0.72], [0, d, 0.76], 0.012, 0.012, 6)
            }
          })
        }
        wire(hv, 'HV', [[x - 0.82, 40.78, z + 0.82], [x + 0.83, 40.78, z + 0.82]], 'copper', 0.014, 0.47)
        wire(hv, 'HV', [[x - 0.82, 41.22, z + 0.82], [x + 0.83, 41.22, z + 0.82]], 'copper', 0.014, 0.47)
        if (tier < 3) for (const dy of [-1.1, 1.1]) for (const dx of [-0.9, 0.9]) element(hv, 'IFCELECTRICAPPLIANCE', 'HV-CAPINS', [x + dx, 41 + dy, z + 0.12], 'capins', (m) => postStack(m, [0, 0, 0], 0.77, 0.1))
      }
      sag(hv, 'HV', [x, 36.5, 6.2], [x, 40.2, 6.3], 0.15, 5)
    }
    for (const y of [38.6, 43.4]) for (let x = bx - 7; x < bx + 7; x += 2) fencePanel([x, y, 0], [x + 2, y, 0])
    for (const x of [bx - 7, bx + 7]) for (let y = 38.6; y < 43.4; y += 2.4) fencePanel([x, y, 0], [x, y + 2.4, 0])
  }

  // ---- 115 kV yard ------------------------------------------------------------------------------------------------

  function yard115() {
    const V = KV115
    BAYS.forEach((bx) => {
      const mx = bx + 7.2
      // transformer side
      marshalling(lv, V, mx, -18, trenchX(bx))
      arresterSet(lv, V, bx, -13.8, mx, -18, 0)
      ctSet(lv, V, bx, -16.4, mx, -18, 3)
      breakerSet(lv, V, bx, -19.4, mx, -18, 0)
      disconnectSet(lv, V, bx, -23.0, mx, -18, 1)
      for (let p = 0; p < 3; p++) sag(lv, V.tag, [bx + (p - 1) * 1.2, -9.9, 6.2], [bx + (p - 1) * V.pitch, -13.8, V.T], 0.2, 8)
      span(lv, V, bx, -13.8, V.T, -16.04, V.T, 0.1)
      span(lv, V, bx, -16.76, V.T, -18.34, V.T, 0.1)
      span(lv, V, bx, -20.46, V.T, -22.1, V.T, 0.1)
      busTap(lv, V, bx, -23.9)
      // line side
      marshalling(lv, V, mx, -41, trenchX(bx))
      disconnectSet(lv, V, bx, -33, mx, -41, 0)
      breakerSet(lv, V, bx, -37.2, mx, -41, 1)
      ctSet(lv, V, bx, -40.3, mx, -41, 2)
      disconnectSet(lv, V, bx, -43.8, mx, -41, 3)
      cvtSet(lv, V, bx, -46.8, mx, -41, 5)
      arresterSet(lv, V, bx, -49.2, mx, -41, 8)
      busTap(lv, V, bx, -32.1)
      span(lv, V, bx, -33.9, V.T, -36.14, V.T, 0.1)
      span(lv, V, bx, -38.26, V.T, -39.94, V.T, 0.1)
      span(lv, V, bx, -40.66, V.T, -42.9, V.T, 0.15)
      span(lv, V, bx, -44.7, V.T, -46.8, V.T, 0.15)
      span(lv, V, bx, -46.8, V.T, -49.2, V.T, 0.1)
      waveTrap(lv, V, bx - V.pitch, -51.2, 11, 7)
      sag(lv, V.tag, [bx - V.pitch, -51.6, 10.6], [bx - V.pitch, -51.2, 7.8], 0.15, 4)
      for (let p = 0; p < 3; p++) sag(lv, V.tag, [bx + (p - 1) * V.pitch, -49.2, V.T], [bx + (p - 1) * V.pitch, p === 0 ? -51.2 : -51.6, p === 0 ? 6.25 : 10.6], 0.3, 6)
    })
    for (const x of [-64, -42, -18, 6]) tower(lv, x, -54, 1.8, 1.0, 12, 10)
    for (const [a, b] of [[-64, -42], [-42, -18], [-18, 6]]) truss(lv, [a, -54, 11], [b, -54, 11], 0.8)
    for (const [a, b] of [[-64, -42], [-42, -18], [-18, 6]]) sag(lv, 'LINE', [a, -54, 13], [b, -54, 13], 0.25, 12, 0.012, 'conductor', 'SHIELD')
    for (const x of [-64, -42, -18, 6]) rod(lv, 'IFCCOLUMN', 'ST-PEAK', [x, -54, 12.3], [x, -54, 13], 0.06, 'galv')
    rigidBus(lv, V, -60, 4)
  }

  // ---- transmission lines ------------------------------------------------------------------------------------------

  function transmission() {
    for (const [V, y, gy, gz, h, arm, n] of [[KV230, 86, 51, 15, 28, 24, 14], [KV115, -86, -54, 11, 21, 18, 9]]) {
      const dir = Math.sign(y)
      for (const bx of BAYS) {
        tower(lines230, bx, y, 5 * V.s + 1, 1.2, h, 12, 'ST')
        truss(lines230, [bx - 7 * V.s - 0.5, y, arm], [bx + 7 * V.s + 0.5, y, arm], 0.7)
        for (let p = 0; p < 3; p++) {
          const xt = bx + (p - 1) * 5.5 * V.s
          const xg = bx + (p - 1) * V.pitch
          const a = [xt, y - dir * 3, arm - 1.4]
          const b = [xg, gy + dir * 3, gz - 0.9]
          discString(lines230, 'LINE', [xt, y - dir * 0.4, arm], a, n)
          discString(lines230, 'LINE', [xg, gy + dir * 0.5, gz], b, n)
          // twin-bundle conductor with spacers
          for (const off of [-0.2, 0.2]) sag(lines230, 'LINE', add(a, [off, 0, 0]), add(b, [off, 0, 0]), 1.6 * V.s, 24, 0.022, 'conductor', 'ACSR')
          for (let i = 3; i < 24; i += 3) {
            const t = i / 24
            const at = add(add(a, mul(sub(b, a), t)), [0, 0, -4 * 1.6 * V.s * t * (1 - t)])
            element(lines230, 'IFCCABLECARRIERFITTING', 'LINE-SPCR', at, 'spacer', (m) => m.bar('alum', [-0.22, 0, 0], [0.22, 0, 0], 0.06))
          }
          // jumper loop from the strain clamp down into the bay
          if (V === KV230) sag(lines230, 'LINE', b, [xg, 47.2, 10.35], 0.6, 10, 0.03, 'alum', 'JUMPER')
          else sag(lines230, 'LINE', b, [xg, -51.6, 10.6], 0.5, 8, 0.028, 'alum', 'JUMPER')
          // jumper at the remote tower, continuing away from the station
          sag(lines230, 'LINE', a, [xt, y + dir * 16, arm - 2], 0.8, 12, 0.03, 'conductor', 'ACSR')
        }
        for (const x of [bx - 3, bx + 3]) sag(lines230, 'LINE', [x, y, h + 0.6], [x, gy, gz + 2.2], 0.9, 20, 0.012, 'conductor', 'OPGW')
        for (const x of [bx - 3, bx + 3]) rod(lines230, 'IFCMEMBER', 'ST-SHLDARM', [bx, y, h + 0.3], [x, y, h + 0.6], 0.08, 'galv')
      }
    }
  }

  // ---- transformers ------------------------------------------------------------------------------------------------

  /** A motor-operated butterfly valve with position switch; wired to the cooling cabinet by its caller. */
  function motorValve(bld, tag, at, dir = X) {
    element(bld, 'IFCVALVE', `${tag}-MOV`, at, k('mov', dir), (m) => {
      m.tube('metal', mul(dir, -0.12), mul(dir, 0.12), 0.17, 0.17, 12)
      for (const s of [-1, 1]) m.tube('steel', mul(dir, s * 0.12), mul(dir, s * 0.17), 0.22, 0.22, 12).bolts(mul(dir, s * 0.15), dir, 0.19, 8, 0.012, 0.08)
      m.tube('metal', [0, 0, 0.15], [0, 0, 0.36], 0.035, 0.035, 8)
      m.box('motor', [0, 0, 0.36], 0.24, 0.18, 0.18)
      m.tube('motor', [0, 0.09, 0.45], [0, 0.3, 0.45], 0.07, 0.07, 10)
      m.torus('rail', [0, -0.13, 0.45], X, Z, 0.09, 0.012, 12, 4)
      m.box('ledg', [0, 0, 0.55], 0.05, 0.05, 0.03)
    })
  }

  /** A sensor on a short stalk. */
  function sensor(bld, what, at, color = 'beige') {
    element(bld, 'IFCELECTRICAPPLIANCE', what, at, k('sensor', color), (m) => {
      m.tube('metal', [0, 0, -0.12], [0, 0, 0], 0.025, 0.025, 6)
      m.tube(color, [0, 0, 0], [0, 0, 0.14], 0.07, 0.07, 10)
      m.tube('glass', [0, -0.07, 0.07], [0, -0.09, 0.07], 0.045, 0.045, 10)
      m.tube('dark', [0, 0, 0.14], [0, 0, 0.19], 0.025, 0.025, 6)
    })
  }

  function transformer(bx) {
    const y = -8
    const cab = [bx + 6.4, -4.9, 0.55]
    // containment pit: curb, gravel bed, plinth and rails
    for (const [a, b] of [[[bx - 6, -12.2], [bx + 5.4, -12.2]], [[bx - 6, -3.6], [bx + 5.4, -3.6]], [[bx - 6, -12.2], [bx - 6, -3.6]], [[bx + 5.4, -12.2], [bx + 5.4, -3.6]]]) wall(tx, 'SITE-PITCURB', a, b, 0, 0.35, 0.25, 'slab', 3)
    for (let gx = bx - 5.85; gx < bx + 5.2; gx += 1.85)
      for (let gy = -12.05; gy < -3.8; gy += 1.66)
        element(tx, 'IFCSLAB', 'SITE-PITGRAVEL', [gx + 0.92, gy + 0.83, 0], 'pitgravel', (m) => {
          m.box('gravel2', [0, 0, 0], 1.83, 1.64, 0.1)
          for (let q = 0; q < 14; q++) m.box(q % 2 ? 'gravel' : 'concrete', [-0.75 + ((q * 7) % 14) * 0.11, -0.65 + ((q * 5) % 13) * 0.1, 0.1], 0.1, 0.09, 0.05)
        })
    for (const dy of [-1.5, 1.5]) {
      element(tx, 'IFCFOOTING', 'ST-PLINTH', [bx, y + dy, 0], 'plinth', (m) => m.box('concrete', [0, 0, -0.9], 6.4, 0.9, 1.3), { level: -1 })
      element(tx, 'IFCMEMBER', 'ST-RAIL', [bx, y + dy, 0.4], 'xrail', (m) => {
        m.box('steel', [0, 0, 0], 6.2, 0.1, 0.12)
        m.box('steel', [0, 0, 0.12], 6.2, 0.07, 0.05)
      })
      for (const dx of [-1.7, 1.7]) element(tx, 'IFCMEMBER', 'XFMR-WHEEL', [bx + dx, y + dy, 0.75], 'wheel', (m) => {
        m.tube('dark', [0, -0.09, 0], [0, 0.09, 0], 0.18, 0.18, 16)
        m.tube('metal', [0, -0.14, 0], [0, 0.14, 0], 0.06, 0.06, 8)
        for (const s of [-1, 1]) m.box('steel', [0, s * 0.14, -0.05], 0.3, 0.03, 0.25)
      })
    }
    element(tx, 'IFCTRANSFORMER', 'XFMR-PWR', [bx, y, 0.9], 'maintank', (m) => {
      m.box('transformer', [0, 0, 0], 4.6, 4.0, 3.2)
      m.box('transformer', [0, 0, 3.2], 4.9, 4.3, 0.14)
      for (let q = -2; q <= 2; q += 0.8) for (const s of [-1, 1]) m.box('transformer', [q, s * 2.05, 0.1], 0.12, 0.1, 3.0)
      for (const z of [0.1, 3.05]) for (const s of [-1, 1]) m.box('steel', [0, s * 2.07, z], 4.6, 0.12, 0.14)
      for (let q = -2.3; q <= 2.3; q += 0.23) for (const s of [-1, 1]) m.tube('bolt', [q, s * 2.08, 3.34], [q, s * 2.08, 3.39], 0.022, 0.022, 5)
      for (const x of [-2.3, 2.3]) for (const yy of [-1.7, 1.7]) m.torus('steel', [x, yy, 3.0], X, Z, 0.12, 0.035, 10, 4)
      for (const x of [-2.38, 2.38]) m.box('steel', [x, 0, 0.2], 0.16, 0.6, 0.3)
      m.box('beige', [1.0, -2.02, 1.5], 0.7, 0.03, 0.45)
      m.box('metal', [-1.0, -2.02, 1.5], 0.5, 0.02, 0.35)
      // bushing turrets
      for (let p = -1; p <= 1; p++) {
        m.tube('transformer', [p * 1.3, 0.9, 3.3], [p * 1.45, 1.25, 4.0], 0.42, 0.36, 14)
        m.tube('transformer', [p * 1.0, -1.1, 3.3], [p * 1.06, -1.3, 3.85], 0.3, 0.26, 14)
        m.bolts([p * 1.3, 0.9, 3.38], Z, 0.5, 12, 0.02, 0.06)
      }
    })
    for (let p = -1; p <= 1; p++) {
      // HV and LV condenser bushings with corona rings and terminals
      for (const [what, base, tip, R] of [['HVBUSH', [bx + p * 1.45, y + 1.25, 4.9], [bx + p * 1.6, -5.9, 7.6], 0.27], ['LVBUSH', [bx + p * 1.06, y - 1.3, 4.75], [bx + p * 1.2, -9.9, 6.2], 0.21]]) {
        element(tx, 'IFCELECTRICAPPLIANCE', `XFMR-${what}`, base, k('bush', sub(tip, base), R), (m) => {
          const v = sub(tip, base)
          const dir = unit(v)
          const L = length(v)
          m.tube('metal', [0, 0, 0], mul(dir, 0.2), R * 1.2, R * 1.2, 14)
          postStack(m, mul(dir, 0.2), L - 0.5, R, 'porcelain', dir)
          m.tube('equip', mul(dir, L - 0.3), mul(dir, L - 0.08), R * 0.7, R * 0.7, 12)
          m.tube('copper', mul(dir, L - 0.08), v, 0.05, 0.05, 8)
          const [u, w] = frame(dir)
          m.torus('alum', mul(dir, L - 0.45), u, w, R * 1.8, 0.03, 16, 4)
        })
        clamp(tx, 'XFMR', tip)
      }
    }
    // radiator banks: header pipes, fin panels, isolating valves, fans
    for (const s of [-1, 1]) {
      const rx = bx + s * 3.45
      for (const z of [1.35, 3.75]) run(tx, 'IFCPIPESEGMENT', 'XFMR-HDR', [[bx + s * 2.3, y - 1.8, z], [rx, y - 1.8, z], [rx, y + 1.8, z]], 0.13, 'transformer', { seg: 1.2, elbow: 'IFCPIPEFITTING', n: 10 })
      for (let q = 0; q < 12; q++) element(tx, 'IFCELECTRICAPPLIANCE', 'XFMR-RAD', [rx, y - 1.65 + q * 0.3, 1.35], 'radpanel', (m) => {
        m.box('radiator', [0, 0, 0.12], 1.2, 0.07, 2.16)
        for (const x of [-0.4, -0.13, 0.13, 0.4]) m.box('metal', [x, 0, 0.14], 0.05, 0.09, 2.12)
        for (const z of [0, 2.34]) m.tube('transformer', [0, 0, z], [0, 0, z + 0.12], 0.06, 0.06, 8)
      })
      for (let q = 0; q < 3; q++) {
        const at = [bx + s * 4.3, y - 1.25 + q * 1.25, 2.55]
        element(tx, 'IFCFAN', 'XFMR-FAN', at, k('xfan', s), (m) => {
          m.torus('dark', [0, 0, 0], Y, Z, 0.52, 0.05, 18, 4)
          m.tube('motor', [-s * 0.12, 0, 0], [s * 0.12, 0, 0], 0.13, 0.13, 10)
          for (let b = 0; b < 6; b++) m.bar('metal', [0, 0, 0], [s * 0.04, 0.48 * Math.cos((b * TAU) / 6), 0.48 * Math.sin((b * TAU) / 6)], 0.16, 0.02)
          for (let b = 0; b < 8; b++) m.bar('steel', [s * 0.13, 0, 0], [s * 0.13, 0.52 * Math.cos((b * TAU) / 8), 0.52 * Math.sin((b * TAU) / 8)], 0.012)
          m.torus('steel', [s * 0.13, 0, 0], Y, Z, 0.3, 0.008, 14, 4)
          m.box('dark', [-s * 0.12, 0, 0.1], 0.12, 0.1, 0.08)
          m.bar('steel', [-s * 0.1, 0, 0], [-s * 0.5, 0, 0.35], 0.04)
        })
        wire(tx, 'XFMR', [[at[0], at[1], at[2] + 0.18], [at[0], at[1], 4.15 + q * 0.04], [at[0], -5.4 + q * 0.05, 4.15 + q * 0.04], [cab[0], cab[1] - 0.3, 4.15 + q * 0.04], [cab[0] - 0.2 + q * 0.12, cab[1], cab[2] + 1.5]], 'cable', 0.016)
      }
      // oil circulation pump with flow indicator and motorized isolation valves
      const px = bx + s * 3.45
      element(tx, 'IFCPUMP', 'XFMR-OILPMP', [px, y - 2.55, 1.0], 'oilpump', (m) => {
        m.tube('transformer', [0, 0.25, 0.35], [0, -0.05, 0.35], 0.27, 0.27, 16)
        m.bolts([0, -0.06, 0.35], Y, 0.23, 10, 0.012, 0.05)
        m.tube('motor', [0, -0.05, 0.35], [0, -0.55, 0.35], 0.19, 0.19, 14)
        for (let f = 0; f < 6; f++) m.tube('dark', [0, -0.14 - f * 0.06, 0.35], [0, -0.17 - f * 0.06, 0.35], 0.22, 0.22, 12)
        m.box('dark', [0, -0.3, 0.55], 0.16, 0.14, 0.1)
        m.tube('transformer', [0, 0.1, 0.55], [0, 0.1, 0.8], 0.09, 0.09, 10)
      })
      run(tx, 'IFCPIPESEGMENT', 'XFMR-OILPIPE', [[px, y - 2.45, 1.8], [px, y - 1.8, 1.8], [px, y - 1.8, 1.35]], 0.1, 'transformer', { seg: 1, elbow: 'IFCPIPEFITTING', n: 10 })
      run(tx, 'IFCPIPESEGMENT', 'XFMR-OILPIPE', [[px, y - 2.3, 1.35], [bx + s * 2.3, y - 2.3, 1.35], [bx + s * 2.3, y - 1.9, 1.35]], 0.1, 'transformer', { seg: 1, elbow: 'IFCPIPEFITTING', n: 10 })
      motorValve(tx, 'XFMR', [bx + s * 2.85, y - 2.3, 1.35])
      motorValve(tx, 'XFMR', [px, y - 2.0, 1.8], Y)
      sensor(tx, 'XFMR-FLOW', [px, y - 2.2, 2.02])
      sensor(tx, 'XFMR-TEMP', [bx + s * 2.55, y - 1.8, 3.98])
      for (const [n, from, color] of [[0, [px, y - 2.85, 1.65], 'cable'], [1, [bx + s * 2.85, y - 2.3, 1.9], 'cred'], [2, [px, y - 2.0, 2.35], 'cred'], [3, [px, y - 2.2, 2.2], 'cblue'], [4, [bx + s * 2.55, y - 1.8, 4.17], 'cyellow']]) {
        const lane = y - 2.75 - n * 0.06 - (s > 0 ? 0.35 : 0)
        wire(tx, 'XFMR', [from, [from[0], lane, from[2]], [from[0], lane, 0.3 + n * 0.04], [cab[0] - 0.3 + n * 0.12, lane, 0.3 + n * 0.04], [cab[0] - 0.3 + n * 0.12, cab[1], 0.3 + n * 0.04], [cab[0] - 0.3 + n * 0.12, cab[1], cab[2] + 0.05]], color, 0.014)
      }
    }
    // conservator with breather, Buchholz relay and oil level gauge
    element(tx, 'IFCTANK', 'XFMR-CONSV', [bx - 3.0, y, 5.7], 'conservator', (m) => {
      m.tube('transformer', [0, -1.7, 0], [0, 1.7, 0], 0.55, 0.55, 20)
      for (const s of [-1, 1]) {
        m.tube('metal', [0, s * 1.7, 0], [0, s * 1.8, 0], 0.6, 0.6, 20)
        m.bolts([0, s * 1.82, 0], Y, 0.52, 16, 0.014, 0.05)
        m.bar('steel', [0, s * 1.1, -0.5], [1.0, s * 1.1, -1.5], 0.09)
      }
      m.tube('glass', [0, -1.81, 0], [0, -1.84, 0], 0.18, 0.18, 14)
      m.bar('cred', [0, -1.85, 0], [0.1, -1.85, 0.08], 0.015)
    })
    run(tx, 'IFCPIPESEGMENT', 'XFMR-CONSPIPE', [[bx - 3.0, y, 5.18], [bx - 3.0, y, 4.75], [bx - 1.9, y, 4.45], [bx - 1.9, y, 4.15]], 0.07, 'transformer', { seg: 0.8, elbow: 'IFCPIPEFITTING', n: 8 })
    element(tx, 'IFCELECTRICAPPLIANCE', 'XFMR-BUCH', [bx - 2.45, y, 4.6], 'buchholz', (m) => {
      m.box('equip', [0, 0, -0.14], 0.3, 0.24, 0.28)
      m.tube('glass', [0, -0.12, 0], [0, -0.15, 0], 0.07, 0.07, 10)
      m.box('dark', [0, 0, 0.14], 0.14, 0.12, 0.08)
    })
    element(tx, 'IFCTANK', 'XFMR-BREATHER', [bx - 3.0, y + 2.25, 2.0], 'breather', (m) => {
      m.tube('glass', [0, 0, 0], [0, 0, 0.55], 0.13, 0.13, 12)
      m.tube('cblue', [0, 0, 0.04], [0, 0, 0.45], 0.1, 0.1, 10)
      for (const z of [0, 0.55]) m.tube('metal', [0, 0, z - 0.05], [0, 0, z + 0.03], 0.16, 0.16, 12)
    })
    run(tx, 'IFCPIPESEGMENT', 'XFMR-BRPIPE', [[bx - 3.0, y + 1.6, 5.2], [bx - 3.0, y + 2.25, 5.0], [bx - 3.0, y + 2.25, 2.6]], 0.03, 'copper', { seg: 1.2, elbow: 'IFCPIPEFITTING' })
    element(tx, 'IFCVALVE', 'XFMR-PRD', [bx + 1.9, y + 0.1, 4.24], 'prd', (m) => {
      m.tube('metal', [0, 0, 0], [0, 0, 0.18], 0.24, 0.24, 14)
      m.bolts([0, 0, 0.2], Z, 0.19, 8, 0.014, 0.06)
      m.tube('firered', [0, 0, 0.18], [0, 0, 0.34], 0.14, 0.05, 12)
    })
    const sensors = [['BUCH', [bx - 2.45, y, 4.82]], ['PRD', [bx + 1.9, y + 0.1, 4.6]], ['OILLVL', [bx - 3.0, y - 1.85, 5.9]], ['OTI', [bx + 2.0, y - 1.6, 4.4]], ['WTI', [bx + 1.5, y - 1.6, 4.4]], ['CTTERM', [bx - 1.5, y - 1.6, 4.4]]]
    sensors.forEach(([n, at], j) => {
      if (j > 2) sensor(tx, `XFMR-${n}`, at)
      const z = 4.5 + j * 0.05
      wire(tx, 'XFMR', [[at[0], at[1], at[2] + 0.1], [at[0], at[1], z + 1.2], [at[0], -4.5 - j * 0.05, z + 1.2], [cab[0] - 0.35 + j * 0.13, -4.5 - j * 0.05, z + 1.2], [cab[0] - 0.35 + j * 0.13, cab[1], cab[2] + 1.55]], j % 2 ? 'cyellow' : 'cblue', 0.012)
    })
    // tap changer drive, cooling control cabinet
    element(tx, 'IFCELECTRICDISTRIBUTIONBOARD', 'XFMR-OLTC', [bx + 1.2, y - 2.3, 1.6], 'oltc', (m) => {
      m.box('equip', [0, 0, 0], 0.8, 0.45, 1.2)
      m.box('dark', [0, -0.23, 0.1], 0.68, 0.02, 1.0)
      m.box('glass', [0, -0.245, 0.75], 0.24, 0.01, 0.2)
      m.tube('motor', [-0.2, 0, 1.28], [0.2, 0, 1.28], 0.11, 0.11, 12)
      m.tube('steel', [0.3, 0, 1.2], [0.3, 0, 2.6], 0.035, 0.035, 8)
      m.torus('rail', [0, -0.27, 0.45], X, Z, 0.1, 0.014, 14, 4)
    })
    conduit(tx, 'XFMR', [[bx + 1.2, y - 2.3, 1.6], [bx + 1.2, y - 2.3, 0.4], [bx + 1.2, -11.6, 0.4], [cab[0], -11.6, 0.4], [cab[0], cab[1], 0.4], [cab[0], cab[1], cab[2]]], 0.05)
    pedestal(tx, [cab[0], cab[1], 0], 1.0)
    element(tx, 'IFCELECTRICDISTRIBUTIONBOARD', 'XFMR-MCAB', cab, 'xcab', (m) => {
      m.box('equip', [0, 0, 0], 1.2, 0.6, 1.6)
      for (const x of [-0.3, 0.3]) {
        m.box('dark', [x, -0.31, 0.08], 0.55, 0.02, 1.42)
        for (let r = 0; r < 4; r++) for (let c = 0; c < 4; c++) m.box((r + c) % 3 === 0 ? 'ledr' : 'ledg', [x - 0.15 + c * 0.1, -0.33, 1.1 + r * 0.09], 0.04, 0.02, 0.04)
        for (let c = 0; c < 3; c++) m.tube('dark', [x - 0.12 + c * 0.12, -0.32, 0.8], [x - 0.12 + c * 0.12, -0.37, 0.8], 0.035, 0.035, 8)
      }
      m.box('galv', [0, 0, 1.6], 1.36, 0.78, 0.06)
    })
    groundRiser(tx, cab[0], cab[1])
    for (const [dx, dy] of [[-2.6, -2.3], [2.6, 2.3]]) groundRiser(tx, bx + dx, y + dy, 1.2)
    for (const j of [0, 1, 2]) conduit(tx, 'XFMR', [[cab[0] + 0.15 * j - 0.15, cab[1] + 0.2, cab[2]], [cab[0] + 0.15 * j - 0.15, cab[1] + 0.2, 0.2 + j * 0.04], [trenchX(bx), cab[1] + 0.2, 0.2 + j * 0.04]], 0.05)
    deluge(bx)
  }

  /** Water spray ring over a transformer: motorized deluge valve, flow switch, nozzles and detectors, all wired. */
  function deluge(bx) {
    const y = -8
    const riser = [bx - 7.2, -13, 0.5]
    motorValve(tx, 'FIRE', riser)
    sensor(tx, 'FIRE-FLOWSW', [riser[0] + 0.5, -13, 0.72], 'firered')
    run(tx, 'IFCPIPESEGMENT', 'FIRE-RISER', [riser, [bx - 5.6, -13, 0.5], [bx - 5.6, -11.4, 0.5], [bx - 5.6, -11.4, 5.2]], 0.09, 'firered', { seg: 1.5, elbow: 'IFCPIPEFITTING', n: 8 })
    const loop = [[bx - 5.6, -11.4, 5.2], [bx + 4.8, -11.4, 5.2], [bx + 4.8, -4.4, 5.2], [bx - 5.6, -4.4, 5.2], [bx - 5.6, -11.4, 5.2]]
    run(tx, 'IFCPIPESEGMENT', 'FIRE-RING', loop, 0.05, 'firered', { seg: 1.2, elbow: 'IFCPIPEFITTING' })
    for (const x of [bx - 5.6, bx + 4.8]) for (const yy of [-11.4, -4.4]) column(tx, [x, yy, 0], 5.2, 0.12)
    for (let x = bx - 5; x < bx + 4.6; x += 1.2)
      for (const yy of [-11.4, -4.4]) element(tx, 'IFCPIPEFITTING', 'FIRE-NOZZLE', [x, yy, 5.2], k('noz', yy < y), (m) => m.tube('metal', [0, 0, 0], [0, yy < y ? 0.14 : -0.14, -0.1], 0.02, 0.02, 6).tube('metal', [0, yy < y ? 0.14 : -0.14, -0.1], [0, yy < y ? 0.18 : -0.18, -0.13], 0.02, 0.07, 8))
    for (const [x, yy] of [[bx - 2.5, -11.4], [bx + 2.5, -11.4], [bx - 2.5, -4.4], [bx + 2.5, -4.4]]) {
      sensor(tx, 'FIRE-HEATDET', [x, yy, 5.38], 'firered')
      wire(tx, 'FIRE', [[x, yy, 5.55], [trenchX(bx) - 0.6 - (yy < y ? 0.1 : 0), yy, 5.55]], 'cred', 0.012)
    }
    for (const yy of [-11.4, -4.4]) wire(tx, 'FIRE', [[trenchX(bx) - 0.6 - (yy < y ? 0.1 : 0), yy, 5.55], [trenchX(bx) - 0.6, yy, 0.3], [trenchX(bx), yy, 0.3]], 'cred', 0.014)
    wire(tx, 'FIRE', [[riser[0], -13, 1.05], [riser[0], -13.4, 1.05], [riser[0], -13.4, 0.15], [trenchX(bx), -13.4, 0.15]], 'cred', 0.014)
    wire(tx, 'FIRE', [[riser[0] + 0.5, -13, 0.91], [riser[0] + 0.5, -13.5, 0.91], [riser[0] + 0.5, -13.5, 0.1], [trenchX(bx), -13.5, 0.1]], 'cred', 0.012)
  }

  function transformers() {
    BAYS.forEach((bx) => transformer(bx))
    for (const x of [-42, -18]) {
      wall(tx, 'ST-FIREWALL', [x, -14], [x, -1.8], 0, 7, 0.35, 'slab', 3)
      for (let yy = -13.9; yy <= -1.8; yy += 3) column(tx, [x, yy, 0], 7.2, 0.4)
    }
    wall(tx, 'ST-FIREWALL', [11.4, -14], [11.4, -1.8], 0, 7, 0.35, 'slab', 3)

    // fire water tank, electric and diesel fire pumps, and the buried main to the deluge valves
    const fy = 8
    slab(civil, 'FIRE-PAD', 50, 4, 68, 14, 0.2, 0.3, 'concrete')
    element(civil, 'IFCTANK', 'FIRE-TANK', [64, 9, 0.2], 'firetank', (m) => {
      m.revolve('equip', [0, 0, 0], [[3, 0], [3, 5], [2, 5.6], [0.01, 5.9]], 28)
      for (let z = 0; z <= 5; z += 1) m.torus('metal', [0, 0, z], X, Y, 3, 0.05, 28, 4)
      for (let z = 0.2; z < 5.2; z += 0.3) m.bar('rail', [-3.12, -0.25, z], [-3.12, 0.25, z], 0.03)
    })
    for (const [j, x] of [53, 57].entries()) {
      element(civil, 'IFCPUMP', 'FIRE-PMP', [x, fy, 0.2], 'firepump', (m) => {
        m.box('steel', [0, 0, 0], 1.0, 2.2, 0.18)
        m.tube('firered', [0, -0.55, 0.55], [0, -0.2, 0.55], 0.36, 0.36, 18)
        m.tube('metal', [0, -0.2, 0.55], [0, 0.1, 0.55], 0.08, 0.08, 8)
        m.tube('motor', [0, 0.1, 0.55], [0, 0.95, 0.55], 0.3, 0.3, 18)
        for (let f = 0; f < 8; f++) m.tube('dark', [0, 0.2 + f * 0.09, 0.55], [0, 0.23 + f * 0.09, 0.55], 0.34, 0.34, 14)
        m.box('dark', [0, 0.5, 0.85], 0.22, 0.24, 0.14)
        m.bolts([0, -0.58, 0.55], Y, 0.3, 12, 0.014, 0.05)
      })
      motorValve(civil, 'FIRE', [x, fy - 1.3, 0.75], Y)
      sensor(civil, 'FIRE-FLOW', [x, fy - 1.75, 0.95])
      sensor(civil, 'FIRE-PRESS', [x + 0.4, fy - 0.45, 1.1], 'firered')
      run(civil, 'IFCPIPESEGMENT', 'FIRE-DISCH', [[x, fy - 0.4, 0.75], [x, fy - 2.4, 0.75], [45.5, fy - 2.4 - j * 0.3, 0.6]], 0.11, 'firered', { seg: 1.5, elbow: 'IFCPIPEFITTING', n: 8 })
      run(civil, 'IFCPIPESEGMENT', 'FIRE-SUCT', [[x, fy - 0.6, 0.6], [x, fy - 0.9, 1.5 + j * 0.3], [61.2, fy - 0.9 + j * 1.2, 1.5 + j * 0.3], [61.2, 9, 1.0]], 0.12, 'firered', { seg: 1.5, elbow: 'IFCPIPEFITTING', n: 8 })
      for (const [n, from] of [[0, [x, fy + 0.5, 1.2]], [1, [x, fy - 1.3, 1.3]], [2, [x, fy - 1.75, 1.14]], [3, [x + 0.4, fy - 0.45, 1.29]]])
        wire(civil, 'FIRE', [from, [from[0] + 0.45 + n * 0.05, from[1], from[2]], [from[0] + 0.45 + n * 0.05, from[1], 0.3], [from[0] + 0.45 + n * 0.05, 11.4 + n * 0.05, 0.3], [59 + j * 0.7, 11.4 + n * 0.05, 0.3], [59 + j * 0.7, 12, 0.9]], n ? 'cred' : 'cable', 0.016)
      element(civil, 'IFCELECTRICDISTRIBUTIONBOARD', 'FIRE-PCTL', [59 + j * 0.7, 12.2, 0.2], 'firectl', (m) => {
        m.box('firered', [0, 0, 0], 0.62, 0.4, 1.6)
        m.box('dark', [0, -0.21, 0.15], 0.5, 0.02, 1.3)
        m.box('screen', [0, -0.23, 1.15], 0.24, 0.01, 0.16)
        for (let q = 0; q < 4; q++) m.box(q % 2 ? 'ledg' : 'ledr', [-0.12 + q * 0.08, -0.23, 0.95], 0.04, 0.02, 0.04)
      })
      conduit(civil, 'FIRE', [[59 + j * 0.7, 12.2, 0.2], [59 + j * 0.7, 2 - j * 0.3, 0.15], [44.6, 2 - j * 0.3, 0.15]], 0.04)
    }
    run(tx, 'IFCPIPESEGMENT', 'FIRE-MAIN', [[45.5, 5.6, 0.6], [45.5, -13, 0.5], [-61.2, -13, 0.5]], 0.12, 'firered', { seg: 2, elbow: 'IFCPIPEFITTING', n: 8 })
    for (let x = -56; x < 44; x += 12) {
      element(tx, 'IFCPIPEFITTING', 'FIRE-HYD', [x, -13, 0.4], 'hydrant', (m) => m.tube('firered', [0, 0, 0], [0, 0, 0.8], 0.14, 0.14, 10).tube('firered', [-0.26, 0, 0.55], [0.26, 0, 0.55], 0.08, 0.08, 8).tube('metal', [0, 0, 0.8], [0, 0, 0.95], 0.16, 0.05, 10))
    }
  }

  // ---- cable trenches ----------------------------------------------------------------------------------------------

  /** A concrete trough at grade with cable bundles and removable covers, some left off. */
  let coverNo = 0
  function trench(a, b, w = 0.8) {
    const L = length(sub(b, a))
    const d = unit(sub(b, a))
    const parts = Math.ceil(L / 1.5)
    const each = L / parts
    const ref = unit(cross(Z, d))
    for (let j = 0; j < parts; j++) {
      const p = add(a, mul(d, each * j))
      element(civil, 'IFCCABLECARRIERSEGMENT', 'CTRL-TRENCH', p, k('trench', mul(d, each), w), (m) => {
        const e = mul(d, each)
        m.bar('trench', [0, 0, 0.025], add(e, [0, 0, 0.025]), w, 0.05)
        for (const s of [-1, 1]) {
          const o = mul(ref, (s * w) / 2)
          m.bar('trench', add(o, [0, 0, 0.2]), add(add(o, e), [0, 0, 0.2]), 0.08, 0.4)
        }
        const mid = mul(e, 0.5)
        m.bar('steel', add(mid, add(mul(ref, -w / 2 + 0.05), [0, 0, 0.08])), add(mid, add(mul(ref, w / 2 - 0.05), [0, 0, 0.08])), 0.04)
      })
      element(civil, 'IFCCABLESEGMENT', 'CTRL-TRCBL', p, k('trcbl', mul(d, each), w), (m) => {
        const e = mul(d, each)
        const n = Math.round(w / 0.11)
        for (let c = 0; c < n; c++) {
          const o = add(mul(ref, -w / 2 + 0.1 + (c * (w - 0.2)) / Math.max(1, n - 1)), [0, 0, 0.13 + (c % 3) * 0.04])
          m.tube(['cable', 'cable', 'cred', 'cable', 'cblue', 'cyellow', 'cgreen'][c % 7], o, add(o, e), 0.03, 0.03, 4, { capA: false, capB: false })
        }
      })
      if (coverNo++ % 9 > 1)
        element(civil, 'IFCCABLECARRIERFITTING', 'CTRL-TRCOVER', p, k('trcover', mul(d, each), w), (m) => {
          const e = mul(d, each)
          m.bar('concrete', add(mul(d, 0.02), [0, 0, 0.43]), add(mul(d, each - 0.02), [0, 0, 0.43]), w + 0.12, 0.06)
          for (const t of [0.2, 0.8]) m.bar('dark', add(mul(e, t), [0, 0, 0.465]), add(mul(e, t), add(mul(d, 0.12), [0, 0, 0.465])), 0.05, 0.01)
        })
    }
  }

  function trenches() {
    for (const bx of [...BAYS, CAP_BAY]) {
      const x = trenchX(bx)
      trench([x, 24.5, 0], [x, 46, 0])
      if (bx !== CAP_BAY) {
        trench([x, -12.6, 0], [x, 24.5, 0])
        trench([x, -35, 0], [x, -12.6, 0])
        trench([x, -48, 0], [x, -35, 0])
      }
    }
    trench([-45.5, 24.5, 0], [44, 24.5, 0], 1.2)
    trench([-45.5, -35, 0], [44, -35, 0], 1.2)
    trench([44, -35, 0], [44, -12, 0], 1.4)
    trench([44, -12, 0], [44, 24.5, 0], 1.4)
    trench([44, -12, 0], [50, -12, 0], 1.4)
  }

  // ---- control house -----------------------------------------------------------------------------------------------

  /** Meters, digital relays with screens and keys, lamps and test switches on a panel face looking toward -y. */
  function faceplate(m, variant) {
    for (let r = 0; r < 3; r++) {
      const z = 0.75 + r * 0.42
      const dx = (r + variant) % 2 ? 0.0 : 0.02
      m.box('metal', [dx, -0.335, z], 0.62, 0.03, 0.3)
      m.box('screen', [dx - 0.14, -0.355, z + 0.14], 0.22, 0.01, 0.1)
      for (let c = 0; c < 6; c++) m.box(['ledg', 'ledg', 'ledr', 'ledw'][(c + r + variant) % 4], [dx + 0.05 + c * 0.04, -0.355, z + 0.23], 0.022, 0.012, 0.022)
      for (let c = 0; c < 4; c++) for (let q = 0; q < 2; q++) m.box('dark', [dx + 0.07 + c * 0.055, -0.358, z + 0.06 + q * 0.07], 0.035, 0.016, 0.035)
    }
    for (const x of [-0.2, 0.2]) {
      m.tube('dark', [x, -0.32, 2.12], [x, -0.36, 2.12], 0.11, 0.11, 12)
      m.tube('ledw', [x, -0.36, 2.12], [x, -0.365, 2.12], 0.095, 0.095, 12)
      m.bar('cred', [x, -0.372, 2.12], [x + 0.06 * (variant % 2 ? 1 : -1), -0.372, 2.17], 0.008)
    }
    for (let c = 0; c < 9; c++) {
      m.box('beige', [-0.28 + c * 0.07, -0.34, 0.36], 0.05, 0.03, 0.14)
      m.box(c % 3 ? 'dark' : 'cred', [-0.28 + c * 0.07, -0.37, 0.43], 0.02, 0.05, 0.03)
    }
    for (let c = 0; c < 3; c++) {
      m.tube('dark', [-0.2 + c * 0.2, -0.32, 0.6], [-0.2 + c * 0.2, -0.36, 0.6], 0.045, 0.045, 10)
      m.box('rail', [-0.2 + c * 0.2, -0.38, 0.6], 0.02, 0.02, 0.09)
    }
  }

  /** A swing-door relay cabinet with front faceplate, rear terminal blocks, wiring loom and a gland plate. */
  function relayPanel(at, ref, variant, what) {
    element(house, 'IFCELECTRICDISTRIBUTIONBOARD', what, at, k('relaypanel', variant), (m) => {
      m.box('dark', [0, 0, 0], 0.76, 0.62, 0.1)
      for (const x of [-0.37, 0.37]) m.box('beige', [x, 0, 0.1], 0.03, 0.62, 2.2)
      m.box('beige', [0, -0.3, 0.1], 0.72, 0.03, 2.2)
      m.box('beige', [0, 0, 2.3], 0.78, 0.64, 0.05)
      faceplate(m, variant)
      // swung rear door, mounting plate, terminal rails and wiring
      m.box('beige', [-0.4, 0.62, 0.12], 0.03, 0.62, 2.16)
      m.box('metal', [0, -0.27, 0.15], 0.66, 0.01, 2.1)
      for (const x of [-0.24, 0.24]) {
        for (let t = 0; t < 18; t++) m.box(t % 3 ? 'beige' : 'rail', [x, -0.23, 0.35 + t * 0.1], 0.1, 0.07, 0.07)
        for (let w = 0; w < 14; w++) m.tube(['cable', 'cred', 'cblue', 'cyellow'][(w + variant) % 4], [x + 0.05 * Math.sign(-x), -0.19, 0.38 + w * 0.13], [x * 0.2, -0.12, 0.42 + w * 0.13], 0.005, 0.005, 4)
        m.bar('dark', [x * 0.15, -0.14, 0.2], [x * 0.15, -0.14, 2.3], 0.06)
      }
      m.box('metal', [0, 0, 2.36], 0.6, 0.45, 0.02)
    }, { ref })
  }

  function cell(at, what = 'DC-CELL') {
    element(house, 'IFCELECTRICAPPLIANCE', what, at, 'cell', (m) => {
      m.box('battery', [0, 0, 0], 0.16, 0.36, 0.4)
      for (const x of [-0.04, 0.04]) m.box('dark', [x, 0, 0.02], 0.02, 0.32, 0.32)
      m.box('equip', [0, 0, 0.4], 0.17, 0.37, 0.03)
      m.tube('cred', [0, -0.12, 0.43], [0, -0.12, 0.49], 0.022, 0.022, 6)
      m.tube('dark', [0, 0.12, 0.43], [0, 0.12, 0.49], 0.022, 0.022, 6)
      m.tube('rail', [0, 0, 0.43], [0, 0, 0.47], 0.03, 0.03, 8)
    })
  }

  function controlHouse() {
    const { x0, x1, y0, y1, split, floor: z, h } = HOUSE
    for (let x = x0; x < x1 - 0.1; x += 4) for (let y = y0; y < y1 - 0.1; y += 4) slab(house, 'ST-FLOOR', x, y, x + 3.98, y + 3.98, 0.15, 0.4, 'slab')
    // raised floor
    for (let x = x0 + 0.15; x < x1 - 0.2; x += 0.6)
      for (let y = y0 + 0.15; y < y1 - 0.2; y += 0.6) {
        const lift = (Math.round(x * 3) * 7 + Math.round(y * 3) * 5) % 23 === 0
        element(house, 'IFCSLAB', 'ST-RFLOOR', [x + 0.3, y + 0.3, 0.15], k('rtile', lift), (m) => {
          if (!lift) m.box('tile', [0, 0, 0.32], 0.59, 0.59, 0.03)
          for (const sx of [-0.28, 0.28]) for (const sy of [-0.28, 0.28]) m.tube('metal', [sx, sy, 0], [sx, sy, 0.32], 0.015, 0.015, 4)
        }, { level: 0 })
      }
    for (const [p, q] of [[[x0, y0], [x1, y0]], [[x1, y0], [x1, y1]], [[x1, y1], [x0, y1]], [[x0, y1], [x0, y0]]]) wall(house, 'ST-EXTWALL', p, q, 0, h, 0.25, 'brick', 2)
    wall(house, 'ST-INTWALL', [split, y0], [split, y1], z, h - z, 0.15, 'wall', 2)
    for (let x = x0 - 0.3; x < x1; x += 2.6) for (let y = y0 - 0.3; y < y1; y += 3.15)
      element(house, 'IFCROOF', 'ST-ROOF', [x + 1.3, y + 3.15 / 2, h], 'roofpanel', (m) => m.box('roof', [0, 0, 0], 2.59, 3.14, 0.18))
    door(house, [x0 + 8, y0, z])
    door(house, [x1 - 3, y0, z])
    door(house, [split, y0 + 2, z], Y)
    for (const x of [x0 + 3, x0 + 12, x0 + 16]) window(house, [x, y1, 1.6])
    for (const x of [x0 + 3, x0 + 12]) window(house, [x, y0, 1.6])

    // under-floor trays from the yard trench entry to each panel row
    tray(house, [[x0 + 0.2, -12, 0.25], [x0 + 0.8, -12, 0.25], [x0 + 0.8, y1 - 0.8, 0.25]], 0.5, { hang: false, fill: 8 })
    tray(house, [[x0 + 0.8, -12, 0.25], [x0 + 0.8, y0 + 0.8, 0.25]], 0.5, { hang: false, fill: 8 })
    const rows = [y1 - 2.0, y1 - 5.6, y1 - 9.2]
    rows.forEach((ry, i) => {
      tray(house, [[x0 + 0.8, ry, 0.22], [split - 0.4, ry, 0.22]], 0.45, { hang: false, fill: 7 })
      tray(house, [[x0 + 1, ry, 3.4], [split - 0.6, ry, 3.4]], 0.45, { fill: 6 })
      let j = 0
      for (let x = x0 + 2; x < split - 0.9; x += 0.8, j++) {
        const what = ['CTRL-RELAY', 'CTRL-METER', 'CTRL-PROT', 'CTRL-RELAY'][(i + j) % 4]
        relayPanel([x, ry, z], X, (i * 2 + j) % 6, what)
        for (const [n, color] of [[0, 'cable'], [1, 'cblue'], [2, 'cred']]) wire(house, 'CTRL', [[x - 0.15 + n * 0.15, ry + 0.1, z + 2.36], [x - 0.15 + n * 0.15, ry, 3.36]], color, 0.014)
        for (const n of [0, 1]) wire(house, 'CTRL', [[x - 0.1 + n * 0.2, ry, z], [x - 0.1 + n * 0.2, ry, 0.26]], n ? 'cyellow' : 'cable', 0.02)
      }
    })
    tray(house, [[x0 + 1, rows[2], 3.4], [x0 + 1, rows[0], 3.4]], 0.45, { fill: 8 })

    // SCADA/RTU, HMI desk, AC and DC boards, fire and annunciator panels
    const board = (at, what, color, ref = X) =>
      element(house, 'IFCELECTRICDISTRIBUTIONBOARD', what, at, k('board', color), (m) => {
        m.box(color, [0, 0, 0], 0.8, 0.5, 2.1)
        m.box('dark', [0, -0.26, 0.1], 0.72, 0.02, 1.9)
        for (let r = 0; r < 8; r++) for (const x of [-0.17, 0.17]) {
          m.box('metal', [x, -0.28, 0.25 + r * 0.19], 0.26, 0.02, 0.12)
          m.box('dark', [x, -0.3, 0.29 + r * 0.19], 0.05, 0.03, 0.05)
        }
        for (const x of [-0.2, 0, 0.2]) m.tube('ledw', [x, -0.27, 1.9], [x, -0.3, 1.9], 0.05, 0.05, 10)
        m.box('metal', [0, 0, 2.11], 0.7, 0.4, 0.03)
      }, { ref })
    const wallY = y0 + 0.5
    ;[['CTRL-SCADA', 'equip', x0 + 2], ['CTRL-RTU', 'equip', x0 + 2.85], ['CTRL-COMMS', 'equip', x0 + 3.7], ['AC-BOARD', 'beige', x0 + 4.9], ['AC-BOARD', 'beige', x0 + 5.75], ['DC-BOARD', 'panel', x0 + 9.6], ['DC-BOARD', 'panel', x0 + 10.45], ['FIRE-PANEL', 'firered', x0 + 11.3]].forEach(([what, color, x]) => {
      board([x, wallY + 0.1, z], what, color, [-1, 0, 0])
      for (const n of [0, 1, 2]) wire(house, what.split('-')[0], [[x - 0.2 + n * 0.2, wallY + 0.1, z + 2.12], [x - 0.2 + n * 0.2, wallY + 0.1, 3.1 + n * 0.05], [x - 0.2 + n * 0.2, rows[2], 3.36]], ['cable', 'cred', 'cblue'][n], 0.018)
    })
    element(house, 'IFCELECTRICAPPLIANCE', 'CTRL-HMI', [x0 + 7, y0 + 1.5, z], 'hmi', (m) => {
      m.box('beige', [0, 0, 0.72], 1.8, 0.8, 0.05)
      for (const x of [-0.82, 0.82]) m.box('dark', [x, 0, 0], 0.08, 0.7, 0.72)
      for (const x of [-0.55, 0, 0.55]) {
        m.box('dark', [x, -0.2, 0.9], 0.5, 0.05, 0.34)
        m.box('screen', [x, -0.17, 0.92], 0.45, 0.01, 0.29)
        m.box('dark', [x, -0.2, 0.77], 0.08, 0.08, 0.14)
      }
      m.box('dark', [0, 0.15, 0.77], 0.46, 0.17, 0.025)
      m.box('dark', [0, 0.85, 0.42], 0.5, 0.48, 0.08)
      m.box('dark', [0, 1.08, 0.5], 0.5, 0.07, 0.55)
      m.tube('metal', [0, 0.85, 0], [0, 0.85, 0.42], 0.05, 0.05, 8)
    })
    wire(house, 'CTRL', [[x0 + 7, y0 + 1.3, z + 0.7], [x0 + 7, y0 + 1.3, z], [x0 + 2, y0 + 1.3, z - 0.1], [x0 + 2, wallY + 0.1, z]], 'cblue', 0.018)

    // battery room: two strings on two-tier racks, straps, chargers, fans and eyewash
    for (const [str, bx] of [[0, split + 1.6], [1, split + 5.2]]) {
      for (const [t, zz] of [[0, z + 0.25], [1, z + 1.15]]) {
        for (const dy of [-0.22, 0.22]) beam(house, [bx - 1.05, y1 - 7 + dy * 1, zz - 0.04], [bx - 1.05, y1 - 1 + dy, zz - 0.04], 0.08, 'IFCMEMBER', 'ST')
        for (let c = 0; c < 30; c++) {
          const y = y1 - 6.9 + c * 0.2
          element(house, 'IFCELECTRICAPPLIANCE', 'DC-CELL', [bx - 1.05, y, zz], 'cellr', (m) => {
            m.box('battery', [0, 0, 0], 0.4, 0.17, 0.4)
            for (const yy of [-0.04, 0.04]) m.box('dark', [0, yy, 0.02], 0.34, 0.02, 0.32)
            m.box('equip', [0, 0, 0.4], 0.41, 0.18, 0.03)
            m.tube('cred', [-0.13, 0, 0.43], [-0.13, 0, 0.49], 0.022, 0.022, 6)
            m.tube('dark', [0.13, 0, 0.43], [0.13, 0, 0.49], 0.022, 0.022, 6)
            m.tube('rail', [0, 0, 0.43], [0, 0, 0.47], 0.03, 0.03, 8)
          })
          if (c < 29) rod(house, 'IFCCABLESEGMENT', 'DC-STRAP', [bx - 1.05 + (c % 2 ? 0.13 : -0.13), y, zz + 0.49], [bx - 1.05 + (c % 2 ? 0.13 : -0.13), y + 0.2, zz + 0.49], 0.015, 'copper')
        }
        for (const y of [y1 - 7.1, y1 - 4, y1 - 0.9]) for (const dx of [-0.26, 0.26]) column(house, [bx - 1.05 + dx, y, z], t ? 1.15 : 0.3, 0.05)
        wire(house, 'DC', [[bx - 1.05, y1 - 6.9, zz + 0.5], [bx - 0.6, y1 - 7.3, zz + 0.5], [bx - 0.6, y0 + 2.6, zz + 0.5], [bx - 0.6, y0 + 1.2, z + 1.8]], t ? 'cred' : 'cable', 0.03)
      }
      element(house, 'IFCELECTRICDISTRIBUTIONBOARD', 'DC-CHARGER', [bx - 0.6, y0 + 0.9, z], 'charger', (m) => {
        m.box('equip', [0, 0, 0], 0.9, 0.6, 1.8)
        m.box('dark', [0, 0.31, 0.1], 0.8, 0.02, 1.6)
        for (const x of [-0.2, 0.2]) m.tube('ledw', [x, 0.32, 1.5], [x, 0.34, 1.5], 0.09, 0.09, 12)
        for (let q = 0; q < 8; q++) m.box('metal', [0, 0.33, 0.2 + q * 0.07], 0.6, 0.02, 0.025)
        m.box('ledg', [-0.1, 0.33, 1.25], 0.06, 0.02, 0.06)
        m.box('ledr', [0.1, 0.33, 1.25], 0.06, 0.02, 0.06)
      })
      for (const [n, color] of [[0, 'cred'], [1, 'cable']]) wire(house, 'DC', [[bx - 0.8 + n * 0.3, y0 + 0.9, z + 1.82], [bx - 0.8 + n * 0.3, y0 + 0.9, 3.0 + n * 0.1], [x0 + 10, y0 + 0.9, 3.0 + n * 0.1], [x0 + 10, wallY + 0.1, z + 2.1]], color, 0.03)
      element(house, 'IFCFAN', 'AC-EXFAN', [bx, y1 - 0.3, 3.4], 'exfan', (m) => {
        m.box('equip', [0, 0, -0.4], 0.8, 0.2, 0.8)
        m.torus('dark', [0, -0.12, 0], X, Z, 0.3, 0.03, 16, 4)
        for (let b = 0; b < 6; b++) m.bar('dark', [0, -0.12, 0], [0.28 * Math.cos((b * TAU) / 6), -0.12, 0.28 * Math.sin((b * TAU) / 6)], 0.1, 0.02)
        m.tube('motor', [0, -0.18, 0], [0, -0.1, 0], 0.09, 0.09, 10)
      })
      wire(house, 'AC', [[bx, y1 - 0.45, 3.8], [bx, y1 - 0.45, 3.95], [split - 0.2, y1 - 0.45, 3.95], [split - 0.2, rows[0], 3.45]], 'cable', 0.018)
      sensor(house, 'DC-H2DET', [bx - 0.3, y1 - 3, 3.9], 'ledw')
      wire(house, 'DC', [[bx - 0.3, y1 - 3, 4.1], [split - 0.25, y1 - 3, 4.1], [split - 0.25, rows[0], 3.45]], 'cyellow', 0.012)
    }
    element(house, 'IFCSANITARYTERMINAL', 'DC-EYEWASH', [x1 - 0.5, y0 + 4, z], 'eyewash', (m) => {
      m.tube('metal', [0, 0, 0], [0, 0, 1.0], 0.04, 0.04, 8)
      m.tube('ledg', [0, 0, 1.0], [0, 0, 1.1], 0.2, 0.26, 14)
    })

    // ceiling lights with their drop wiring, and switches
    for (let x = x0 + 2; x < x1 - 1; x += 2.6)
      for (let y = y0 + 1.8; y < y1 - 1; y += 3) {
        light(house, [x, y, 3.85])
        wire(house, 'LT', [[x, y, 4.35], [x + 1.3, y, 4.35], [x + 2.6 > x1 - 1 ? x + 1.3 : x + 2.6, y, 4.35]], 'cable', 0.012, 1.3)
      }
    for (const x of [x0 + 8.9, x1 - 2.1]) {
      junction(house, [x, y0 + 0.25, z + 1.0], X, 'LT')
      wire(house, 'LT', [[x, y0 + 0.25, z + 1.4], [x, y0 + 0.25, 4.35]], 'cable', 0.012)
    }
  }

  // ---- station service ---------------------------------------------------------------------------------------------

  function stationService() {
    const at = [49, -24, 0.4]
    slab(civil, 'AC-PAD', 46.5, -26, 51.5, -22, 0.4, 0.6, 'concrete')
    element(tx, 'IFCTRANSFORMER', 'AC-SSXFMR', at, 'ssxfmr', (m) => {
      m.box('transformer', [0, 0, 0], 2.0, 1.4, 1.5)
      m.box('transformer', [0, 0, 1.5], 2.1, 1.5, 0.08)
      for (let q = 0; q < 10; q++) m.box('radiator', [-0.85 + q * 0.19, 0.95, 0.15], 0.05, 0.5, 1.2)
      for (const x of [-0.5, 0, 0.5]) postStack(m, [x, 0.3, 1.58], 0.55, 0.1)
      for (const x of [-0.45, -0.15, 0.15, 0.45]) m.tube('porcelain', [x, -0.4, 1.58], [x, -0.4, 1.82], 0.05, 0.035, 8)
      m.box('dark', [0, -0.72, 0.2], 1.6, 0.03, 1.0)
      m.box('rail', [0.5, -0.74, 0.8], 0.3, 0.01, 0.22)
    })
    for (const [n, color] of [[0, 'cred'], [1, 'cyellow'], [2, 'cblue'], [3, 'cable']])
      wire(tx, 'AC', [[at[0] - 0.45 + n * 0.3, at[1] - 0.4, at[2] + 1.82], [at[0] - 0.45 + n * 0.3, at[1] - 0.9, 2.3], [at[0] - 0.45 + n * 0.3, at[1] - 0.9, 0.5], [54.6 + n * 0.15, at[1] - 0.9, 0.3], [54.6 + n * 0.15, HOUSE.y0, 0.3], [54.6 + n * 0.15, HOUSE.y0 + 0.6, 0.6]], color, 0.035)
    // fused cutouts fed from the 115 kV bus
    for (let p = 0; p < 3; p++) {
      const x = 48.3 + p * 0.7
      stand(civil, [x, -28.5, 0], 3.2, 0.3)
      element(civil, 'IFCELECTRICAPPLIANCE', 'AC-CUTOUT', [x, -28.5, 3.2], 'cutout', (m) => {
        postStack(m, [0, 0, 0], 0.9, 0.11)
        m.tube('cyellow', [0, 0.18, 0.1], [0, 0.3, 0.95], 0.03, 0.03, 8)
        m.bar('metal', [0, 0, 0.9], [0, 0.3, 0.95], 0.04)
        m.bar('metal', [0, 0, 0.12], [0, 0.18, 0.1], 0.04)
      })
      sag(civil, 'AC', [x, -28.2, 4.15], [at[0] - 0.5 + p * 0.5, at[1] + 0.3, at[2] + 2.15], 0.3, 8, 0.02, 'conductor')
      sag(civil, 'AC', [4, KV115.busY[p], KV115.bus], [x, -28.5, 4.15], 0.5, 24, 0.02, 'conductor')
    }
  }

  // ---- grounding ----------------------------------------------------------------------------------------------------

  function grounding() {
    const xs = steps(-74, 70, 4)
    const ys = steps(-58, 54, 4)
    xs.forEach((x, i) =>
      ys.forEach((y, j) => {
        if (i + 1 < xs.length) rod(civil, 'IFCCABLESEGMENT', 'GND-GRID', [x, y, -0.4], [xs[i + 1], y, -0.4], 0.025, 'copper', { level: -1 })
        if (j + 1 < ys.length) rod(civil, 'IFCCABLESEGMENT', 'GND-GRID', [x, y, -0.4], [x, ys[j + 1], -0.4], 0.025, 'copper', { level: -1 })
        if (i % 2 === 0 && j % 2 === 0) element(civil, 'IFCCABLECARRIERFITTING', 'GND-WELD', [x, y, -0.4], 'weld', (m) => m.box('copper', [0, 0, -0.05], 0.14, 0.14, 0.1), { level: -1 })
        if ((i === 0 || j === 0 || i === xs.length - 1 || j === ys.length - 1) && (i + j) % 2 === 0) rod(civil, 'IFCCABLESEGMENT', 'GND-ROD', [x, y, -3.4], [x, y, -0.4], 0.03, 'copper', { level: -1, caps: true })
      }),
    )
  }

  // ---- lighting masts -----------------------------------------------------------------------------------------------

  function masts() {
    const spots = [[-74, 52], [-74, 23], [-74, -8], [-74, -40], [-74, -57], [40, 52], [40, -54], [40, 12], [-42, 10], [16, -57], [72, 30], [72, -40], [20, -20]]
    for (const [x, y] of spots) {
      const h = 20
      pedestal(civil, [x, y, 0], 1.2)
      for (let i = 0; i < 8; i++) rod(civil, 'IFCCOLUMN', 'LT-MAST', [x, y, 0.33 + (i * h) / 8], [x, y, 0.33 + ((i + 1) * h) / 8], 0.24 - i * 0.018, 'galv', { n: 12, caps: true })
      for (const dz of [0, -0.9]) {
        beam(civil, [x - 1.3, y, h + dz], [x + 1.3, y, h + dz], 0.14, 'IFCBEAM', 'LT')
        for (const d of [-1.1, -0.4, 0.4, 1.1]) {
          element(civil, 'IFCLIGHTFIXTURE', 'LT-FLOOD', [x + d, y, h + dz], k('flood', Math.sign(-y || 1)), (m) => {
            const s = Math.sign(-y || 1)
            m.bar('steel', [0, 0, 0], [0, s * 0.18, 0.05], 0.05)
            m.hexa('dark', [[-0.24, s * 0.2 - 0.13, -0.12], [0.24, s * 0.2 - 0.13, -0.12], [0.24, s * 0.2 + 0.13, -0.12], [-0.24, s * 0.2 + 0.13, -0.12]], [[-0.24, s * 0.2 - 0.13, 0.2], [0.24, s * 0.2 - 0.13, 0.2], [0.24, s * 0.2 + 0.13, 0.2], [-0.24, s * 0.2 + 0.13, 0.2]])
            m.box('light', [0, s * 0.34, -0.09], 0.4, 0.02, 0.26)
          })
          wire(civil, 'LT', [[x + d, y - 0.05, h + dz], [x, y - 0.22, h + dz - 0.3]], 'cable', 0.012)
        }
      }
      // lightning rod, down conductor, base switch box and feed to the nearest trench
      rod(civil, 'IFCMEMBER', 'GND-AIRTERM', [x, y, h + 0.33], [x, y, h + 2.8], 0.025, 'copper', { caps: true })
      wire(civil, 'LT', [[x, y - 0.26, h - 1], [x, y - 0.3, 1.5]], 'cable', 0.018)
      junction(civil, [x, y - 0.4, 1.1], X, 'LT')
      const tx0 = x < -46 ? -45.5 : x > 44 ? 44 : x
      const ty = x < -46 ? (y > -10 ? 24.5 : -35) : y > -10 ? 24.5 : -35
      conduit(civil, 'LT', [[x, y - 0.4, 1.1], [x, y - 0.4, 0.05], [x, ty + 0.9, 0.05], [tx0, ty + 0.9, 0.05], [tx0, ty, 0.2]], 0.04, 3)
      groundRiser(civil, x, y)
    }
  }

  // ---- site ---------------------------------------------------------------------------------------------------------

  /** Chain-link panel with posts, mesh, rails and barbed-wire strands. */
  function fencePanel(a, b) {
    const d = sub(b, a)
    const L = length(d)
    const u = unit(d)
    element(civil, 'IFCRAILING', 'SITE-MESH', a, k('mesh', d), (m) => {
      const at = (s, z) => add(mul(u, s), [0, 0, z])
      for (let s = -2.0; s < L; s += 0.22) {
        const s0 = Math.max(0, s)
        const s1 = Math.min(L, s + 2.0)
        if (s1 - s0 < 0.05) continue
        m.bar('galv', at(s0, 0.1 + (s0 - s)), at(s1, 0.1 + (s1 - s)), 0.008)
        m.bar('galv', at(s0, 2.1 - (s0 - s)), at(s1, 2.1 - (s1 - s)), 0.008)
      }
      for (const z of [0.1, 2.1]) m.bar('galv', at(0, z), at(L, z), 0.045)
    })
    element(civil, 'IFCCOLUMN', 'SITE-POST', a, k('post', u), (m) => {
      const n = unit(cross(Z, u))
      m.tube('galv', [0, 0, 0], [0, 0, 2.2], 0.045, 0.045, 8)
      m.bar('galv', [0, 0, 2.2], add(mul(n, 0.3), [0, 0, 2.55]), 0.04)
      m.tube('concrete', [0, 0, -0.5], [0, 0, 0.05], 0.16, 0.16, 8)
    })
    element(civil, 'IFCRAILING', 'SITE-BARB', a, k('barb', d), (m) => {
      const n = unit(cross(Z, u))
      for (let i = 1; i <= 3; i++) {
        const o = add(mul(n, 0.1 * i), [0, 0, 2.2 + 0.115 * i])
        m.bar('steel', o, add(o, d), 0.008)
        for (let s = 0.15; s < L; s += 0.3) m.bar('steel', add(o, add(mul(u, s), [0, 0, -0.035])), add(o, add(mul(u, s + 0.03), [0, 0, 0.035])), 0.006)
      }
    })
  }

  function siteWorks() {
    const { x0, x1, y0, y1 } = SITE
    const inPit = (x, y) => BAYS.some((bx) => x > bx - 6 && x < bx + 5.4 && y > -12.2 && y < -3.6)
    const inHouse = (x, y) => x > HOUSE.x0 - 0.5 && x < HOUSE.x1 + 0.5 && y > HOUSE.y0 - 0.5 && y < HOUSE.y1 + 0.5
    for (let x = x0; x < x1 - 0.1; x += 3)
      for (let y = y0; y < y1 - 0.1; y += 3) {
        const w = Math.min(3, x1 - x)
        const d = Math.min(3, y1 - y)
        if (inHouse(x + w / 2, y + d / 2) || inPit(x + w / 2, y + d / 2)) continue
        const variant = (Math.round((x - x0) / 3) * 5 + Math.round((y - y0) / 3) * 3) % 4
        element(civil, 'IFCSLAB', 'SITE-GRAVEL', [x + w / 2, y + d / 2, -0.08], k('gravel', w, d, variant), (m) => {
          m.box('gravel', [0, 0, 0], w, d, 0.08)
          // loose crushed stone on top of the pad
          for (let q = 0; q < 34; q++) {
            const px = (((q * 37 + variant * 11) % 97) / 97 - 0.5) * (w - 0.2)
            const py = (((q * 61 + variant * 23) % 89) / 89 - 0.5) * (d - 0.2)
            const r = 0.035 + ((q * 7) % 5) * 0.008
            m.hexa(q % 3 ? 'gravel2' : 'concrete', [[px - r, py, 0.08], [px, py - r, 0.08], [px + r, py, 0.08], [px, py + r, 0.08]], [[px - r / 3, py, 0.08 + r], [px, py - r / 3, 0.08 + r], [px + r / 3, py, 0.08 + r], [px, py + r / 3, 0.08 + r]])
          }
        })
      }
    for (let x = 76; x < 96; x += 4) slab(civil, 'SITE-ROAD', x, -48, x + 3.95, -42, 0, 0.2, 'dark')
    for (let y = -42; y < 0; y += 4) slab(civil, 'SITE-ROAD', 72, y, 76, y + 3.95, 0.04, 0.1, 'dark')
    // perimeter fence with a motorized sliding gate on the east side
    const line = (a, b) => {
      const L = length(sub(b, a))
      const n = Math.ceil(L / 2.5)
      for (let i = 0; i < n; i++) fencePanel(add(a, mul(sub(b, a), i / n)), add(a, mul(sub(b, a), (i + 1) / n)))
    }
    line([x0, y0, 0], [x1, y0, 0])
    line([x1, y0, 0], [x1, -48, 0])
    line([x1, -42, 0], [x1, y1, 0])
    line([x1, y1, 0], [x0, y1, 0])
    line([x0, y1, 0], [x0, y0, 0])
    element(civil, 'IFCDOOR', 'SITE-GATE', [x1, -45, 0.15], 'gate', (m) => {
      for (const z of [0, 1.0, 2.0]) m.bar('rail', [0, -3, z], [0, 3, z], 0.08)
      for (let y = -3; y <= 3.01; y += 0.2) m.bar('galv', [0, y, 0], [0, y, 2.0], 0.025)
      for (const y of [-2.4, 2.4]) m.tube('dark', [-0.05, y, -0.07], [0.05, y, -0.07], 0.08, 0.08, 10)
      m.box('rail', [0.06, 0, 1.3], 0.02, 0.8, 0.4)
    })
    element(civil, 'IFCELECTRICAPPLIANCE', 'SITE-GATEOP', [x1 - 0.7, -41.6, 0], 'gateop', (m) => {
      m.box('equip', [0, 0, 0], 0.5, 0.7, 0.8)
      m.tube('motor', [0, 0.1, 0.95], [0, -0.3, 0.95], 0.14, 0.14, 12)
      m.tube('dark', [0.3, -0.2, 0.5], [0.45, -0.2, 0.5], 0.12, 0.12, 12)
      m.box('ledr', [-0.26, 0, 0.6], 0.02, 0.08, 0.08)
    })
    for (const x of [x1 + 1, x1 - 1.6]) {
      element(civil, 'IFCELECTRICAPPLIANCE', 'SITE-CARDRDR', [x, -49, 0], 'reader', (m) => m.tube('steel', [0, 0, 0], [0, 0, 1.1], 0.05, 0.05, 8).box('dark', [0, 0, 1.1], 0.16, 0.12, 0.26).box('ledg', [0, -0.07, 1.28], 0.05, 0.02, 0.04))
      wire(civil, 'CTRL', [[x, -49, 0.4], [x1 - 0.7, -49, 0.05], [x1 - 0.7, -41.6, 0.1]], 'cblue', 0.014)
    }
    conduit(civil, 'CTRL', [[x1 - 0.7, -41.6, 0.1], [x1 - 2, -41.6, 0.08], [x1 - 2, -20, 0.08], [HOUSE.x1, -16, 0.2]], 0.05)
    // warning signs and security cameras around the fence
    for (let x = x0 + 8; x < x1 - 4; x += 16)
      for (const y of [y0 - 0.06, y1 + 0.06])
        element(civil, 'IFCELECTRICAPPLIANCE', 'SITE-SIGN', [x, y, 1.2], 'sign', (m) => m.box('cyellow', [0, 0, 0], 0.7, 0.03, 0.5).box('dark', [0, 0, 0.22], 0.5, 0.04, 0.07).box('firered', [0, 0, 0.36], 0.6, 0.04, 0.09))
    for (const [x, y] of [[x0 + 1, y0 + 1], [x0 + 1, y1 - 1], [x1 - 1, y0 + 1], [x1 - 1, y1 - 1], [x1 - 1, -38]]) {
      column(civil, [x, y, 0], 5, 0.14, 'SITE')
      element(civil, 'IFCELECTRICAPPLIANCE', 'SITE-CCTV', [x, y, 5], 'cctv', (m) => m.box('equip', [0, 0, 0], 0.22, 0.4, 0.18).tube('dark', [0, -0.2, 0.09], [0, -0.3, 0.09], 0.07, 0.07, 10).tube('ledr', [0.07, -0.21, 0.14], [0.07, -0.22, 0.14], 0.012, 0.012, 6))
      wire(civil, 'CTRL', [[x, y, 5], [x, y, 0.1], [x + (x < 0 ? 1.5 : -1.5), y, 0.05]], 'cblue', 0.014)
    }
  }

  siteWorks()
  grounding()
  yard230()
  yard115()
  transmission()
  transformers()
  trenches()
  controlHouse()
  stationService()
  masts()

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
