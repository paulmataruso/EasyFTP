// SPDX-License-Identifier: AGPL-3.0-only

import { useRef, type PointerEvent } from 'react'
import { boxBetween, boxStyle, fitBox, nudge, pointIn, type Box, type Point } from './field'

type Drag = { mode: 'draw'; start: Point; before: Box | null } | { mode: 'move'; grab: Point; box: Box }

/**
 * Covers one rendered page. Drag on the page to draw the signature box, drag the box to move it;
 * with the box focused, arrow keys move it and Shift+arrows resize it.
 */
export function BoxOverlay({ page, box, onChange }: { page: number; box: Box | null; onChange: (b: Box | null) => void }) {
  const drag = useRef<Drag | null>(null)
  const at = (e: PointerEvent<HTMLDivElement>) => pointIn(e.currentTarget.getBoundingClientRect(), e.clientX, e.clientY)

  function down(e: PointerEvent<HTMLDivElement>) {
    if (e.button !== 0) return
    e.preventDefault()
    e.currentTarget.setPointerCapture?.(e.pointerId)
    const p = at(e)
    if (box && (e.target as HTMLElement).closest('.sigbox')) drag.current = { mode: 'move', grab: { x: p.x - box.x, y: p.y - box.y }, box }
    else drag.current = { mode: 'draw', start: p, before: box }
  }

  function next(d: Drag, p: Point): Box {
    return d.mode === 'move' ? fitBox({ ...d.box, x: p.x - d.grab.x, y: p.y - d.grab.y }) : boxBetween(d.start, p)
  }

  function move(e: PointerEvent<HTMLDivElement>) {
    if (drag.current) onChange(next(drag.current, at(e)))
  }

  function up(e: PointerEvent<HTMLDivElement>) {
    const d = drag.current
    drag.current = null
    if (!d) return
    const b = next(d, at(e))
    // A click without a drag keeps whatever was there.
    if (d.mode === 'draw' && b.w < 0.005 && b.h < 0.005) onChange(d.before)
    else onChange(fitBox(b))
  }

  return (
    <div className="sigoverlay" role="group" aria-label={`Draw the signature box on page ${page}`} onPointerDown={down} onPointerMove={move} onPointerUp={up} onPointerCancel={() => (drag.current = null)}>
      {box && (
        <button
          type="button"
          className="sigbox sigbox--edit"
          style={boxStyle(box)}
          aria-label={`Signature box on page ${page}. Arrow keys move it, Shift with arrow keys resizes it.`}
          onKeyDown={(e) => {
            const b = nudge(box, e.key, e.shiftKey)
            if (!b) return
            e.preventDefault()
            onChange(b)
          }}
        >
          <span>Sign here</span>
        </button>
      )}
    </div>
  )
}
