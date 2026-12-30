// SPDX-License-Identifier: AGPL-3.0-only

import type { components } from '../../api/schema'

export type Node = components['schemas']['Node']
export type Permission = components['schemas']['Permission']

const UNITS = ['B', 'KB', 'MB', 'GB', 'TB']

export function formatBytes(n: number | null | undefined): string {
  if (n == null) return '—'
  let v = n
  let i = 0
  while (v >= 1000 && i < UNITS.length - 1) {
    v /= 1000
    i++
  }
  const digits = i === 0 || v >= 100 ? 0 : 1
  return `${v.toFixed(digits)} ${UNITS[i]}`
}

const dateFmt = new Intl.DateTimeFormat('en-US', { month: 'short', day: 'numeric', year: 'numeric' })
const dateTimeFmt = new Intl.DateTimeFormat('en-US', { month: 'short', day: 'numeric', year: 'numeric', hour: 'numeric', minute: '2-digit' })

export const formatDate = (iso: string | null | undefined) => (iso ? dateFmt.format(new Date(iso)) : '—')
export const formatDateTime = (iso: string | null | undefined) => (iso ? dateTimeFmt.format(new Date(iso)) : '—')

/** "Today", "Yesterday" or a date: used for grouping and short labels. */
export function dayLabel(iso: string, now = new Date()): string {
  const d = new Date(iso)
  const start = (x: Date) => new Date(x.getFullYear(), x.getMonth(), x.getDate()).getTime()
  const diff = Math.round((start(now) - start(d)) / 86_400_000)
  if (diff <= 0) return 'Today'
  if (diff === 1) return 'Yesterday'
  if (diff < 7) return 'Earlier this week'
  return 'Older'
}

export interface FileIcon {
  icon: string
  className?: string
}

const EXT: Record<string, FileIcon> = {
  pdf: { icon: 'file-text', className: 'ft-pdf' },
  doc: { icon: 'file-text', className: 'ft-doc' },
  docx: { icon: 'file-text', className: 'ft-doc' },
  txt: { icon: 'file-text', className: 'ft-text' },
  md: { icon: 'file-text', className: 'ft-text' },
  csv: { icon: 'file-spreadsheet', className: 'ft-sheet' },
  xls: { icon: 'file-spreadsheet', className: 'ft-sheet' },
  xlsx: { icon: 'file-spreadsheet', className: 'ft-sheet' },
  ppt: { icon: 'file', className: 'ft-slides' },
  pptx: { icon: 'file', className: 'ft-slides' },
  jpg: { icon: 'file-image', className: 'ft-image' },
  jpeg: { icon: 'file-image', className: 'ft-image' },
  png: { icon: 'file-image', className: 'ft-image' },
  gif: { icon: 'file-image', className: 'ft-image' },
  webp: { icon: 'file-image', className: 'ft-image' },
  svg: { icon: 'file-image', className: 'ft-image' },
  zip: { icon: 'file-archive', className: 'ft-archive' },
  '7z': { icon: 'file-archive', className: 'ft-archive' },
  gz: { icon: 'file-archive', className: 'ft-archive' },
  tar: { icon: 'file-archive', className: 'ft-archive' },
  mp4: { icon: 'file-video', className: 'ft-video' },
  mov: { icon: 'file-video', className: 'ft-video' },
  dwg: { icon: 'file-box', className: 'ft-cad' },
  dxf: { icon: 'file-box', className: 'ft-cad' },
  rvt: { icon: 'file-box', className: 'ft-cad' },
  ifc: { icon: 'file-box', className: 'ft-cad' },
}

export function iconFor(node: Pick<Node, 'kind' | 'name' | 'mime_type'>): FileIcon {
  if (node.kind === 'dir') return { icon: 'folder', className: 'icon--folder' }
  const ext = node.name.includes('.') ? node.name.split('.').pop()!.toLowerCase() : ''
  const byExt = EXT[ext]
  if (byExt) return byExt
  const m = node.mime_type ?? ''
  if (m.startsWith('image/')) return { icon: 'file-image', className: 'ft-image' }
  if (m.startsWith('video/')) return { icon: 'file-video', className: 'ft-video' }
  if (m === 'application/pdf') return EXT.pdf!
  return { icon: 'file' }
}

export function typeLabel(node: Pick<Node, 'kind' | 'name' | 'mime_type' | 'preview_kind'>): string {
  if (node.kind === 'dir') return 'Folder'
  const ext = node.name.includes('.') ? node.name.split('.').pop()!.toUpperCase() : ''
  if (node.preview_kind === 'pdf') return 'PDF document'
  if (node.preview_kind === 'image') return `${ext || 'Image'} image`
  return ext ? `${ext} file` : 'File'
}

/** The caller's effective permission on a node. */
export const allows = (node: Pick<Node, 'permissions'>, p: Permission) => node.permissions.includes(p)
export const allowsAll = (nodes: readonly Pick<Node, 'permissions'>[], p: Permission) => nodes.length > 0 && nodes.every((n) => allows(n, p))

export function canDownload(node: Node): boolean {
  return node.kind === 'file' && allows(node, 'download') && !node.download_blocked_reason && node.scan_status !== 'infected'
}

export type ScanState = 'pending' | 'infected' | 'error' | 'clean'

export function scanState(node: Pick<Node, 'scan_status' | 'download_blocked_reason'>): ScanState {
  if (node.scan_status === 'infected' || node.download_blocked_reason === 'quarantined') return 'infected'
  if (node.scan_status === 'pending' || node.download_blocked_reason === 'scan_pending') return 'pending'
  if (node.scan_status === 'error' || node.download_blocked_reason === 'scan_error') return 'error'
  return 'clean'
}

/** Route params for the file browser at a project-relative path ("/a/b" or ""). */
export function filesLink(projectId: string, path: string) {
  return { to: '/p/$projectId/files/$', params: { projectId, _splat: path.replace(/^\/+/, '') } } as const
}

export function previewLink(projectId: string, path: string) {
  return { to: '/p/$projectId/preview/$', params: { projectId, _splat: path.replace(/^\/+/, '') } } as const
}

/** The same folder inside the cross-project explorer. */
export function browseLink(projectId: string, path: string) {
  return { to: '/browse', search: { project: projectId, path: path.replace(/^\/+/, '') || undefined } } as const
}

export const parentPath = (path: string) => path.replace(/\/[^/]*$/, '')

export const contentUrl = (id: string, disposition: 'attachment' | 'inline' = 'attachment') =>
  `/api/v1/files/${id}/content${disposition === 'inline' ? '?disposition=inline' : ''}`
/** `rev` busts the browser cache when the file's current content changed (the endpoint ignores unknown query params). */
export const previewUrl = (id: string, rev?: string) => `/api/v1/files/${id}/preview${rev ? `?rev=${encodeURIComponent(rev)}` : ''}`
export const thumbnailUrl = (id: string) => `/api/v1/files/${id}/thumbnail`
/** The DXF the server converted from a DWG or DGN file. */
export const cadPreviewContentUrl = (id: string) => `/api/v1/files/${id}/cad-preview/content`
export const cadThumbnailUrl = (id: string) => `/api/v1/files/${id}/cad-info/thumbnail`

/** The server makes thumbnails for images only (PDFs and other types show their file-type icon). */
export const hasThumbnail = (n: Node) => n.kind === 'file' && canDownload(n) && n.preview_kind === 'image'
export const versionUrl = (nodeId: string, versionId: string) => `/api/v1/files/${nodeId}/versions/${versionId}/content`
