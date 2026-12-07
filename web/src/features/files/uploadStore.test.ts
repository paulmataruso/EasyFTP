// SPDX-License-Identifier: AGPL-3.0-only

import { describe, expect, it, vi } from 'vitest'
import { createUploadStore, type DriverCallbacks, type DriverFactory, type UploadDest } from './uploadStore'

const dest: UploadDest = { projectId: 'p1', parentId: null, label: 'Architectural' }
const file = (name: string, size = 1000) => new File([new Uint8Array(size)], name)

function harness(max = 2) {
  const cbs = new Map<string, DriverCallbacks>()
  const calls: string[] = []
  const factory: DriverFactory = (item, _f, cb) => {
    cbs.set(item.name, cb)
    return {
      start: () => calls.push(`start ${item.name}`),
      pause: () => calls.push(`pause ${item.name}`),
      cancel: () => calls.push(`cancel ${item.name}`),
    }
  }
  let t = 0
  const store = createUploadStore(factory, max, () => (t += 1000))
  const status = (name: string) => store.getSnapshot().items.find((i) => i.name === name)?.status
  return { store, cbs, calls, status }
}

describe('upload store', () => {
  it('runs at most the configured number at once and starts the next as one finishes', () => {
    const { store, cbs, status } = harness(2)
    store.add([{ file: file('a') }, { file: file('b') }, { file: file('c') }], dest, 'keep_both')
    expect(['a', 'b', 'c'].map(status)).toEqual(['uploading', 'uploading', 'waiting'])
    cbs.get('a')!.onSuccess()
    expect(['a', 'b', 'c'].map(status)).toEqual(['done', 'uploading', 'uploading'])
  })

  it('tracks progress and a smoothed rate', () => {
    const { store, cbs } = harness()
    store.add([{ file: file('a', 4000) }], dest, 'keep_both')
    cbs.get('a')!.onProgress(1000)
    const item = store.getSnapshot().items[0]!
    expect(item.loaded).toBe(1000)
    expect(item.rate).toBeGreaterThan(0)
  })

  it('pauses, resumes and frees the slot for waiting files', () => {
    const { store, calls, status } = harness(1)
    const [a] = store.add([{ file: file('a') }, { file: file('b') }], dest, 'keep_both')
    store.pause(a!)
    expect(calls).toContain('pause a')
    expect(['a', 'b'].map(status)).toEqual(['paused', 'uploading'])
    store.resume(a!)
    expect(status('a')).toBe('waiting')
  })

  it('marks network errors as connection lost and other errors as failed, and retries both', () => {
    const { store, cbs, status } = harness(3)
    const [a, b] = store.add([{ file: file('a') }, { file: file('b') }], dest, 'keep_both')
    cbs.get('a')!.onError('The connection was lost.', true)
    cbs.get('b')!.onError('The project is out of storage space.', false)
    expect([status('a'), status('b')]).toEqual(['connection-lost', 'failed'])
    expect(store.getSnapshot().items[1]!.message).toMatch(/storage/)
    store.retry(a!)
    store.retry(b!)
    expect([status('a'), status('b')]).toEqual(['uploading', 'uploading'])
  })

  it('cancels a running upload on remove and drops it from the list', () => {
    const { store, calls } = harness()
    const [a] = store.add([{ file: file('a') }], dest, 'keep_both')
    store.remove(a!)
    expect(calls).toContain('cancel a')
    expect(store.getSnapshot().items).toHaveLength(0)
  })

  it('pauses and resumes everything', () => {
    const { store, status } = harness(3)
    store.add([{ file: file('a') }, { file: file('b') }], dest, 'keep_both')
    store.pauseAll()
    expect([status('a'), status('b')]).toEqual(['paused', 'paused'])
    store.resumeAll()
    expect([status('a'), status('b')]).toEqual(['uploading', 'uploading'])
  })

  it('notifies on completion and clears finished items', () => {
    const { store, cbs } = harness()
    const done = vi.fn()
    store.onComplete(done)
    store.add([{ file: file('a') }], dest, 'replace')
    cbs.get('a')!.onSuccess()
    expect(done).toHaveBeenCalledWith(expect.objectContaining({ name: 'a', conflict: 'replace' }))
    store.clearFinished()
    expect(store.getSnapshot().items).toHaveLength(0)
  })

  it('keeps the folder sub-path for folder uploads', () => {
    const { store } = harness()
    store.add([{ file: file('a'), relativePath: 'Plans/L1' }], dest, 'keep_both')
    expect(store.getSnapshot().items[0]!.relativePath).toBe('Plans/L1')
  })

  it('resolves the conflict prompt', async () => {
    const { store } = harness()
    const p = store.askConflict(['a.pdf'])
    expect(store.getSnapshot().prompt?.names).toEqual(['a.pdf'])
    store.answerConflict('skip')
    await expect(p).resolves.toBe('skip')
    expect(store.getSnapshot().prompt).toBeNull()
  })

  it('notifies subscribers and keeps snapshots stable between changes', () => {
    const { store } = harness()
    const fn = vi.fn()
    const off = store.subscribe(fn)
    const a = store.getSnapshot()
    expect(store.getSnapshot()).toBe(a)
    store.add([{ file: file('a') }], dest, 'keep_both')
    expect(fn).toHaveBeenCalled()
    off()
  })
})

describe('upload store clear', () => {
  it('cancels unfinished uploads and empties the queue', () => {
    const { store, calls } = harness(1)
    store.add([{ file: file('a') }, { file: file('b') }], dest, 'keep_both')
    store.clear()
    expect(calls).toContain('cancel a')
    expect(store.getSnapshot().items).toEqual([])
  })
})
