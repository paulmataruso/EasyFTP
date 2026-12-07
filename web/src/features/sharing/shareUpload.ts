// SPDX-License-Identifier: AGPL-3.0-only

import * as tus from 'tus-js-client'

/** tus chunk size for share uploads (api.md §3 default). The public page cannot read /uploads/config, which needs a session. */
const CHUNK_BYTES = 32 * 1024 * 1024

export interface ShareUploadOptions {
  file: File
  token: string
  uploaderName?: string
  uploaderEmail?: string
  onProgress: (sent: number, total: number) => void
  onSuccess: () => void
  onError: (message: string) => void
}

export interface ShareUploadHandle {
  abort: () => void
}

function describe(err: Error): string {
  const res = (err as { originalResponse?: { getStatus(): number; getBody(): string } | null }).originalResponse
  if (res) {
    const status = res.getStatus()
    if (status === 404) return 'This link is no longer available.'
    if (status === 413) return 'That file is larger than this link allows.'
    if (status === 409) return 'That file could not be accepted.'
    if (status === 429) return 'Too many uploads. Try again in a moment.'
    try {
      const p = JSON.parse(res.getBody()) as { detail?: string }
      if (p.detail) return p.detail
    } catch {
      /* not JSON */
    }
  }
  return 'The upload failed. Check your connection and try again.'
}

/** Upload one file to an upload-request link. The token is the only credential (metadata `share_token`). */
export function startShareUpload(o: ShareUploadOptions): ShareUploadHandle {
  const metadata: Record<string, string> = {
    filename: o.file.name,
    filetype: o.file.type || 'application/octet-stream',
    share_token: o.token,
  }
  if (o.uploaderName) metadata.uploader_name = o.uploaderName
  if (o.uploaderEmail) metadata.uploader_email = o.uploaderEmail
  const upload = new tus.Upload(o.file, {
    endpoint: '/uploads/',
    chunkSize: CHUNK_BYTES,
    retryDelays: [0, 1000, 3000, 5000],
    metadata,
    onProgress: o.onProgress,
    onSuccess: () => o.onSuccess(),
    onError: (err) => o.onError(describe(err)),
  })
  upload.start()
  return { abort: () => void upload.abort(true) }
}
