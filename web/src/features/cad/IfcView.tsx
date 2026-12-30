// SPDX-License-Identifier: AGPL-3.0-only

import { useEffect, useMemo, useReducer, useRef, useState, type KeyboardEvent } from 'react'
import { Button, Checkbox, Menu, type MenuEntry } from '../../components/ui'
import { Loading } from './CadStage'
import { ControlsLegend } from './ControlsLegend'
import { DISCIPLINES, type Discipline } from './disciplines'
import type { SectionAxis } from './ifcContent'
import { createIfcViewer, type CameraMode, type IfcViewerHandle, type Section, type StandardView } from './ifcViewer'
import type { IfcModelData } from './mergeIfc'
import { noGeometry, runWorker } from './runWorker'
import { fetchBytes, type ViewerProps } from './source'
import { ALL_VISIBLE, layerOn, visibilityReducer } from './visibility'

const VIEWS: [StandardView, string][] = [
  ['top', 'Top'],
  ['front', 'Front'],
  ['side', 'Side'],
  ['iso', 'Isometric'],
]
const NO_SECTION: Section = { axis: 'y', at: 0.5, flip: false }
const NONE: number[] = []
/** Keys that start a walk straight from orbit mode. */
const WALK = ['KeyW', 'KeyA', 'KeyS', 'KeyD']

type Loaded = { url: string; data?: IfcModelData; viewer?: IfcViewerHandle; error?: unknown }

