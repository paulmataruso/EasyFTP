// SPDX-License-Identifier: AGPL-3.0-only
import { BrowserInflateProvider } from 'dwf-viewer'
import { describe, expect, it } from 'vitest'
import { checkDwfBudget, DwfTooLargeError, inflateBudget, limitInflation } from './dwfBudget'

const deflate = async (data: Uint8Array) =>
  new Uint8Array(await new Response(new Response(data as BufferSource).body!.pipeThrough(new CompressionStream('deflate-raw'))).arrayBuffer())

/** Little-endian record: [offset, width in bytes, value]. */
function record(length: number, fields: [number, 2 | 4, number][]) {
  const bytes = new Uint8Array(length)
  const view = new DataView(bytes.buffer)
  for (const [at, width, value] of fields) {
    if (width === 2) view.setUint16(at, value, true)
    else view.setUint32(at, value, true)
  }
  return bytes
}

const join = (parts: Uint8Array[]) => {
  const out = new Uint8Array(parts.reduce((n, p) => n + p.length, 0))
  let at = 0
  for (const part of parts) {
    out.set(part, at)
    at += part.length
  }
  return out
}

/** A ZIP of deflated entries whose central directory declares `declared` bytes (0 = unknown). */
async function zip(entries: Uint8Array[], declared = 0) {
  const locals: Uint8Array[] = []
  const central: Uint8Array[] = []
  let offset = 0
  for (const [i, data] of entries.entries()) {
    const name = new TextEncoder().encode(`e${i}`)
    const body = await deflate(data)
    const local = record(30, [[0, 4, 0x04034b50], [8, 2, 8], [26, 2, name.length]])
    const entry = record(46, [[0, 4, 0x02014b50], [10, 2, 8], [20, 4, body.length], [24, 4, declared], [28, 2, name.length], [42, 4, offset]])
    locals.push(local, name, body)
    central.push(entry, name)
    offset += local.length + name.length + body.length
  }
  const size = central.reduce((n, b) => n + b.length, 0)
  const end = record(22, [[0, 4, 0x06054b50], [10, 2, entries.length], [12, 4, size], [16, 4, offset]])
  return join([...locals, ...central, end])
}

const MB = new Uint8Array(1_000_000)

describe('DWF decompression budget', () => {
  it('passes an archive within the budget', async () => {
    await expect(checkDwfBudget(await zip([MB, MB]), 2_000_000)).resolves.toBeUndefined()
  })

  it('counts all entries together, whatever size they declare', async () => {
    for (const declared of [0, 10]) await expect(checkDwfBudget(await zip([MB, MB, MB], declared), 2_500_000)).rejects.toBeInstanceOf(DwfTooLargeError)
  })

  it('limits the viewer’s own inflater until restored', async () => {
    const data = await deflate(MB)
    const budget = inflateBudget(500_000)
    const original = BrowserInflateProvider.prototype.inflateRaw
    const restore = limitInflation(budget)
    await expect(new BrowserInflateProvider().inflateRaw(data)).rejects.toBeInstanceOf(DwfTooLargeError)
    expect(budget.exceeded).toBe(true)
    restore()
    expect(BrowserInflateProvider.prototype.inflateRaw).toBe(original)
  })
})
