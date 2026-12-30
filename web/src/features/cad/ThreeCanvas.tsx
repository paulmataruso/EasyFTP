// SPDX-License-Identifier: AGPL-3.0-only

import { useEffect, useRef, useState, type KeyboardEvent } from 'react'
import type { Object3D } from 'three'
import { Button } from '../../components/ui'
import { Loading } from './CadStage'
import { createScene, type SceneHandle } from './scene'

/**
 * Canvas, camera controls and loading state around one model. `load` must be stable (useCallback); its failure is
 * thrown during render so the surrounding error boundary shows the fallback card.
 */
export function ThreeCanvas({ label, loadingText, load }: { label: string; loadingText: string; load: (signal: AbortSignal) => Promise<Object3D> }) {
  const host = useRef<HTMLDivElement>(null)
  const scene = useRef<SceneHandle | null>(null)
  const [state, setState] = useState<{ load: typeof load; error?: unknown } | null>(null)

  useEffect(() => {
    const abort = new AbortController()
    let handle: SceneHandle | null = null
    const run = async () => {
      handle = createScene(host.current!)
      scene.current = handle
      const object = await load(abort.signal)
      if (abort.signal.aborted) return
      handle.setObject(object)
      setState({ load })
    }
    run().catch((error: unknown) => {
      if (!abort.signal.aborted) setState({ load, error })
    })
    return () => {
      abort.abort()
      scene.current = null
      handle?.dispose()
    }
  }, [load])

  const current = state?.load === load ? state : null
  if (current?.error) throw current.error

  const onKeyDown = (e: KeyboardEvent) => {
    if (e.key === '+' || e.key === '=') scene.current?.zoom(0.8)
    else if (e.key === '-') scene.current?.zoom(1.25)
    else if (e.key === '0') scene.current?.fit()
    else return
    e.preventDefault()
  }

  return (
    <div className="cad">
      <div className="cad__toolbar" role="group" aria-label="View controls">
        <Button onClick={() => scene.current?.fit()} disabled={!current}>
          Fit to view
        </Button>
        <span className="cad__hint">Drag to rotate, scroll to zoom. Keys: arrows pan, + and − zoom, 0 fits.</span>
      </div>
      <div ref={host} className="cad__view" role="group" aria-label={label} tabIndex={0} onKeyDown={onKeyDown}>
        {!current && <Loading text={loadingText} />}
      </div>
    </div>
  )
}
