// SPDX-License-Identifier: AGPL-3.0-only

import { describe, expect, it } from 'vitest'
import { DecryptError, decryptContainer, parseKey, safeFileName } from './decrypt'
import { empty, multi } from './fixtures'

const keyOf = (text: string) => parseKey(`#k=${text}`)!
const run = (bytes: Uint8Array<ArrayBuffer>, key: string) => decryptContainer(new Blob([bytes]), keyOf(key))
const plain = async (parts: Blob[]) => new Uint8Array(await new Blob(parts).arrayBuffer())
/** A copy with one byte changed. */
const flip = (b: Uint8Array<ArrayBuffer>, at: number) => {
  const c = b.slice()
  c[at] = c[at]! ^ 1
  return c
}

describe('decryptContainer against the Go format', () => {
  it('opens a file of more than one chunk, with its name and type', async () => {
    const { blob, key } = multi()
    const seen: number[] = []
    const out = await decryptContainer(new Blob([blob]), keyOf(key), (p) => seen.push(p))
    expect(out).toMatchObject({ name: 'sample señor.bin', type: 'application/octet-stream', size: (1 << 20) + 1234 })
    expect(out.parts.map((p) => p.size)).toEqual([1 << 20, 1234])
    expect(seen).toEqual([0.5, 1])
    const got = await plain(out.parts)
    expect(got.every((v, i) => v === i % 251)).toBe(true)
  })

  it('opens an empty file', async () => {
    const { blob, key } = empty()
    const out = await run(blob, key)
    expect(out).toMatchObject({ name: 'empty.txt', type: 'text/plain', size: 0 })
    expect((await plain(out.parts)).length).toBe(0)
  })

  it('refuses a damaged, truncated, extended or wrongly keyed container', async () => {
    const { blob, key } = multi()
    const header = 32
    const bad: [string, Uint8Array<ArrayBuffer>][] = [
      ['magic', flip(blob, 0)],
      ['version', flip(blob, 7)],
      ['nonce prefix', flip(blob, 12)],
      ['size', flip(blob, 23)],
      ['metadata', flip(blob, header + 1)],
      ['first chunk', flip(blob, 1000)],
      ['last tag', flip(blob, blob.length - 1)],
      ['one byte short', blob.slice(0, -1)],
      ['last chunk dropped', blob.slice(0, -(1234 + 16))],
      ['trailing byte', new Uint8Array([...blob, 0])],
      ['header only', blob.slice(0, header)],
    ]
    for (const [what, bytes] of bad) await expect(run(bytes, key), what).rejects.toThrow(DecryptError)
    await expect(run(blob, 'A'.repeat(43))).rejects.toThrow(DecryptError)
    const small = empty()
    await expect(run(small.blob.slice(0, -16), small.key)).rejects.toThrow(DecryptError)
  })
})

describe('link key and file name', () => {
  it('accepts only #k= and 43 base64url characters', () => {
    expect(parseKey(`#k=${'A'.repeat(43)}`)).toHaveLength(32)
    expect(parseKey(`k=${'-_'.repeat(21)}A`)).toHaveLength(32)
    for (const bad of ['', '#', '#k=', `#k=${'A'.repeat(42)}`, `#k=${'A'.repeat(44)}`, `#k=${'A'.repeat(43)}=`, `#x=${'A'.repeat(43)}`, `#k=${'+'.repeat(43)}`])
      expect(parseKey(bad), bad).toBeNull()
  })

  it('makes a decrypted name safe to save', () => {
    expect(safeFileName('../../etc/passwd')).toBe('_.._etc_passwd')
    expect(safeFileName('a\u202Efdp.exe')).toBe('a_fdp.exe')
    expect(safeFileName('x<y>:"z"|?*\u0000.txt')).toBe('x_y___z_____.txt')
    expect(safeFileName(' ... ')).toBe('download')
    expect(safeFileName(`${'n'.repeat(300)}.dwg`)).toHaveLength(200)
    expect(safeFileName(`${'n'.repeat(300)}.dwg`).endsWith('.dwg')).toBe(true)
    expect(safeFileName('Plan señor (rev 2).pdf')).toBe('Plan señor (rev 2).pdf')
  })
})
