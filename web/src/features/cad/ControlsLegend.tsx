// SPDX-License-Identifier: AGPL-3.0-only

import type { CameraMode } from './ifcViewer'

const FLY: [string, string][] = [
  ['W A S D', 'Forward, left, back, right'],
  ['Space / E', 'Up'],
  ['Ctrl / Q / C', 'Down'],
  ['Shift', 'Sprint'],
  ['Mouse', 'Look (click anywhere to capture)'],
  ['Z', 'Capture or release the mouse'],
  ['Esc', 'Release the mouse'],
  ['Arrows', 'Turn and look'],
  ['Wheel', 'Step forward or back'],
  ['Click', 'Select (at the crosshair when captured)'],
]

const ORBIT: [string, string][] = [
  ['Drag', 'Orbit'],
  ['Right-drag / Arrows', 'Pan'],
  ['Wheel, + −', 'Zoom'],
  ['0', 'Fit to view'],
  ['Click', 'Mouse-look (Shift-click to select)'],
  ['Double-click', 'Look at element'],
  ['Right-click', 'Element actions'],
  ['W A S D or Z', 'Start flying'],
]

const ALWAYS: [string, string][] = [
  ['H', 'Hide selection'],
  ['I', 'Isolate selection'],
  ['F', 'Look at selection'],
  ['Shift+H', 'Unhide all'],
  ['Esc', 'Clear selection'],
]

export function ControlsLegend({ mode, onClose }: { mode: CameraMode; onClose?: () => void }) {
  return (
    <div className="cad__panel cad__panel--controls" role="group" aria-label="Controls">
      <div className="cad__panel-head">
        <strong>{mode === 'fly' ? 'Fly controls' : 'Orbit controls'}</strong>
        {onClose && (
          <button type="button" className="cad__panel-close" aria-label="Hide controls" title="Hide controls" onClick={onClose}>
            ×
          </button>
        )}
      </div>
      <dl>
        {[...(mode === 'fly' ? FLY : ORBIT), ...ALWAYS].map(([key, action]) => (
          <div key={`${key} ${action}`} className="cad__key">
            <dt>
              <kbd>{key}</kbd>
            </dt>
            <dd>{action}</dd>
          </div>
        ))}
      </dl>
    </div>
  )
}
