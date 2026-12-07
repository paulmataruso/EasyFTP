// SPDX-License-Identifier: AGPL-3.0-only

import { Upload, type HttpRequest } from 'tus-js-client'
import { queryClient } from '../../queryClient'
import { sessionQuery } from '../../session'
import { messageForCode, ruleOf } from './api'
import { uploads, type DriverFactory, type UploadItem } from './uploadStore'

const ENDPOINT = '/uploads/'

function problemMessage(body: string | undefined): string | undefined {
  if (!body) return undefined
  try {
    const p = JSON.parse(body) as { code?: string; detail?: string; title?: string; metadata?: Record<string, unknown> }
    return messageForCode(p.code, p.detail ?? p.title, ruleOf(p))
  } catch {
    return undefined
  }
}

/**
 * Resume key. tus-js-client's default (name, type, size, mtime, endpoint) ignores where the file is going, so the
 * same file sent to another folder would resume the first upload and land in the old folder. Include the destination.
 */
export function uploadFingerprint(item: UploadItem, file: File, endpoint: string): string {
  return ['easyftp', endpoint, item.dest.projectId, item.dest.parentId ?? '', item.conflict, item.relativePath ?? '', file.name, file.type, file.size, file.lastModified].join('|')
}

/** tus 1.0 uploads to /uploads/ with the session cookie and X-CSRF-Token (api.md section 3). */
export const tusDriver: DriverFactory = (item, file, cb) => {
  const cfg = queryClient.getQueryData<{ chunk_size_bytes?: number; tus_endpoint?: string }>(['upload-config'])
  const metadata: Record<string, string> = {
    project_id: item.dest.projectId,
    parent_node_id: item.dest.parentId ?? '',
    filename: item.name,
    conflict: item.conflict,
  }
  if (item.relativePath) metadata.relative_path = item.relativePath
  if (file.lastModified) metadata.client_mtime = new Date(file.lastModified).toISOString()

  const endpoint = cfg?.tus_endpoint ?? ENDPOINT
  const upload = new Upload(file, {
    endpoint,
    chunkSize: cfg?.chunk_size_bytes && cfg.chunk_size_bytes > 0 ? cfg.chunk_size_bytes : 32 * 1024 * 1024,
    retryDelays: [0, 1000, 3000, 5000],
    removeFingerprintOnSuccess: true,
    fingerprint: async (f) => uploadFingerprint(item, f as File, endpoint),
    metadata,
    onBeforeRequest: (req: HttpRequest) => {
      const csrf = queryClient.getQueryData(sessionQuery.queryKey)?.csrf_token
      if (csrf) req.setHeader('X-CSRF-Token', csrf)
    },
    onProgress: (loaded) => cb.onProgress(loaded),
    onSuccess: () => cb.onSuccess(),
    onError: (err) => {
      const res = (err as { originalResponse?: { getBody(): string } | null }).originalResponse
      if (!res) return cb.onError('The connection was lost.', true)
      cb.onError(problemMessage(res.getBody()) ?? 'The upload failed.', false)
    },
  })
  return {
    start: () => upload.start(),
    pause: () => void upload.abort(),
    cancel: () => void upload.abort(true).catch(() => undefined),
  }
}

uploads.setDriverFactory(tusDriver)
