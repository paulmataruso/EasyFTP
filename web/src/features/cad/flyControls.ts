// SPDX-License-Identifier: AGPL-3.0-only

// First-person camera in the manner of Half-Life's noclip and the Hammer editor's 3D view:
// WASD follows the view, the mouse turns the camera where it stands.
import * as THREE from 'three'

const MAX_PITCH = THREE.MathUtils.degToRad(89)
/** Radians per second for the arrow keys. */
const TURN_SPEED = 1.8
export const SPRINT = 3
const MOUSE_SPEED = 0.0025
/** A larger jump in one event is the browser re-centring the captured pointer, not the hand. */
const MOUSE_SPIKE = 300
/** How quickly the camera reaches its speed, and stops: per second. */
const ACCELERATION = 14

const MOVES: Record<string, [forward: number, right: number, up: number]> = {
  KeyW: [1, 0, 0],
  KeyS: [-1, 0, 0],
  KeyD: [0, 1, 0],
  KeyA: [0, -1, 0],
  Space: [0, 0, 1],
  KeyE: [0, 0, 1],
  KeyQ: [0, 0, -1],
  KeyC: [0, 0, -1],
  ControlLeft: [0, 0, -1],
  ControlRight: [0, 0, -1],
}
const TURNS: Record<string, [yaw: number, pitch: number]> = { ArrowLeft: [1, 0], ArrowRight: [-1, 0], ArrowUp: [0, 1], ArrowDown: [0, -1] }
const SPRINT_KEYS = ['ShiftLeft', 'ShiftRight']

export class FlyControls {
  private yaw = 0
  private pitch = 0
  private down = new Set<string>()
  private velocity = new THREE.Vector3()

  constructor(
    readonly camera: THREE.Camera,
    /** Model units per second. */
    public speed = 5,
  ) {}

  /** Takes over the camera's current heading, standing still. */
  sync() {
    const e = new THREE.Euler().setFromQuaternion(this.camera.quaternion, 'YXZ')
    this.yaw = e.y
    this.pitch = THREE.MathUtils.clamp(e.x, -MAX_PITCH, MAX_PITCH)
    this.velocity.set(0, 0, 0)
    this.apply()
  }

  private apply() {
    this.camera.quaternion.setFromEuler(new THREE.Euler(this.pitch, this.yaw, 0, 'YXZ'))
  }

  /** Turns the camera where it stands. */
  turn(yaw: number, pitch: number) {
    this.yaw = (this.yaw + yaw) % (Math.PI * 2)
    this.pitch = THREE.MathUtils.clamp(this.pitch + pitch, -MAX_PITCH, MAX_PITCH)
    this.apply()
  }

  mouse(dx: number, dy: number) {
    if (Math.abs(dx) > MOUSE_SPIKE || Math.abs(dy) > MOUSE_SPIKE) return
    this.turn(-dx * MOUSE_SPEED, -dy * MOUSE_SPEED)
  }

  /** A step along the view, for the mouse wheel. */
  step(distance: number) {
    this.camera.position.addScaledVector(new THREE.Vector3(0, 0, -1).applyQuaternion(this.camera.quaternion), distance)
  }

  /** True when the key is one of the camera's. */
  press(code: string) {
    if (!(code in MOVES) && !(code in TURNS) && !SPRINT_KEYS.includes(code)) return false
    this.down.add(code)
    return true
  }

  release(code: string) {
    this.down.delete(code)
  }

  clear() {
    this.down.clear()
    this.velocity.set(0, 0, 0)
  }

  /** Whether another frame is needed: a key is held, or the camera is still gliding to a stop. */
  get active() {
    return this.velocity.lengthSq() > 0 || [...this.down].some((c) => c in MOVES || c in TURNS)
  }

  update(seconds: number) {
    let [forward, right, up, yaw, pitch] = [0, 0, 0, 0, 0]
    for (const code of this.down) {
      const m = MOVES[code]
      if (m) {
        forward += m[0]
        right += m[1]
        up += m[2]
      }
      const t = TURNS[code]
      if (t) {
        yaw += t[0]
        pitch += t[1]
      }
    }
    if (yaw || pitch) this.turn(yaw * TURN_SPEED * seconds, pitch * TURN_SPEED * seconds)
    const wanted = new THREE.Vector3(0, 0, -1).applyQuaternion(this.camera.quaternion).multiplyScalar(forward)
    wanted.addScaledVector(new THREE.Vector3(1, 0, 0).applyQuaternion(this.camera.quaternion), right)
    wanted.y += up
    const sprint = SPRINT_KEYS.some((c) => this.down.has(c)) ? SPRINT : 1
    wanted.normalize().multiplyScalar(this.speed * sprint)
    this.velocity.lerp(wanted, 1 - Math.exp(-ACCELERATION * seconds))
    if (!wanted.lengthSq() && this.velocity.length() < this.speed * 0.02) this.velocity.set(0, 0, 0)
    this.camera.position.addScaledVector(this.velocity, seconds)
  }
}

/** Keys a focused button, checkbox or slider needs for itself. */
const CONTROL_KEYS = /^(Space|Arrow)/

/**
 * Keyboard for the fly camera, heard while focus is inside `scope` or the pointer is captured.
 * `onActive` starts the frame loop. Returns the clean-up.
 */
export function bindFlyKeys(fly: FlyControls, scope: HTMLElement, enabled: () => boolean, onActive: () => void) {
  const heard = (e: KeyboardEvent) => {
    if (document.pointerLockElement) return true
    const target = e.target as Element
    if (!scope.contains(target) || target.closest('[role="menu"]')) return false
    return !(CONTROL_KEYS.test(e.code) && target.closest('button, input'))
  }
  const down = (e: KeyboardEvent) => {
    // Alt and Meta combinations belong to the system. Ctrl is a movement key here.
    if (!enabled() || !heard(e) || e.altKey || e.metaKey || !fly.press(e.code)) return
    e.preventDefault()
    onActive()
  }
  // A release still needs a frame, so the camera can glide to a stop.
  const up = (e: KeyboardEvent) => fly.release(e.code)
  const clear = () => fly.clear()
  window.addEventListener('keydown', down)
  window.addEventListener('keyup', up)
  window.addEventListener('blur', clear)
  return () => {
    window.removeEventListener('keydown', down)
    window.removeEventListener('keyup', up)
    window.removeEventListener('blur', clear)
  }
}
