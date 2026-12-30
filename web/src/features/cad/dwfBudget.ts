// SPDX-License-Identifier: AGPL-3.0-only

// Decompression limit for DWF and DWFx. dwf-viewer inflates ZIP entries (and the zlib streams
// inside W3D models) on the main thread with no cap, so a few kilobytes can expand to gigabytes
// and take the tab down. All of its inflating goes through BrowserInflateProvider.inflateRaw.

import { BrowserInflateProvider, looksLikeZip, ZipPackage } from 'dwf-viewer'

/** Most bytes one DWF/DWFx may expand to, over all its streams together. */
export const DWF_INFLATE_BUDGET = 300_000_000

export class DwfTooLargeError extends Error {
  constructor() {
    super('The file expands to more data than can be previewed.')
  }
}

export interface InflateBudget {
  limit: number
  used: number
  exceeded: boolean
}

export const inflateBudget = (limit = DWF_INFLATE_BUDGET): InflateBudget => ({ limit, used: 0, exceeded: false })

function charge(budget: InflateBudget, bytes: number) {
  budget.used += bytes
  if (budget.used > budget.limit) budget.exceeded = true
  if (budget.exceeded) throw new DwfTooLargeError()
}

/** Inflates chunk by chunk and stops as soon as the budget is spent, whatever size the archive declares. */
async function inflateWithin(data: Uint8Array, format: CompressionFormat, budget: InflateBudget) {
  charge(budget, 0)
  const reader = new Response(data as BufferSource).body!.pipeThrough(new DecompressionStream(format)).getReader()
  const chunks: Uint8Array[] = []
  let size = 0
  for (;;) {
    const { done, value } = await reader.read()
    if (done) break
    try {
      charge(budget, value.byteLength)
    } catch (error) {
      void reader.cancel().catch(() => {})
      throw error
    }
    chunks.push(value)
    size += value.byteLength
  }
  const out = new Uint8Array(size)
  let at = 0
  for (const chunk of chunks) {
    out.set(chunk, at)
    at += chunk.byteLength
  }
  return out
}

/** Same behaviour as BrowserInflateProvider (raw deflate, then zlib), within the budget. */
const budgetedInflater = (budget: InflateBudget) => ({
  async inflateRaw(data: Uint8Array): Promise<Uint8Array> {
    try {
      return await inflateWithin(data, 'deflate-raw', budget)
    } catch (rawError) {
      if (budget.exceeded) throw rawError
      try {
        return await inflateWithin(data, 'deflate', budget)
      } catch (error) {
        throw budget.exceeded ? error : rawError
      }
    }
  },
})

/**
 * Reads every ZIP entry once, with dwf-viewer's own parser, throwing DwfTooLargeError when together
 * they exceed the budget. The output is discarded entry by entry.
 */
export async function checkDwfBudget(bytes: Uint8Array, limit = DWF_INFLATE_BUDGET) {
  if (!looksLikeZip(bytes)) return // Text streams are not compressed.
  const budget = inflateBudget(limit)
  const zip = ZipPackage.open(bytes, budgetedInflater(budget))
  // The reader caches by name; entries may share one, and each has to be measured.
  const { cache } = zip as unknown as { cache: Map<string, Uint8Array> }
  for (const entry of zip.entries) {
    try {
      const out = await zip.read(entry)
      // Stored entries bypass the inflater (and may overlap each other).
      if (entry.compressionMethod !== 8) charge(budget, out.byteLength)
    } catch (error) {
      // A damaged entry is dwf-viewer's to report.
      if (budget.exceeded) throw error instanceof DwfTooLargeError ? error : new DwfTooLargeError()
    }
    cache.clear()
  }
}

const unlimited = BrowserInflateProvider.prototype.inflateRaw

/** Applies the budget to everything dwf-viewer inflates until the returned function is called. */
export function limitInflation(budget: InflateBudget): () => void {
  BrowserInflateProvider.prototype.inflateRaw = budgetedInflater(budget).inflateRaw
  return () => {
    BrowserInflateProvider.prototype.inflateRaw = unlimited
  }
}
