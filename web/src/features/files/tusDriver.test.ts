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

describe('upload problem messages', () => {
  it('says a blocked file type is not allowed instead of blaming the name', async () => {
    const { messageForCode, uploadProblem } = await import('./api')
    expect(messageForCode('name_invalid', 'x', 'extension_not_allowed')).toBe('This type of file is not allowed here.')
    expect(messageForCode('name_invalid', 'x')).toMatch(/slashes/)
    expect(messageForCode('insufficient_storage')).toMatch(/out of storage/)
    expect(messageForCode('file_too_large')).toMatch(/larger than the upload limit/)
    expect(uploadProblem({ name: 'a.PDF', size: 1 }, { allowed_extensions: ['pdf'] })).toBeNull()
    expect(uploadProblem({ name: 'a.zip', size: 1 }, { allowed_extensions: ['pdf'] })).toBe('.zip files are not allowed here.')
    expect(uploadProblem({ name: 'README', size: 1 }, { denied_extensions: [''] })).toMatch(/without a file extension/)
  })
})
