// SPDX-License-Identifier: AGPL-3.0-only

import { useSyncExternalStore } from 'react'
import type { ConflictPolicy } from './api'

/** A global upload queue that lives outside React so uploads survive route changes. */

export type ItemStatus = 'waiting' | 'uploading' | 'paused' | 'connection-lost' | 'done' | 'failed'

export interface UploadDest {
  projectId: string
  /** null = project root. */
  parentId: string | null
  /** Shown in the panel, e.g. "Architectural". */
  label: string
}

export interface UploadItem {
  id: string
  name: string
  size: number
  /** Folder sub-path under the destination for folder uploads, without the file name. */
  relativePath: string
  dest: UploadDest
  conflict: ConflictPolicy
  status: ItemStatus
  loaded: number
  /** Bytes per second, smoothed. */
  rate: number
  message?: string
  startedAt: number
}

export interface UploadEntry {
  file: File
  relativePath?: string
}

export interface DriverCallbacks {
  onProgress: (loaded: number) => void
  onSuccess: () => void
  /** `network` = the connection dropped (the user can retry now); otherwise the server said no. */
  onError: (message: string, network: boolean) => void
}

export interface UploadDriver {
  start: () => void
  pause: () => void
  cancel: () => void
}

export type DriverFactory = (item: UploadItem, file: File, cb: DriverCallbacks) => UploadDriver

export interface ConflictPrompt {
  names: string[]
  resolve: (policy: ConflictPolicy | null) => void
}

export interface UploadState {
  items: UploadItem[]
  prompt: ConflictPrompt | null
}

export interface UploadStore {
  subscribe: (fn: () => void) => () => void
  getSnapshot: () => UploadState
  add: (entries: UploadEntry[], dest: UploadDest, conflict: ConflictPolicy) => string[]
  /** Lists files that were refused before uploading (blocked type, over the size limit) as failed items with a reason. */
  addRejected: (rejected: { entry: UploadEntry; message: string }[], dest: UploadDest, conflict: ConflictPolicy) => void
  pause: (id: string) => void
  resume: (id: string) => void
  retry: (id: string) => void
  remove: (id: string) => void
  pauseAll: () => void
  resumeAll: () => void
  clearFinished: () => void
  /** Cancels everything and empties the queue (sign-out, session expiry). */
  clear: () => void
  /** Subscribe to finished uploads, e.g. to refresh a folder listing. */
  onComplete: (fn: (item: UploadItem) => void) => () => void
  askConflict: (names: string[]) => Promise<ConflictPolicy | null>
  answerConflict: (policy: ConflictPolicy | null) => void
  setDriverFactory: (f: DriverFactory) => void
}

let seq = 0

