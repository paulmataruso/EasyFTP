// SPDX-License-Identifier: AGPL-3.0-only

import { describe, expect, it } from 'vitest'
import { describe as describeUploadError } from './shareUpload'

const fail = (status: number, body: unknown) =>
  Object.assign(new Error('tus'), { originalResponse: { getStatus: () => status, getBody: () => (typeof body === 'string' ? body : JSON.stringify(body)) } })

describe('public upload errors', () => {
  it('shows the server reason for a 400 instead of the connection message', () => {
    expect(describeUploadError(fail(400, { code: 'name_invalid', detail: 'Files of type .exe are not allowed here.' }))).toBe('Files of type .exe are not allowed here.')
  })
  it('names a blocked file type from the rule when there is no detail', () => {
    expect(describeUploadError(fail(400, { code: 'name_invalid', metadata: { rule: 'extension_not_allowed' } }))).toBe('This type of file is not allowed here.')
  })
  it('covers storage and a bare 4xx', () => {
    expect(describeUploadError(fail(507, ''))).toMatch(/out of storage/)
    expect(describeUploadError(fail(400, ''))).toBe('That file could not be accepted.')
  })
  it('keeps the connection message when there was no response', () => {
    expect(describeUploadError(new Error('network'))).toMatch(/Check your connection/)
  })
})