export default function IfcView({ node, url }: ViewerProps) {
  const host = useRef<HTMLDivElement>(null)
  const [loaded, setLoaded] = useState<Loaded | null>(null)
  const [visibility, dispatch] = useReducer(visibilityReducer, ALL_VISIBLE)
  const [picked, setPicked] = useState<number[]>(NONE)
  const [xray, setXray] = useState(false)
  const [cut, setCut] = useState(false)
  const [section, setSection] = useState(NO_SECTION)
  const [mode, setMode] = useState<CameraMode>('orbit')
  const [layers, setLayers] = useState(() => window.innerWidth > 800)
  const [help, setHelp] = useState(() => window.innerWidth > 800)
  const [locked, setLocked] = useState(false)
  const [menu, setMenu] = useState<{ x: number; y: number } | null>(null)
  const [progress, setProgress] = useState('Reading building model… this can take a while.')

  useEffect(() => {
    const abort = new AbortController()
    let viewer: IfcViewerHandle | undefined
    const run = async () => {
      const buffer = await fetchBytes(url, abort.signal)
      // A dedicated same-origin worker under /assets/cad-wasm/, the one path allowed to compile WebAssembly.
      const worker = new Worker(new URL('./ifc.worker.ts', import.meta.url), { type: 'module' })
      const { model } = await runWorker<{ model: IfcModelData }>(worker, { buffer }, abort.signal, setProgress)
      if (!model.groups.length) throw noGeometry()
      setProgress('Preparing the 3D view…')
      // Let that message paint before the synchronous set-up.
      await new Promise((resolve) => setTimeout(resolve, 50))
      if (abort.signal.aborted) return
      viewer = createIfcViewer(host.current!, model, {
        onPick: (id, additive) => {
          setMenu(null)
          setPicked((was) => {
            if (id === null) return additive ? was : NONE
            if (!additive) return [id]
            return was.includes(id) ? was.filter((x) => x !== id) : [...was, id]
          })
        },
        onContextMenu: (id, x, y) => {
          if (id !== null) setPicked((was) => (was.includes(id) ? was : [id]))
          setMenu({ x, y })
        },
        onLock: setLocked,
        onMode: setMode,
      })
      setLoaded({ url, data: model, viewer })
      // So that the movement keys work without clicking first.
      host.current?.focus({ preventScroll: true })
    }
    run().catch((error: unknown) => {
      if (!abort.signal.aborted) setLoaded({ url, error })
    })
    return () => {
      abort.abort()
      viewer?.dispose()
    }
  }, [url])

  const current = loaded?.url === url ? loaded : null
  if (current?.error) throw current.error
  const viewer = current?.viewer
  const data = current?.data

  // Elements whose layer was switched off, or that were hidden, drop out of the selection.
  const selected = useMemo(
    () =>
      picked.filter((id) => {
        const e = viewer?.content.elements.get(id)
        return e && layerOn(visibility, e.discipline, e.storey) && !visibility.hidden.has(id)
      }),
    [picked, visibility, viewer],
  )

  useEffect(() => viewer?.setVisibility(visibility), [viewer, visibility])
  useEffect(() => viewer?.setSelection(selected), [viewer, selected])
  useEffect(() => viewer?.setXray(xray), [viewer, xray])
  useEffect(() => viewer?.setSection(cut ? section : null), [viewer, cut, section])
  useEffect(() => viewer?.setMode(mode), [viewer, mode])

  const counts = useMemo(() => {
    const disciplines = new Map<Discipline, number>()
    const storeys = new Map<number, number>()
    for (const e of viewer?.content.elements.values() ?? []) {
      disciplines.set(e.discipline, (disciplines.get(e.discipline) ?? 0) + 1)
      storeys.set(e.storey, (storeys.get(e.storey) ?? 0) + 1)
    }
    return { disciplines, storeys, present: DISCIPLINES.filter((d) => disciplines.has(d)) }
  }, [viewer])

  const focusView = () => host.current?.focus({ preventScroll: true })
  const changeMode = (next: CameraMode) => {
    // At once, not only from the effect: the key that switched must already be heard by the fly camera.
    viewer?.setMode(next)
    setMode(next)
    if (next === 'fly') focusView()
  }

  const hide = () => {
    dispatch({ type: 'hide', ids: selected })
    setPicked(NONE)
  }
  const hideOthers = () => {
    if (viewer && selected.length) dispatch({ type: 'isolate', ids: selected, all: viewer.content.elements.keys() })
  }
  const isolate = () => {
    hideOthers()
    if (selected.length) viewer?.lookAt(selected)
  }
  const unhideAll = () => dispatch({ type: 'unhideAll' })
  const lookAt = () => {
    if (selected.length) viewer?.lookAt(selected)
  }
  const reset = () => {
    dispatch({ type: 'showAll' })
    setPicked(NONE)
    setXray(false)
    setCut(false)
    setSection(NO_SECTION)
    changeMode('orbit')
    viewer?.fit()
  }

  const onKeyDown = (e: KeyboardEvent) => {
    // An open menu has its own keys.
    if ((e.target as Element).closest('[role="menu"]')) return
    if (e.key === 'Escape') return setPicked(NONE)
    if (e.ctrlKey || e.metaKey || e.altKey) return
    const key = e.key.toLowerCase()
    if (key === 'h' && e.shiftKey) unhideAll()
    else if (key === 'h') hide()
    else if (key === 'i') isolate()
    else if (key === 'f') lookAt()
    else if (key === 'contextmenu' || (key === 'f10' && e.shiftKey)) {
      const r = host.current!.getBoundingClientRect()
      setMenu({ x: r.left + r.width / 2, y: r.top + r.height / 2 })
    } else if (key === 'z' && !e.repeat) {
      changeMode('fly')
      viewer?.toggleMouseLook()
    } else if (mode === 'orbit' && WALK.includes(e.code)) changeMode('fly')
    // The fly camera hears this same event on the window, after the switch above.
    else if (mode === 'orbit' && (key === '+' || key === '=')) viewer?.zoom(0.8)
    else if (mode === 'orbit' && key === '-') viewer?.zoom(1.25)
    else if (key === '0') viewer?.fit()
    else return
    e.preventDefault()
  }

  const none = !selected.length
  const actions: { label: string; hint?: string; run: () => void; disabled: boolean }[] = [
    { label: 'Hide', hint: 'H', run: hide, disabled: none },
    { label: 'Isolate', hint: 'I', run: isolate, disabled: none },
    { label: 'Hide others', run: hideOthers, disabled: none },
    { label: 'Look at', hint: 'F', run: lookAt, disabled: none },
    { label: 'Unhide all', hint: 'Shift+H', run: unhideAll, disabled: !visibility.hidden.size },
  ]
  const menuItems: MenuEntry[] = actions.map(({ label, hint, run, disabled }) => ({ id: label, label, hint, disabled, onSelect: run }))

  const first = selected.length ? viewer?.content.elements.get(selected[selected.length - 1]) : undefined

  return (
    <div className="cad" onKeyDown={onKeyDown}>
      <div className="cad__toolbar" role="toolbar" aria-label="View controls">
        <div className="cad__group" role="group" aria-label="Camera mode">
          <Button size="sm" disabled={!viewer} aria-pressed={mode === 'orbit'} onClick={() => changeMode('orbit')}>
            Orbit
          </Button>
          <Button size="sm" disabled={!viewer} aria-pressed={mode === 'fly'} onClick={() => changeMode('fly')}>
            Fly (WASD)
          </Button>
        </div>
        <div className="cad__group" role="group" aria-label="Standard views">
          {VIEWS.map(([v, label]) => (
            <Button key={v} size="sm" disabled={!viewer} onClick={() => viewer?.view(v)}>
              {label}
            </Button>
          ))}
          <Button size="sm" disabled={!viewer} onClick={() => viewer?.fit()}>
            Fit to view
          </Button>
        </div>
        <div className="cad__group" role="group" aria-label="Display">
          <Button size="sm" disabled={!viewer} aria-expanded={layers} onClick={() => setLayers((v) => !v)}>
            Layers
          </Button>
          <Button size="sm" disabled={!viewer} aria-pressed={xray} onClick={() => setXray((v) => !v)}>
            X-ray
          </Button>
          <Button size="sm" disabled={!viewer} aria-pressed={cut} onClick={() => setCut((v) => !v)}>
            Section
          </Button>
          <Button size="sm" disabled={!viewer} onClick={reset}>
            Reset
          </Button>
          <Button size="sm" disabled={!viewer} aria-expanded={help} onClick={() => setHelp((v) => !v)}>
            Controls (?)
          </Button>
        </div>
      </div>
      {cut && (
        <div className="cad__toolbar" role="group" aria-label="Section plane">
          <div className="cad__group" role="group" aria-label="Cut axis">
            {(['x', 'y', 'z'] as SectionAxis[]).map((axis) => (
              <Button key={axis} size="sm" aria-pressed={section.axis === axis} onClick={() => setSection((s) => ({ ...s, axis }))}>
                {axis === 'y' ? 'Y (height)' : axis.toUpperCase()}
              </Button>
            ))}
          </div>
          <input
            className="cad__slider"
            type="range"
            aria-label="Cut position"
            min={0}
            max={1}
            step={0.005}
            value={section.at}
            onChange={(e) => setSection((s) => ({ ...s, at: Number(e.target.value) }))}
          />
          <Button size="sm" aria-pressed={section.flip} onClick={() => setSection((s) => ({ ...s, flip: !s.flip }))}>
            Flip
          </Button>
        </div>
      )}
      <div className="cad__view">
        <div ref={host} className="cad__stage3d" role="group" aria-label={`Building model ${node.name}`} tabIndex={0} />
        {!current && <Loading text={progress} />}
        {data && layers && (
          <div className="cad__panel cad__panel--layers" role="group" aria-label="Layers">
            <Button size="sm" onClick={() => dispatch({ type: 'showAll' })}>
              Show all
            </Button>
            <fieldset>
              <legend>Disciplines</legend>
              {counts.present.map((d) => (
                <div key={d} className="cad__layer">
                  <Checkbox label={d} checked={!visibility.offDisciplines.has(d)} onChange={(e) => dispatch({ type: 'discipline', discipline: d, on: e.target.checked })} />
                  <span className="cad__count">{counts.disciplines.get(d)}</span>
                  <Button size="sm" variant="ghost" aria-label={`Show only ${d}`} onClick={() => dispatch({ type: 'onlyDiscipline', discipline: d, all: DISCIPLINES })}>
                    Only
                  </Button>
                </div>
              ))}
            </fieldset>
            <fieldset>
              <legend>Floors</legend>
              {data.storeys.map(
                (name, i) =>
                  counts.storeys.has(i) && (
                    <div key={i} className="cad__layer">
                      <Checkbox label={name} checked={!visibility.offStoreys.has(i)} onChange={(e) => dispatch({ type: 'storey', storey: i, on: e.target.checked })} />
                      <span className="cad__count">{counts.storeys.get(i)}</span>
                      <Button size="sm" variant="ghost" aria-label={`Show only ${name}`} onClick={() => dispatch({ type: 'onlyStorey', storey: i, count: data.storeys.length })}>
                        Only
                      </Button>
                    </div>
                  ),
              )}
            </fieldset>
          </div>
        )}
        {data && (first || visibility.hidden.size > 0) && (
          <div className="cad__panel cad__panel--selection" role="group" aria-label="Selection">
            {first ? (
              <>
                <strong>{selected.length > 1 ? `${selected.length} elements selected` : first.name || 'Unnamed element'}</strong>
                {selected.length === 1 && (
                  <dl>
                    <dt>Name</dt>
                    <dd>{first.name || '—'}</dd>
                    <dt>IFC type</dt>
                    <dd>{first.type}</dd>
                    <dt>Discipline</dt>
                    <dd>{first.discipline}</dd>
                    <dt>Floor</dt>
                    <dd>{data.storeys[first.storey]}</dd>
                    <dt>Express ID</dt>
                    <dd>{first.id}</dd>
                  </dl>
                )}
              </>
            ) : (
              <span>{visibility.hidden.size} hidden</span>
            )}
            <div className="cad__actions">
              {actions.map((a) => (
                <Button key={a.label} size="sm" disabled={a.disabled} onClick={a.run}>
                  {a.label}
                </Button>
              ))}
            </div>
          </div>
        )}
        {viewer && help && <ControlsLegend mode={mode} onClose={() => setHelp(false)} />}
        {locked && <div className="cad__crosshair" aria-hidden="true" />}
        {viewer && mode === 'fly' && (
          <p className="cad__keys">{locked ? 'WASD move · Shift sprint · Space up · Ctrl/Q down · Esc releases the mouse' : 'Click anywhere for mouse-look (or drag) · WASD move · Shift sprint · Space up · Ctrl/Q down'}</p>
        )}
      </div>
      {menu && (
        <div
          className="cad__menu"
          style={{ left: Math.min(menu.x, window.innerWidth - 220), top: Math.min(menu.y, window.innerHeight - 220) }}
          onBlur={(e) => {
            if (!e.currentTarget.contains(e.relatedTarget)) setMenu(null)
          }}
        >
          <Menu
            label="Element actions"
            items={menuItems}
            onClose={() => {
              setMenu(null)
              focusView()
            }}
          />
        </div>
      )}
    </div>
  )
}
