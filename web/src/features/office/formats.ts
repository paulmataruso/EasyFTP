// SPDX-License-Identifier: AGPL-3.0-only

// Which files the Office editor opens and what they convert to. Mirrors internal/office/formats.go;
// the server checks everything again.

import { allows, canDownload, previewLink, type Node } from '../files/format'

type DocumentType = 'word' | 'cell' | 'slide'

const EDITABLE: Record<DocumentType, string[]> = {
  word: ['docx', 'doc', 'odt', 'rtf', 'txt'],
  cell: ['xlsx', 'xls', 'ods', 'csv'],
  slide: ['pptx', 'ppt', 'odp'],
}
const VIEW_ONLY: Record<DocumentType, string[]> = {
  word: ['docm', 'dot', 'dotm', 'dotx', 'ott', 'fodt'],
  cell: ['xlsm', 'xlsb', 'xlt', 'xltm', 'xltx', 'ots', 'fods'],
  slide: ['pptm', 'pps', 'ppsm', 'ppsx', 'pot', 'potm', 'potx', 'otp', 'fodp'],
}
const TARGETS: Record<DocumentType, string[]> = {
  word: ['pdf', 'docx', 'odt', 'rtf', 'txt'],
  cell: ['pdf', 'xlsx', 'ods', 'csv'],
  slide: ['pdf', 'pptx', 'odp'],
}
const IMAGES = ['png', 'jpg', 'jpeg', 'gif', 'bmp', 'tif', 'tiff', 'webp']
/** Old binary formats the editor reads but cannot write: saving creates a new file in this format. */
const LEGACY: Record<string, string> = { doc: 'docx', xls: 'xlsx', ppt: 'pptx' }

export const extOf = (name: string) => (name.includes('.') ? name.split('.').pop()!.toLowerCase() : '')

/** Plain text files open in the text preview first; editing them is a separate, explicit action. */
const PREVIEW_FIRST = ['txt', 'csv']
export const opensAsPreview = (name: string) => PREVIEW_FIRST.includes(extOf(name))

function classify(name: string): { type: DocumentType; editable: boolean } | null {
  const ext = extOf(name)
  for (const type of ['word', 'cell', 'slide'] as const) {
    if (EDITABLE[type].includes(ext)) return { type, editable: true }
    if (VIEW_ONLY[type].includes(ext)) return { type, editable: false }
  }
  return null
}

export const isOfficeName = (name: string) => classify(name) !== null

export const legacyTarget = (name: string): string | undefined => LEGACY[extOf(name)]

type Openable = Pick<Node, 'kind' | 'name' | 'scan_status' | 'download_blocked_reason'> & { permissions?: Node['permissions'] }

/** An office file this person may open in the editor right now. */
export function canOpenInEditor(n: Openable): boolean {
  return !!n.permissions && isOfficeName(n.name) && canDownload(n as Node)
}

/** Saving needs upload and overwrite on top of download. */
export function canEditInEditor(n: Openable): boolean {
  return canOpenInEditor(n) && !!classify(n.name)?.editable && allows(n as Node, 'upload') && allows(n as Node, 'overwrite')
}

/** The formats this file can be converted to by this person (empty when none). */
export function convertTargets(n: Node): string[] {
  if (!canDownload(n) || !allows(n, 'upload')) return []
  const ext = extOf(n.name)
  if (IMAGES.includes(ext)) return ['pdf']
  const c = classify(n.name)
  return c ? TARGETS[c.type].filter((t) => t !== ext) : []
}

export function editorLink(projectId: string, path: string) {
  return { to: '/p/$projectId/edit/$', params: { projectId, _splat: path.replace(/^\/+/, '') } } as const
}

/** Where opening a file goes: the editor for office documents, the preview for text files and everything else. */
export function openFileLink(projectId: string, node: Openable & { path: string }) {
  return canOpenInEditor(node) && !opensAsPreview(node.name) ? editorLink(projectId, node.path) : previewLink(projectId, node.path)
}