export function createUploadStore(initialFactory: DriverFactory, maxConcurrent = 3, now: () => number = Date.now): UploadStore {
  let factory = initialFactory
  let state: UploadState = { items: [], prompt: null }
  const listeners = new Set<() => void>()
  const completeListeners = new Set<(i: UploadItem) => void>()
  const files = new Map<string, File>()
  const drivers = new Map<string, UploadDriver>()
  const last = new Map<string, { t: number; loaded: number }>()

  const emit = () => listeners.forEach((l) => l())
  const set = (next: Partial<UploadState>) => {
    state = { ...state, ...next }
    emit()
  }
  const patch = (id: string, p: Partial<UploadItem>) => set({ items: state.items.map((i) => (i.id === id ? { ...i, ...p } : i)) })
  const get = (id: string) => state.items.find((i) => i.id === id)

  function startItem(item: UploadItem) {
    const file = files.get(item.id)
    if (!file) return
    let d = drivers.get(item.id)
    if (!d) {
      d = factory(item, file, {
        onProgress: (loaded) => {
          const t = now()
          const prev = last.get(item.id)
          let rate = get(item.id)?.rate ?? 0
          if (prev && t > prev.t) {
            const inst = ((loaded - prev.loaded) * 1000) / (t - prev.t)
            rate = rate === 0 ? inst : rate * 0.7 + inst * 0.3
          }
          last.set(item.id, { t, loaded })
          patch(item.id, { loaded, rate })
        },
        onSuccess: () => {
          drivers.delete(item.id)
          patch(item.id, { status: 'done', loaded: item.size, rate: 0, message: undefined })
          const done = get(item.id)
          if (done) completeListeners.forEach((l) => l(done))
          pump()
        },
        onError: (message, network) => {
          if (get(item.id)?.status !== 'uploading') return
          patch(item.id, { status: network ? 'connection-lost' : 'failed', message, rate: 0 })
          if (!network) drivers.delete(item.id)
          pump()
        },
      })
      drivers.set(item.id, d)
    }
    last.set(item.id, { t: now(), loaded: item.loaded })
    patch(item.id, { status: 'uploading', message: undefined })
    d.start()
  }

  function pump() {
    let active = state.items.filter((i) => i.status === 'uploading').length
    for (const item of state.items) {
      if (active >= maxConcurrent) break
      if (item.status === 'waiting') {
        startItem(item)
        active++
      }
    }
  }

  const store: UploadStore = {
    subscribe(fn) {
      listeners.add(fn)
      return () => listeners.delete(fn)
    },
    getSnapshot: () => state,
    add(entries, dest, conflict) {
      const created: UploadItem[] = []
      for (const e of entries) {
        const id = `up-${++seq}`
        files.set(id, e.file)
        created.push({
          id,
          name: e.file.name,
          size: e.file.size,
          relativePath: e.relativePath ?? '',
          dest,
          conflict,
          status: 'waiting',
          loaded: 0,
          rate: 0,
          startedAt: now(),
        })
      }
      if (created.length > 0) set({ items: [...state.items, ...created] })
      pump()
      return created.map((c) => c.id)
    },
    addRejected(rejected, dest, conflict) {
      if (rejected.length === 0) return
      const created = rejected.map(({ entry, message }): UploadItem => {
        const id = `up-${++seq}`
        files.set(id, entry.file)
        return { id, name: entry.file.name, size: entry.file.size, relativePath: entry.relativePath ?? '', dest, conflict, status: 'failed', loaded: 0, rate: 0, message, startedAt: now() }
      })
      set({ items: [...state.items, ...created] })
    },
    pause(id) {
      const it = get(id)
      if (!it || (it.status !== 'uploading' && it.status !== 'waiting')) return
      drivers.get(id)?.pause()
      patch(id, { status: 'paused', rate: 0 })
      pump()
    },
    resume(id) {
      if (get(id)?.status !== 'paused') return
      patch(id, { status: 'waiting' })
      pump()
    },
    retry(id) {
      const it = get(id)
      if (!it || (it.status !== 'failed' && it.status !== 'connection-lost')) return
      if (it.status === 'failed') {
        drivers.delete(id)
        patch(id, { status: 'waiting', loaded: 0, message: undefined })
      } else patch(id, { status: 'waiting', message: undefined })
      pump()
    },
    remove(id) {
      const it = get(id)
      if (!it) return
      if (it.status !== 'done') drivers.get(id)?.cancel()
      drivers.delete(id)
      files.delete(id)
      last.delete(id)
      set({ items: state.items.filter((i) => i.id !== id) })
      pump()
    },
    pauseAll() {
      for (const i of state.items) if (i.status === 'uploading' || i.status === 'waiting') store.pause(i.id)
    },
    resumeAll() {
      for (const i of state.items) if (i.status === 'paused') store.resume(i.id)
    },
    clearFinished() {
      const keep = state.items.filter((i) => i.status !== 'done' && i.status !== 'failed')
      for (const i of state.items) if (!keep.includes(i)) {
        drivers.delete(i.id)
        files.delete(i.id)
      }
      set({ items: keep })
    },
    clear() {
      for (const i of state.items) if (i.status !== 'done') drivers.get(i.id)?.cancel()
      drivers.clear()
      files.clear()
      last.clear()
      const p = state.prompt
      set({ items: [], prompt: null })
      p?.resolve(null)
    },
    onComplete(fn) {
      completeListeners.add(fn)
      return () => completeListeners.delete(fn)
    },
    askConflict(names) {
      return new Promise((resolve) => set({ prompt: { names, resolve } }))
    },
    answerConflict(policy) {
      const p = state.prompt
      if (!p) return
      set({ prompt: null })
      p.resolve(policy)
    },
    setDriverFactory(f) {
      factory = f
    },
  }
  return store
}

/** Placeholder until the tus driver registers itself (see tusDriver.ts). */
const unconfigured: DriverFactory = () => ({ start: () => undefined, pause: () => undefined, cancel: () => undefined })

export const uploads = createUploadStore(unconfigured)

export function useUploads(): UploadState {
  return useSyncExternalStore(uploads.subscribe, uploads.getSnapshot)
}

export const isActive = (i: UploadItem) => i.status === 'uploading' || i.status === 'waiting' || i.status === 'paused' || i.status === 'connection-lost'
