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

export function describe(err: Error): string {
  const res = (err as { originalResponse?: { getStatus(): number; getBody(): string } | null }).originalResponse
  if (res) {
    const status = res.getStatus()
    let p: { detail?: string; metadata?: { rule?: string } } = {}
    try {
      p = JSON.parse(res.getBody()) as typeof p
    } catch {
      /* not JSON */
    }
    // The server's own reason names the limit or the blocked type, so prefer it.
    if (status === 404) return 'This link is no longer available.'
    if (p.detail) return p.detail
    if (p.metadata?.rule === 'extension_not_allowed') return 'This type of file is not allowed here.'
    if (status === 413) return 'That file is larger than this link allows.'
    if (status === 507) return 'The server is out of storage space. Try again later.'
    if (status === 429) return 'Too many uploads. Try again in a moment.'
    if (status >= 400 && status < 500) return 'That file could not be accepted.'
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
