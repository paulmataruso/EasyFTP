// SPDX-License-Identifier: AGPL-3.0-only

// Renderer, cameras and pointer input for the BIM viewer. Draws only when something changes.
import * as THREE from 'three'
import { OrbitControls } from 'three/examples/jsm/controls/OrbitControls.js'
import { bindFlyKeys, FlyControls, SPRINT } from './flyControls'
import { IfcContent, sectionPlane, type SectionAxis } from './ifcContent'
import type { IfcModelData } from './mergeIfc'
import { fitDistance } from './scene'
import type { Visibility } from './visibility'

export type CameraMode = 'orbit' | 'fly'
export type StandardView = 'iso' | 'top' | 'front' | 'side'
export interface Section {
  axis: SectionAxis
  at: number
  flip: boolean
}

export interface ViewerEvents {
  /** A click on an element, or on empty space (null). `additive` when Shift or Ctrl was held. */
  onPick(id: number | null, additive: boolean): void
  onContextMenu(id: number | null, x: number, y: number): void
  onLock(locked: boolean): void
  /** The viewer switched camera mode itself (e.g. a click dropped into mouse-look). */
  onMode?(mode: CameraMode): void
}

export interface IfcViewerHandle {
  content: IfcContent
  setVisibility(v: Visibility): void
  setSelection(ids: readonly number[]): void
  setXray(on: boolean): void
  setSection(section: Section | null): void
  setMode(mode: CameraMode): void
  /** Captures or releases the mouse for looking around. */
  toggleMouseLook(): void
  view(name: StandardView): void
  /** Frames the whole model from the isometric direction. */
  fit(): void
  lookAt(ids: readonly number[]): void
  zoom(factor: number): void
  dispose(): void
}

const DIRECTIONS: Record<StandardView, [number, number, number]> = {
  iso: [1, 0.8, 1],
  // Not quite vertical, so "up" stays defined and north stays at the top.
  top: [0, 1, 0.0001],
  front: [0, 0, 1],
  side: [1, 0, 0],
}

/** Pointer travel, in pixels, above which a press is a drag rather than a click. */
const CLICK_SLOP = 4

