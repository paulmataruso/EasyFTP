// SPDX-License-Identifier: AGPL-3.0-only

import { DxfViewer } from 'dxf-viewer'
import { useEffect, useRef, useState, type KeyboardEvent } from 'react'
import { Color } from 'three'
import fontUrl from '../../assets/fonts/LiberationSans-Regular.ttf?url'
import { Button, Checkbox } from '../../components/ui'
import { Loading } from './CadStage'
import { timeoutError, WORKER_TIMEOUT_MS } from './runWorker'
import type { ViewerProps } from './source'

interface Layer {
  name: string
  displayName: string
  visible: boolean
}

const background = () => new Color(getComputedStyle(document.documentElement).getPropertyValue('--bg-canvas').trim() || '#ffffff')

export default function DxfView({ node, url }: ViewerProps) {
  const host = useRef<HTMLDivElement>(null)
  const viewer = useRef<DxfViewer | null>(null)
  const [state, setState] = useState<{ url: string; layers?: Layer[]; error?: unknown } | null>(null)
  const [showLayers, setShowLayers] = useState(false)

  useEffect(() => {
    const el = host.current!
    let cancelled = false
    let instance: DxfViewer | null = null
    let timer: ReturnType<typeof setTimeout> | undefined
    // Destroy() also terminates a worker that is still loading. The context is released at once:
    // browsers allow only a few, and dispose() alone leaves it to the garbage collector.
    const destroy = () => {
      clearTimeout(timer)
      const renderer = instance?.GetRenderer()
      instance?.Destroy()
      renderer?.forceContextLoss()
      instance = null
    }
    const run = async () => {
      instance = new DxfViewer(el, { autoResize: true, clearColor: background(), antialias: true })
      if (!instance.HasRenderer()) throw new Error('The drawing renderer could not start.')
      // A terminated worker leaves Load() pending for good, so the timeout reports the error itself.
      timer = setTimeout(() => {
        cancelled = true
        destroy()
        setState({ url, error: timeoutError() })
      }, WORKER_TIMEOUT_MS)
      await instance.Load({
        url,
        fonts: [fontUrl],
        workerFactory: () => new Worker(new URL('./dxf.worker.ts', import.meta.url), { type: 'module' }),
      })
      clearTimeout(timer)
      if (cancelled || !instance) return
      viewer.current = instance
      setState({ url, layers: Array.from(instance.GetLayers(true)).map((l) => ({ name: l.name, displayName: l.displayName, visible: l.visible !== false })) })
    }
    run().catch((error: unknown) => {
      clearTimeout(timer)
      if (!cancelled) setState({ url, error })
    })
    const theme = new MutationObserver(() => viewer.current?.SetClearColor(background()))
    theme.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] })
    return () => {
      cancelled = true
      theme.disconnect()
      viewer.current = null
      destroy()
      el.querySelector('canvas')?.remove()
    }
  }, [url])

  const current = state?.url === url ? state : null
  if (current?.error) throw current.error instanceof Error ? current.error : new Error(String(current.error))

  const fit = () => {
    const v = viewer.current
    const bounds = v?.GetBounds()
    const origin = v?.GetOrigin()
    if (v && bounds && origin) {
      v.FitView(bounds.minX - origin.x, bounds.maxX - origin.x, bounds.minY - origin.y, bounds.maxY - origin.y)
      v.Render()
    }
  }
  const toggle = (name: string, visible: boolean) => {
    viewer.current?.ShowLayer(name, visible)
    setState((s) => s && { ...s, layers: s.layers?.map((l) => (l.name === name ? { ...l, visible } : l)) })
  }
  const onKeyDown = (e: KeyboardEvent) => {
    if (e.key !== '0') return
    fit()
    e.preventDefault()
  }
  const layers = current?.layers ?? []

  return (
    <div className="cad">
      <div className="cad__toolbar" role="group" aria-label="View controls">
        <Button onClick={fit} disabled={!current}>
          Fit to view
        </Button>
        {layers.length > 0 && (
          <Button aria-expanded={showLayers} onClick={() => setShowLayers((v) => !v)}>
            Layers ({layers.length})
          </Button>
        )}
        <span className="cad__hint">Drag to pan, scroll to zoom. Key 0 fits.</span>
      </div>
      <div className="cad__split">
        {showLayers && (
          <div className="cad__layers" role="group" aria-label="Layers">
            {layers.map((l) => (
              <Checkbox key={l.name} label={l.displayName} checked={l.visible} onChange={(e) => toggle(l.name, e.target.checked)} />
            ))}
          </div>
        )}
        <div className="cad__view cad__view--drawing">
          <div ref={host} className="cad__host" role="group" aria-label={`Drawing ${node.name}`} tabIndex={0} onKeyDown={onKeyDown} />
          {!current && <Loading text="Loading drawing…" />}
        </div>
      </div>
    </div>
  )
}
