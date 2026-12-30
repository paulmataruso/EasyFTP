// SPDX-License-Identifier: AGPL-3.0-only

// The signature box as fractions (0..1) of the page as pdf.js renders it (crop box,
// after rotation), measured from the top-left corner; x, y is the box's top-left.
// The overlay covers the rendered page exactly, so a fraction of the overlay is the
// same fraction of the pdf.js viewport at any zoom.

export interface Box {
  x: number
  y: number
  w: number
  h: number
}
export interface Point {
  x: number
  y: number
}

/** Smallest box the server accepts. */
export const MIN_W = 0.03
export const MIN_H = 0.01
/** The box placed by "Add box": near the bottom of the page, where signature lines usually are. */
export const DEFAULT_BOX: Box = { x: 0.35, y: 0.8, w: 0.3, h: 0.07 }

const clamp = (v: number, lo: number, hi: number) => Math.min(hi, Math.max(lo, v))
const round = (v: number) => Math.round(v * 1e6) / 1e6

/** A pointer position as page fractions, held inside the page. */
export function pointIn(rect: { left: number; top: number; width: number; height: number }, clientX: number, clientY: number): Point {
  return {
    x: rect.width > 0 ? clamp((clientX - rect.left) / rect.width, 0, 1) : 0,
    y: rect.height > 0 ? clamp((clientY - rect.top) / rect.height, 0, 1) : 0,
  }
}

export const boxBetween = (a: Point, b: Point): Box => ({ x: Math.min(a.x, b.x), y: Math.min(a.y, b.y), w: Math.abs(a.x - b.x), h: Math.abs(a.y - b.y) })

/** Enforces the minimum size and keeps the whole box on the page. */
export function fitBox(b: Box): Box {
  const w = round(clamp(b.w, MIN_W, 1))
  const h = round(clamp(b.h, MIN_H, 1))
  return { x: round(clamp(b.x, 0, 1 - w)), y: round(clamp(b.y, 0, 1 - h)), w, h }
}

/** Arrow keys move the box; with Shift they resize it from the bottom-right. */
export function nudge(b: Box, key: string, resize: boolean): Box | null {
  const dx = key === 'ArrowLeft' ? -0.01 : key === 'ArrowRight' ? 0.01 : 0
  const dy = key === 'ArrowUp' ? -0.005 : key === 'ArrowDown' ? 0.005 : 0
  if (!dx && !dy) return null
  if (!resize) return fitBox({ ...b, x: b.x + dx, y: b.y + dy })
  return fitBox({ ...b, w: Math.min(b.w + dx, 1 - b.x), h: Math.min(b.h + dy, 1 - b.y) })
}

export const boxStyle = (b: Box) => ({ left: `${b.x * 100}%`, top: `${b.y * 100}%`, width: `${b.w * 100}%`, height: `${b.h * 100}%` })
