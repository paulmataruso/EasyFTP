// SPDX-License-Identifier: AGPL-3.0-only

import { DwfViewer } from 'dwf-viewer'

type Listener = [string, EventListenerOrEventListenerObject]

/**
 * A DwfViewer that can be fully released. Its constructor adds window listeners and a
 * ResizeObserver that dispose() leaves behind, keeping every viewer and its canvases alive, so
 * both are recorded while the (synchronous) constructor runs.
 */
export function createDwfViewer(container: HTMLElement, options: ConstructorParameters<typeof DwfViewer>[1]) {
  const listeners: Listener[] = []
  const observers: ResizeObserver[] = []
  const add = window.addEventListener
  const Observer = globalThis.ResizeObserver
  window.addEventListener = ((type: string, listener: EventListenerOrEventListenerObject, opts?: boolean | AddEventListenerOptions) => {
    listeners.push([type, listener])
    add.call(window, type, listener, opts)
  }) as typeof window.addEventListener
  if (Observer)
    globalThis.ResizeObserver = class extends Observer {
      constructor(callback: ResizeObserverCallback) {
        super(callback)
        observers.push(this)
      }
    }
  let viewer: DwfViewer
  try {
    viewer = new DwfViewer(container, options)
  } finally {
    window.addEventListener = add
    if (Observer) globalThis.ResizeObserver = Observer
  }
  const canvases = [...viewer.root.querySelectorAll('canvas')]
  /** Safe to call again, which is needed when a load finishes after the first call. */
  const release = () => {
    for (const [type, listener] of listeners) window.removeEventListener(type, listener)
    for (const observer of observers) observer.disconnect()
    viewer.dispose()
    for (const canvas of canvases) canvas.width = canvas.height = 0
  }
  return { viewer, release }
}
