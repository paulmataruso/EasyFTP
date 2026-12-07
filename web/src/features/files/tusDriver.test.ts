// SPDX-License-Identifier: AGPL-3.0-only
import { describe, expect, it, vi } from 'vitest'

const opts: { fingerprint?: (f: File) => Promise<string> }[] = []
vi.mock('tus-js-client', () => ({
  Upload: class {
    constructor(_f: File, o: (typeof opts)[number]) {
      opts.push(o)
    }
    start() {}
    abort() {
      return Promise.resolve()
    }
  },
}))

import { tusDriver } from './tusDriver'
import type { UploadItem } from './uploadStore'

const item = (parentId: string | null): UploadItem =>
  ({ id: 'i', name: 'plan.pdf', size: 3, loaded: 0, rate: 0, status: 'waiting', conflict: 'keep_both', dest: { projectId: 'p1', parentId, label: 'x' } }) as UploadItem

describe('tus resume fingerprint', () => {
  it('differs for the same file sent to different folders', async () => {
    const file = new File(['abc'], 'plan.pdf', { type: 'application/pdf', lastModified: 1000 })
    const cb = { onProgress: () => undefined, onSuccess: () => undefined, onError: () => undefined }
    tusDriver(item('folderA'), file, cb)
    tusDriver(item('folderB'), file, cb)
    tusDriver(item('folderA'), file, cb)
    const [a, b, a2] = await Promise.all(opts.map((o) => o.fingerprint!(file)))
    expect(a).not.toEqual(b)
    expect(a).toEqual(a2)
  })
})
