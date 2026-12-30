// SPDX-License-Identifier: AGPL-3.0-only

import { ApiError } from '../../api/client'
import { previewUrl, type Node } from '../files/format'

/** What every viewer receives. */
export interface ViewerProps {
  node: Node
  projectId: string
  /** Same-origin URL of the file's bytes. */
  url: string
}

/**
 * The preview endpoint, so that looking at a file is not logged as downloading it; `rev` busts the
 * browser cache when the file changed.
 */
export const sourceUrl = (id: string, rev: string) => previewUrl(id, rev)

export async function fetchBytes(url: string, signal?: AbortSignal): Promise<ArrayBuffer> {
  const res = await fetch(url, { credentials: 'include', signal })
  if (!res.ok) throw new ApiError(res.status, 'The file could not be loaded.')
  return res.arrayBuffer()
}

export const extensionOf = (name: string) => /\.([^.]+)$/.exec(name)?.[1]?.toLowerCase() ?? ''

const MB = 1_000_000

/** Largest file each viewer opens, by extension (decimal MB, like the sizes shown in the app). */
const LIMITS: Record<string, number> = {
  dxf: 50 * MB,
  stl: 150 * MB,
  obj: 50 * MB,
  step: 30 * MB,
  stp: 30 * MB,
  iges: 30 * MB,
  igs: 30 * MB,
  ifc: 100 * MB,
  dwf: 50 * MB,
  dwfx: 50 * MB,
}

export const sizeLimit = (name: string): number | undefined => LIMITS[extensionOf(name)]
