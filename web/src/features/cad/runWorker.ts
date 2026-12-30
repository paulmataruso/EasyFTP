// SPDX-License-Identifier: AGPL-3.0-only

import type { MeshPart, WorkerReply } from './parts'

/** Longest a viewer worker may run before it is terminated: small files can describe enormous geometry. */
export const WORKER_TIMEOUT_MS = 90_000

export const timeoutError = () => new Error('The file took too long to process.')

/** Sends the file to a one-shot worker (transferred, not copied) and terminates it afterwards. */
export function runWorker<R extends object>(worker: Worker, message: { buffer: ArrayBuffer } & Record<string, unknown>, signal: AbortSignal, onProgress?: (text: string) => void): Promise<R> {
  return new Promise<R>((resolve, reject) => {
    const done = () => {
      clearTimeout(timer)
      signal.removeEventListener('abort', abort)
      worker.terminate()
    }
    const abort = () => {
      done()
      reject(new DOMException('Aborted', 'AbortError'))
    }
    const timer = setTimeout(() => {
      done()
      reject(timeoutError())
    }, WORKER_TIMEOUT_MS)
    if (signal.aborted) return abort()
    signal.addEventListener('abort', abort)
    worker.onmessage = (e: MessageEvent<R | { error: string } | { progress: string }>) => {
      // Progress reports do not extend the time limit.
      if ('progress' in e.data) return onProgress?.(e.data.progress)
      done()
      if ('error' in e.data) reject(new Error(e.data.error))
      else resolve(e.data as R)
    }
    worker.onerror = (e) => {
      done()
      reject(new Error(e.message || 'The viewer could not start.'))
    }
    worker.postMessage(message, [message.buffer])
  })
}

export const noGeometry = () => new Error('The file contains no displayable geometry.')

export async function runMeshWorker(worker: Worker, message: { buffer: ArrayBuffer } & Record<string, unknown>, signal: AbortSignal): Promise<MeshPart[]> {
  const { parts } = await runWorker<Extract<WorkerReply, { parts: MeshPart[] }>>(worker, message, signal)
  if (!parts.length) throw noGeometry()
  return parts
}
