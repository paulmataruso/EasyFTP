// SPDX-License-Identifier: AGPL-3.0-only

import * as THREE from 'three'
import { OrbitControls } from 'three/examples/jsm/controls/OrbitControls.js'

export interface SceneHandle {
  setObject(object: THREE.Object3D): void
  fit(): void
  /** Scale the camera distance: below 1 moves closer. */
  zoom(factor: number): void
  dispose(): void
}

function disposeObject(object: THREE.Object3D) {
  object.traverse((o) => {
    const mesh = o as THREE.Mesh
    mesh.geometry?.dispose()
    const materials = Array.isArray(mesh.material) ? mesh.material : mesh.material ? [mesh.material] : []
    for (const m of materials) m.dispose()
  })
}

/** How far a perspective camera must be for a sphere of radius `r` to fit its view. */
export function fitDistance(camera: THREE.PerspectiveCamera, r: number) {
  // The narrower of the two view angles decides, so portrait windows still show the whole model.
  const vertical = THREE.MathUtils.degToRad(camera.fov) / 2
  const half = Math.min(vertical, Math.atan(Math.tan(vertical) * camera.aspect))
  return (r / Math.sin(half)) * 1.1
}

/**
 * The scene shared by the mesh and BIM viewers. The canvas is transparent, so the background comes from CSS and
 * follows the theme. It renders only when something changes (no animation loop).
 */
export function createScene(container: HTMLElement): SceneHandle {
  // powerPreference asks the OS to drive this with the discrete GPU on dual-GPU laptops.
  const renderer = new THREE.WebGLRenderer({ antialias: true, alpha: true, powerPreference: 'high-performance' })
  renderer.setPixelRatio(Math.min(window.devicePixelRatio, 2))
  renderer.domElement.className = 'cad__canvas'
  container.appendChild(renderer.domElement)

  const scene = new THREE.Scene()
  const camera = new THREE.PerspectiveCamera(45, 1, 0.1, 1000)
  const light = new THREE.DirectionalLight(0xffffff, 1.6)
  light.position.set(1, 1, 2)
  camera.add(light)
  scene.add(camera, new THREE.HemisphereLight(0xffffff, 0x555566, 1.6))

  const controls = new OrbitControls(camera, renderer.domElement)
  const render = () => renderer.render(scene, camera)
  controls.addEventListener('change', render)
  // Arrow keys pan while the viewer has focus.
  controls.listenToKeyEvents(container)

  let content: THREE.Object3D | null = null
  let helpers: THREE.Object3D | null = null

  const fit = () => {
    if (!content) return
    const box = new THREE.Box3().setFromObject(content)
    if (box.isEmpty()) return
    const { center, radius } = box.getBoundingSphere(new THREE.Sphere())
    const r = radius || 1
    const distance = fitDistance(camera, r)
    camera.near = distance / 1000
    camera.far = distance * 100
    camera.position.copy(center).addScaledVector(new THREE.Vector3(1, 0.8, 1).normalize(), distance)
    camera.updateProjectionMatrix()
    controls.target.copy(center)
    controls.update()
    render()
  }

  const resize = () => {
    const { clientWidth: w, clientHeight: h } = container
    if (!w || !h) return
    renderer.setSize(w, h, false)
    camera.aspect = w / h
    camera.updateProjectionMatrix()
    render()
  }
  const observer = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(resize)
  observer?.observe(container)
  resize()

  const clear = () => {
    for (const o of [content, helpers]) {
      if (!o) continue
      scene.remove(o)
      disposeObject(o)
    }
    content = helpers = null
  }

  return {
    setObject(object) {
      clear()
      content = object
      const box = new THREE.Box3().setFromObject(object)
      const size = box.getSize(new THREE.Vector3())
      const center = box.getCenter(new THREE.Vector3())
      const span = Math.max(size.x, size.y, size.z) || 1
      const grid = new THREE.GridHelper(span * 2, 20, 0x808890, 0x808890)
      grid.material.transparent = true
      grid.material.opacity = 0.3
      grid.position.set(center.x, box.min.y, center.z)
      const axes = new THREE.AxesHelper(span * 0.25)
      axes.position.set(center.x - span, box.min.y, center.z - span)
      helpers = new THREE.Group().add(grid, axes)
      scene.add(content, helpers)
      fit()
    },
    fit,
    zoom(factor) {
      camera.position.sub(controls.target).multiplyScalar(factor).add(controls.target)
      controls.update()
      render()
    },
    dispose() {
      observer?.disconnect()
      controls.dispose()
      clear()
      renderer.dispose()
      renderer.forceContextLoss()
      renderer.domElement.remove()
    },
  }
}
