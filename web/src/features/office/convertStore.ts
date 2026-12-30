// SPDX-License-Identifier: AGPL-3.0-only

// Conversions run in the worker. They are followed here, outside any page, so that the
// notice and the result still arrive after the person moves to another folder. They
// belong to one signed-in person: resetConversions() drops them when that changes.

import type { QueryClient } from '@tanstack/react-query'
import { useSyncExternalStore } from 'react'
import { ApiError } from '../../api/client'
import type { ToastApi } from '../../components/ui'
import { notifySessionExpired } from '../../sessionExpiry'
import { errorMessage, keys } from '../files/api'
import { fetchConversion, startConvert, type ConversionJob } from './api'

/** Targets being made, by source node id. */
let pending: Readonly<Record<string, readonly string[]>> = {}
const listeners = new Set<() => void>()
/** Aborted and replaced on reset; work started under an aborted one says and does nothing more. */
let session = new AbortController()
let owner: string | null = null
/** Every notice shown for the current person, so none of their file names stays on screen. */
const notices = new Map<number, ToastApi>()

export function resetConversions() {
  session.abort()
  session = new AbortController()
  owner = null
  notices.forEach((notify, id) => notify.dismiss(id))
  notices.clear()
  pending = {}
  listeners.forEach((l) => l())
}

/** Says who is signed in; anything left over from someone else is dropped. */
export function claimConversions(userId: string) {
  if (owner !== null && owner !== userId) resetConversions()
  owner = userId
}

function set(nodeId: string, targets: readonly string[]) {
  const next = { ...pending }
  if (targets.length) next[nodeId] = targets
  else delete next[nodeId]
  pending = next
  listeners.forEach((l) => l())
}
const add = (nodeId: string, target: string) => set(nodeId, [...(pending[nodeId] ?? []), target])
const drop = (nodeId: string, target: string) => set(nodeId, (pending[nodeId] ?? []).filter((t) => t !== target))

const subscribe = (l: () => void) => {
  listeners.add(l)
  return () => listeners.delete(l)
}
const snapshot = () => pending
export const usePendingConversions = () => useSyncExternalStore(subscribe, snapshot)

const FAILURE: Record<string, string> = {
  conversion_failed: 'The file could not be converted. It may be damaged or password protected.',
  invalid_image: 'The image could not be read.',
  too_large: 'The file is too large to convert.',
  not_permitted: 'You no longer have permission to do this.',
  quota_exceeded: 'The project is out of storage space.',
  source_missing: 'The original file is no longer there.',
  quarantined: 'The virus scan found a threat in the file.',
  scan_pending: 'The file is still being checked for viruses.',
  convert_unsupported: 'This file can’t be converted to that format.',
  name_invalid: 'The new file name is not allowed here.',
  disk_full: 'The server is out of storage space.',
}

export function conversionError(e: unknown): string {
  if (e instanceof ApiError) {
    if (e.code === 'conversion_queue_full') return 'Too many conversions are waiting. Try again in a moment.'
    if (e.code === 'convert_unsupported') return FAILURE.convert_unsupported!
  }
  return errorMessage(e)
}

export const POLL_LIMIT_MS = 15 * 60_000
/** Resolves after `ms`, or at once (clearing the timer) when the signal aborts. */
const sleep = (ms: number, signal: AbortSignal) =>
  new Promise<void>((resolve) => {
    const done = () => {
      clearTimeout(timer)
      signal.removeEventListener('abort', done)
      resolve()
    }
    const timer = setTimeout(done, ms)
    signal.addEventListener('abort', done)
    if (signal.aborted) done()
  })

async function follow(job: ConversionJob, signal: AbortSignal): Promise<ConversionJob> {
  const end = Date.now() + POLL_LIMIT_MS
  let wait = 600
  let misses = 0
  while (job.status === 'queued' || job.status === 'running') {
    if (Date.now() > end) return job
    await sleep(wait, signal)
    if (signal.aborted) return job
    wait = wait < 1500 ? 1500 : Math.min(wait + 500, 5000)
    try {
      job = await fetchConversion(job.id)
      misses = 0
    } catch (e) {
      // A dropped connection or a busy server is worth another try; anything else is final.
      const transient = !(e instanceof ApiError) || e.status >= 500 || e.status === 429
      if (!transient || ++misses >= 5) throw e
    }
  }
  return job
}

export async function startConversion(
  node: { id: string; name: string; project_id: string },
  target: string,
  { notify, qc }: { notify: ToastApi; qc: QueryClient },
): Promise<void> {
  const format = target.toUpperCase()
  const { signal } = session
  const say = (options: Parameters<ToastApi['show']>[0]) => {
    const id = notify.show(options)
    notices.set(id, notify)
    return id
  }
  if (pending[node.id]?.includes(target)) {
    say({ message: `${node.name} is already being converted to ${format}.`, icon: 'info' })
    return
  }
  add(node.id, target)
  const busy = say({ message: `Converting ${node.name} to ${format}…`, icon: 'loader', duration: 0 })
  try {
    const started = await startConvert(node.id, target)
    if (signal.aborted) return
    const job = await follow(started, signal)
    if (signal.aborted) return
    if (job.status === 'succeeded') {
      void qc.invalidateQueries({ queryKey: keys.nodesAll(node.project_id) })
      void qc.invalidateQueries({ queryKey: ['recent'] })
      say({ message: `Converted ${node.name} to ${format}. The new file is in the same folder.` })
    } else if (job.status === 'failed') {
      say({ message: `Couldn’t convert ${node.name}. ${FAILURE[job.error_code ?? ''] ?? FAILURE.conversion_failed}`, icon: 'triangle-alert', duration: 10_000 })
    } else {
      say({ message: `Still converting ${node.name}. The new file will appear in the folder when it is ready.`, icon: 'info' })
    }
  } catch (e) {
    // An answer for someone who has since left must not touch whoever is here now.
    if (signal.aborted) return
    if (e instanceof ApiError && e.status === 401 && e.code === 'unauthenticated') {
      resetConversions()
      notifySessionExpired(e)
      return
    }
    say({ message: `Couldn’t convert ${node.name}. ${conversionError(e)}`, icon: 'triangle-alert', duration: 10_000 })
  } finally {
    // After a reset the notices are already gone and `pending` belongs to someone else.
    if (!signal.aborted) {
      notify.dismiss(busy)
      notices.delete(busy)
      drop(node.id, target)
    }
  }
}
