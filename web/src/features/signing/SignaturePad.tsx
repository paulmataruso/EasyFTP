// SPDX-License-Identifier: AGPL-3.0-only

import { useRef, useState, type PointerEvent } from 'react'
import { Button } from '../../components/ui'
import type { Point } from './field'

const WIDTH = 900
const HEIGHT = 300
const LINE = 5
const INK = '#101828'
const MAX_BYTES = 512 * 1024

function paint(ctx: CanvasRenderingContext2D, stroke: Point[]) {
  ctx.strokeStyle = INK
  ctx.lineWidth = LINE
  ctx.lineCap = 'round'
  ctx.lineJoin = 'round'
  ctx.beginPath()
  ctx.moveTo(stroke[0]!.x, stroke[0]!.y)
  // A single point still leaves a dot.
  for (const p of stroke.length > 1 ? stroke.slice(1) : stroke) ctx.lineTo(p.x, p.y)
  ctx.stroke()
}

/** A transparent PNG cropped to the ink, so the signature fills the box, within the server's size limit. */
export function exportSignature(strokes: Point[][]): string | null {
  const points = strokes.flat()
  if (!points.length) return null
  const xs = points.map((p) => p.x)
  const ys = points.map((p) => p.y)
  const left = Math.max(0, Math.min(...xs) - LINE * 2)
  const top = Math.max(0, Math.min(...ys) - LINE * 2)
  const w = Math.min(WIDTH, Math.max(...xs) + LINE * 2) - left
  const h = Math.min(HEIGHT, Math.max(...ys) + LINE * 2) - top
  for (let scale = 1; scale > 0.1; scale /= 2) {
    const canvas = document.createElement('canvas')
    canvas.width = Math.ceil(w * scale)
    canvas.height = Math.ceil(h * scale)
    const ctx = canvas.getContext('2d')
    if (!ctx) return null
    ctx.scale(scale, scale)
    ctx.translate(-left, -top)
    for (const s of strokes) paint(ctx, s)
    const url = canvas.toDataURL('image/png')
    if (((url.length - url.indexOf(',') - 1) * 3) / 4 <= MAX_BYTES) return url
  }
  return null
}

export function SignaturePad({ onChange }: { onChange: (png: string | null) => void }) {
  const canvas = useRef<HTMLCanvasElement>(null)
  const strokes = useRef<Point[][]>([])
  const drawing = useRef(false)
  const [empty, setEmpty] = useState(true)

  function at(e: PointerEvent<HTMLCanvasElement>): Point {
    const r = e.currentTarget.getBoundingClientRect()
    const clamp = (v: number, max: number) => Math.min(max, Math.max(0, v))
    return { x: clamp(((e.clientX - r.left) / (r.width || WIDTH)) * WIDTH, WIDTH), y: clamp(((e.clientY - r.top) / (r.height || HEIGHT)) * HEIGHT, HEIGHT) }
  }
  function draw() {
    const ctx = canvas.current?.getContext('2d')
    if (ctx) paint(ctx, strokes.current[strokes.current.length - 1]!.slice(-2))
  }
  function down(e: PointerEvent<HTMLCanvasElement>) {
    if (e.button !== 0) return
    e.preventDefault()
    e.currentTarget.setPointerCapture?.(e.pointerId)
    drawing.current = true
    strokes.current.push([at(e)])
    setEmpty(false)
    draw()
  }
  function move(e: PointerEvent<HTMLCanvasElement>) {
    if (!drawing.current) return
    strokes.current[strokes.current.length - 1]!.push(at(e))
    draw()
  }
  function up() {
    if (!drawing.current) return
    drawing.current = false
    onChange(exportSignature(strokes.current))
  }
  function clear() {
    strokes.current = []
    drawing.current = false
    canvas.current?.getContext('2d')?.clearRect(0, 0, WIDTH, HEIGHT)
    setEmpty(true)
    onChange(null)
  }

  return (
    <div className="sigpad">
      <canvas
        ref={canvas}
        width={WIDTH}
        height={HEIGHT}
        className="sigpad__canvas"
        aria-label="Signature drawing area. Draw with a mouse, finger or pen, or choose Type instead."
        onPointerDown={down}
        onPointerMove={move}
        onPointerUp={up}
        onPointerCancel={up}
      />
      <div>
        <Button size="sm" icon="rotate-ccw" disabled={empty} onClick={clear}>
          Clear drawing
        </Button>
      </div>
    </div>
  )
}