export function createIfcViewer(container: HTMLElement, data: IfcModelData, events: ViewerEvents): IfcViewerHandle {
  // powerPreference asks the OS to drive this with the discrete GPU on dual-GPU laptops.
  const renderer = new THREE.WebGLRenderer({ antialias: true, alpha: true, powerPreference: 'high-performance' })
  renderer.setPixelRatio(Math.min(window.devicePixelRatio, 2))
  renderer.localClippingEnabled = true
  const canvas = renderer.domElement
  canvas.className = 'cad__canvas'
  container.appendChild(canvas)

  const accent = getComputedStyle(document.documentElement).getPropertyValue('--brand-bg').trim()
  const content = new IfcContent(data, new THREE.Color(accent || '#2563eb'))
  const size = content.box.getSize(new THREE.Vector3())
  const center = content.box.getCenter(new THREE.Vector3())
  const span = Math.max(size.x, size.y, size.z) || 1

  const scene = new THREE.Scene()
  const camera = new THREE.PerspectiveCamera(50, 1, span / 2000, span * 50)
  const light = new THREE.DirectionalLight(0xffffff, 1.6)
  light.position.set(1, 1, 2)
  camera.add(light)
  const grid = new THREE.GridHelper(span * 2, 20, 0x808890, 0x808890)
  grid.material.transparent = true
  grid.material.opacity = 0.3
  grid.position.set(center.x, content.box.min.y - span / 1000, center.z)
  scene.add(camera, new THREE.HemisphereLight(0xffffff, 0x555566, 1.6), grid, content.root, content.overlay)

  let frame = 0
  let last = 0
  let mode: CameraMode = 'orbit'
  let disposed = false

  const controls = new OrbitControls(camera, canvas)
  controls.maxDistance = span * 20
  controls.listenToKeyEvents(container)
  // A brisk default pace, whatever the size of the model; Shift triples it again.
  // Default walking pace now matches what Shift used to give (×SPRINT); Shift still boosts beyond it.
  const fly = new FlyControls(camera, THREE.MathUtils.clamp(span / 25, 4, 15) * SPRINT)

  // Hover is resolved on its own timer, not once per pointer event, and redraws only when it changes.
  let hover: { x: number; y: number } | null = null
  let hovered: number | null = null
  let hoverTimer: ReturnType<typeof setTimeout> | undefined
  let hoverWait = 0

  const tick = (time: number) => {
    frame = 0
    if (mode === 'fly' && fly.active) {
      fly.update(last ? Math.min((time - last) / 1000, 0.25) : 1 / 60)
      last = fly.active ? time : 0
    } else last = 0
    renderer.render(scene, camera)
    if (mode === 'fly' && fly.active) request()
  }
  const request = () => {
    if (!frame && !disposed) frame = requestAnimationFrame(tick)
  }
  controls.addEventListener('change', request)

  const raycaster = new THREE.Raycaster()
  const locked = () => document.pointerLockElement === canvas
  /** Picks under the pointer, or under the crosshair while the pointer is captured. */
  const pickAt = (x: number, y: number) => {
    const r = canvas.getBoundingClientRect()
    const ndc = locked() ? new THREE.Vector2() : new THREE.Vector2(((x - r.left) / (r.width || 1)) * 2 - 1, -((y - r.top) / (r.height || 1)) * 2 + 1)
    camera.updateMatrixWorld()
    raycaster.setFromCamera(ndc, camera)
    return content.pick(raycaster.ray)
  }

  const setHover = (id: number | null) => {
    if (id === hovered) return
    hovered = id
    content.highlight('hover', id === null ? [] : [id])
    canvas.style.cursor = id === null ? '' : 'pointer'
    request()
  }
  const resolveHover = () => {
    hoverTimer = undefined
    const at = hover
    hover = null
    // Never while walking.
    if (!at || disposed || (mode === 'fly' && fly.active)) return
    const before = performance.now()
    setHover(pickAt(at.x, at.y)?.id ?? null)
    // The longer a pick takes on this model, the less often it runs.
    hoverWait = Math.min(250, (performance.now() - before) * 4)
  }
  const queueHover = (x: number, y: number) => {
    hover = { x, y }
    hoverTimer ??= setTimeout(resolveHover, Math.max(16, hoverWait))
  }

  const capture = () => {
    // Rejects when asked again too soon after release; dragging still looks around.
    void Promise.resolve(canvas.requestPointerLock?.()).catch(() => {})
  }

  const applyMode = (next: CameraMode) => {
    if (next === mode) return
    mode = next
    fly.clear()
    if (next === 'fly') {
      controls.enabled = false
      fly.sync()
    } else {
      if (locked()) document.exitPointerLock()
      // Orbit about a point ahead of where the walk ended, so the view does not jump.
      const reach = Math.min(Math.max(camera.position.distanceTo(center), span / 20), span / 4)
      controls.target.set(0, 0, -1).applyQuaternion(camera.quaternion).multiplyScalar(reach).add(camera.position)
      controls.enabled = true
      controls.update()
    }
    request()
    events.onMode?.(next)
  }

  let press: { x: number; y: number; button: number; moved: boolean } | null = null
  const onPointerDown = (e: PointerEvent) => {
    press = { x: e.clientX, y: e.clientY, button: e.button, moved: false }
    container.focus({ preventScroll: true })
    if (mode === 'fly' && !locked()) canvas.setPointerCapture?.(e.pointerId)
  }
  const onPointerMove = (e: PointerEvent) => {
    if (press && Math.hypot(e.clientX - press.x, e.clientY - press.y) > CLICK_SLOP) press.moved = true
    if (mode === 'fly' && (locked() || press)) {
      // Captured pointer, or dragging where capture is unavailable: look around.
      fly.mouse(e.movementX, e.movementY)
      if (locked()) queueHover(0, 0)
      request()
    } else if (!press) queueHover(e.clientX, e.clientY)
  }
  const onPointerUp = (e: PointerEvent) => {
    const was = press
    press = null
    if (!was || was.button !== e.button || (!locked() && was.moved)) return
    if (e.button === 2) {
      if (!locked()) events.onContextMenu(pickAt(e.clientX, e.clientY)?.id ?? null, e.clientX, e.clientY)
    } else if (e.button === 0) {
      const additive = e.shiftKey || e.ctrlKey || e.metaKey
      events.onPick(pickAt(e.clientX, e.clientY)?.id ?? null, additive)
      // A plain click drops straight into mouse-look (the crosshair); additive clicks keep building a
      // selection in orbit without capturing the pointer.
      if (!additive) {
        if (mode === 'orbit') applyMode('fly')
        capture()
      }
    }
  }
  const onPointerLeave = () => {
    hover = null
    setHover(null)
  }
  const onDoubleClick = (e: MouseEvent) => {
    const hit = mode === 'orbit' ? pickAt(e.clientX, e.clientY) : null
    if (hit) lookAt([hit.id])
  }
  // As in Hammer, the wheel walks forward and back while flying.
  const onWheel = (e: WheelEvent) => {
    if (mode !== 'fly') return
    e.preventDefault()
    fly.step((-Math.sign(e.deltaY) * fly.speed) / 4)
    request()
  }
  const noMenu = (e: Event) => e.preventDefault()
  // Ctrl+W (down while walking forward) closes a browser tab and cannot be cancelled, only confirmed.
  const confirmLeave = (e: BeforeUnloadEvent) => e.preventDefault()
  const onLockChange = () => {
    const is = locked()
    if (is) window.addEventListener('beforeunload', confirmLeave)
    else {
      window.removeEventListener('beforeunload', confirmLeave)
      fly.clear()
    }
    events.onLock(is)
  }
  canvas.addEventListener('pointerdown', onPointerDown)
  canvas.addEventListener('pointermove', onPointerMove)
  canvas.addEventListener('pointerup', onPointerUp)
  canvas.addEventListener('pointerleave', onPointerLeave)
  canvas.addEventListener('dblclick', onDoubleClick)
  canvas.addEventListener('wheel', onWheel, { passive: false })
  canvas.addEventListener('contextmenu', noMenu)
  document.addEventListener('pointerlockchange', onLockChange)
  const unbindKeys = bindFlyKeys(fly, container.closest<HTMLElement>('.cad') ?? container, () => mode === 'fly', request)

  /** Puts the camera at a distance that frames the box, looking from `direction`. */
  const frameBox = (box: THREE.Box3, direction: THREE.Vector3) => {
    if (box.isEmpty()) return
    const sphere = box.getBoundingSphere(new THREE.Sphere())
    const distance = fitDistance(camera, Math.max(sphere.radius, span / 100))
    camera.position.copy(sphere.center).addScaledVector(direction.normalize(), distance)
    camera.lookAt(sphere.center)
    controls.target.copy(sphere.center)
    if (mode === 'fly') fly.sync()
    else controls.update()
    request()
  }
  const view = (name: StandardView) => frameBox(content.box, new THREE.Vector3(...DIRECTIONS[name]))
  function lookAt(ids: readonly number[]) {
    frameBox(content.boxOf(ids), new THREE.Vector3(0, 0, 1).applyQuaternion(camera.quaternion))
  }

  const resize = () => {
    const { clientWidth: w, clientHeight: h } = container
    if (!w || !h) return
    renderer.setSize(w, h, false)
    camera.aspect = w / h
    camera.updateProjectionMatrix()
    request()
  }
  const observer = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(resize)
  observer?.observe(container)
  resize()
  view('iso')

  return {
    content,
    setVisibility(v) {
      content.setVisibility(v)
      if (hovered !== null && !content.isVisible(hovered)) setHover(null)
      request()
    },
    setSelection(ids) {
      content.highlight('select', ids)
      request()
    },
    setXray(on) {
      content.setXray(on)
      request()
    },
    setSection(section) {
      content.setSection(section && sectionPlane(content.box, section.axis, section.at, section.flip))
      request()
    },
    setMode: applyMode,
    toggleMouseLook() {
      if (locked()) document.exitPointerLock()
      else capture()
    },
    view,
    fit: () => view('iso'),
    lookAt,
    zoom(factor) {
      if (mode !== 'orbit') return
      camera.position.sub(controls.target).multiplyScalar(factor).add(controls.target)
      controls.update()
      request()
    },
    dispose() {
      disposed = true
      cancelAnimationFrame(frame)
      clearTimeout(hoverTimer)
      observer?.disconnect()
      unbindKeys()
      document.removeEventListener('pointerlockchange', onLockChange)
      window.removeEventListener('beforeunload', confirmLeave)
      if (locked()) document.exitPointerLock()
      canvas.removeEventListener('pointerdown', onPointerDown)
      canvas.removeEventListener('pointermove', onPointerMove)
      canvas.removeEventListener('pointerup', onPointerUp)
      canvas.removeEventListener('pointerleave', onPointerLeave)
      canvas.removeEventListener('dblclick', onDoubleClick)
      canvas.removeEventListener('wheel', onWheel)
      canvas.removeEventListener('contextmenu', noMenu)
      controls.dispose()
      content.dispose()
      grid.geometry.dispose()
      grid.material.dispose()
      renderer.dispose()
      renderer.forceContextLoss()
      canvas.remove()
    },
  }
}
