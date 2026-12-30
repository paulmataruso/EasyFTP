// SPDX-License-Identifier: AGPL-3.0-only

// Reads the "Email Encrypted" container in the browser with Web Crypto. The format is defined by
// internal/encshare/format.go (all integers big-endian); any change there needs a matching one here.
// The key and the plaintext never leave this page: nothing here logs or sends anything.

const HEADER_LEN = 32
const CHUNK = 1 << 20
const TAG = 16
const MAX_META = 64 << 10
const MAX_PLAINTEXT = 2 ** 31
const META_COUNTER = 0xffffffffffffffffn
const MAGIC = 'EFTPENC'

/** The container is damaged, truncated, extended, or the key is wrong. No output is kept. */
export class DecryptError extends Error {
  constructor() {
    super('decryption failed')
    this.name = 'DecryptError'
  }
}

export interface Decrypted {
  /** As the sender's server recorded them: untrusted text. */
  name: string
  type: string
  size: number
  /** One Blob per chunk, in order, so the browser can keep a large file out of the JS heap. */
  parts: Blob[]
}

/** The 32-byte key of a link fragment `#k=<43 base64url characters>`, or null if the fragment is anything else. */
export function parseKey(hash: string): Uint8Array<ArrayBuffer> | null {
  const m = /^#?k=([A-Za-z0-9_-]{43})$/.exec(hash)
  if (!m) return null
  const bin = atob(m[1]!.replace(/-/g, '+').replace(/_/g, '/'))
  return Uint8Array.from(bin, (c) => c.charCodeAt(0))
}

const bytes = async (blob: Blob, from: number, to: number) => new Uint8Array(await blob.slice(from, to).arrayBuffer())

export async function decryptContainer(container: Blob, rawKey: Uint8Array<ArrayBuffer>, onProgress?: (fraction: number) => void): Promise<Decrypted> {
  try {
    return await read(container, rawKey, onProgress)
  } catch {
    // One answer for every failure; the cause (and anything near the key) goes no further.
    throw new DecryptError()
  }
}

async function read(container: Blob, rawKey: Uint8Array<ArrayBuffer>, onProgress?: (fraction: number) => void): Promise<Decrypted> {
  if (container.size < HEADER_LEN) throw new DecryptError()
  const header = await bytes(container, 0, HEADER_LEN)
  const view = new DataView(header.buffer)
  const chunkSize = view.getUint32(8)
  const size64 = view.getBigUint64(16)
  const metaLen = view.getUint32(24)
  if (
    new TextDecoder().decode(header.subarray(0, 7)) !== MAGIC ||
    header[7] !== 1 ||
    chunkSize !== CHUNK ||
    size64 > BigInt(MAX_PLAINTEXT) ||
    metaLen < TAG ||
    metaLen > MAX_META ||
    view.getUint32(28) !== 0
  )
    throw new DecryptError()
  const size = Number(size64)
  const count = Math.max(1, Math.ceil(size / CHUNK))
  // The exact length is known up front: a short or a long body is refused before any work.
  if (container.size !== HEADER_LEN + metaLen + size + count * TAG) throw new DecryptError()

  const key = await crypto.subtle.importKey('raw', rawKey, { name: 'AES-GCM' }, false, ['decrypt'])
  const nonce = (counter: bigint) => {
    const n = new Uint8Array(12)
    n.set(header.subarray(12, 16))
    new DataView(n.buffer).setBigUint64(4, counter)
    return n
  }
  const aad = (tail: Uint8Array) => {
    const a = new Uint8Array(HEADER_LEN + tail.length)
    a.set(header)
    a.set(tail, HEADER_LEN)
    return a
  }
  const open = (iv: Uint8Array<ArrayBuffer>, additionalData: Uint8Array<ArrayBuffer>, data: Uint8Array<ArrayBuffer>) =>
    crypto.subtle.decrypt({ name: 'AES-GCM', iv, additionalData, tagLength: 128 }, key, data)

  let off = HEADER_LEN
  const metaPlain = await open(nonce(META_COUNTER), aad(new TextEncoder().encode('meta')), await bytes(container, off, off + metaLen))
  off += metaLen
  // Space padded to a multiple of 256; JSON.parse ignores the trailing spaces.
  const meta = JSON.parse(new TextDecoder().decode(metaPlain)) as { name?: unknown; type?: unknown }

  const parts: Blob[] = []
  for (let i = 0; i < count; i++) {
    const length = Math.min(CHUNK, size - i * CHUNK) + TAG
    const tail = new Uint8Array(9)
    new DataView(tail.buffer).setBigUint64(0, BigInt(i))
    tail[8] = i === count - 1 ? 1 : 0
    parts.push(new Blob([await open(nonce(BigInt(i)), aad(tail), await bytes(container, off, off + length))]))
    off += length
    onProgress?.((i + 1) / count)
  }
  if (off !== container.size) throw new DecryptError()
  return { name: typeof meta.name === 'string' ? meta.name : '', type: typeof meta.type === 'string' ? meta.type : '', size, parts }
}

// Path separators, characters Windows refuses, control characters and the
// invisible direction marks that can disguise an extension.
// eslint-disable-next-line no-control-regex
const UNSAFE = /[\u0000-\u001f\u007f-\u009f<>:"/\\|?*\u061c\u200b-\u200f\u2028-\u202e\u2060-\u2069\ufeff]/g

/** A decrypted name is untrusted: this is what may be offered as the download's file name. */
export function safeFileName(name: string): string {
  let out = name
    .replace(UNSAFE, '_')
    .replace(/^[.\s]+/, '')
    .replace(/[.\s]+$/, '')
  if (out.length > 200) {
    const dot = out.lastIndexOf('.')
    const ext = dot > 0 && out.length - dot <= 20 ? out.slice(dot) : ''
    out = out.slice(0, 200 - ext.length) + ext
  }
  return out || 'download'
}
