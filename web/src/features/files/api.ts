// SPDX-License-Identifier: AGPL-3.0-only

import { ApiError, client, unwrap } from '../../api/client'
import type { QueryClient } from '@tanstack/react-query'
import type { components } from '../../api/schema'
import { formatBytes, type Node } from './format'

export type Project = components['schemas']['MyProject']
export type NodeDetail = components['schemas']['NodeDetail']
export type NodeListing = components['schemas']['NodeListing']
export type BulkResult = components['schemas']['BulkResult']
export type BulkItemResult = components['schemas']['BulkItemResult']
export type Job = components['schemas']['Job']
export type FileVersion = components['schemas']['FileVersion']
export type TrashItem = components['schemas']['TrashItem']
export type ActivityItem = components['schemas']['ActivityItem']
export type ConflictPolicy = components['schemas']['ConflictPolicy']
export type UploadConfig = components['schemas']['UploadConfig']
export type SortKey = components['schemas']['Sort']

export const keys = {
  projects: (scope: string, q = '') => ['projects', scope, q] as const,
  // The browse dialog searches with its own page size, so it must not share the full-list key.
  projectsBrowse: (q: string) => ['projects', 'browse', q] as const,
  project: (id: string) => ['project', id] as const,
  folder: (projectId: string, path: string) => ['folder', projectId, path] as const,
  nodes: (projectId: string, parent: string | null, sort: string, order: string) => ['nodes', projectId, parent ?? 'root', sort, order] as const,
  nodesAll: (projectId: string) => ['nodes', projectId] as const,
  // Client-only: folders just deleted or moved, by id, with the time it happened.
  treeRemoved: () => ['tree-removed'] as const,
  versions: (nodeId: string) => ['versions', nodeId] as const,
  previewRev: (nodeId: string) => ['preview-rev', nodeId] as const,
  activity: (nodeId: string) => ['activity', nodeId] as const,
  recent: (projectId?: string) => ['recent', projectId ?? 'all'] as const,
  // The home page's short list. Its own key: the Recent page caches the same
  // endpoint as an infinite query, and the two cache shapes must never share a key.
  recentPreview: () => ['recent', 'all', 'preview'] as const,
  starred: () => ['starred'] as const,
  trash: () => ['trash'] as const,
  uploadConfig: () => ['upload-config'] as const,
}

export const fetchProjects = async (scope: 'mine' | 'all', q?: string, cursor?: string, limit = 100) =>
  unwrap(await client.GET('/projects', { params: { query: { scope, q: q || undefined, cursor, limit } } }))

const MAX_PROJECT_PAGES = 20

/** Every project in the scope: follows next_cursor (100 per page) up to a sane cap. The API has no pinned filter. */
export async function fetchAllProjects(scope: 'mine' | 'all') {
  const items: Project[] = []
  let cursor: string | undefined
  for (let page = 0; page < MAX_PROJECT_PAGES; page++) {
    const res = await fetchProjects(scope, undefined, cursor)
    items.push(...res.items)
    if (!res.next_cursor) break
    cursor = res.next_cursor
  }
  return { items, next_cursor: null }
}

export const fetchProject = async (projectId: string) => unwrap(await client.GET('/projects/{project_id}', { params: { path: { project_id: projectId } } }))

export const fetchNodeByPath = async (projectId: string, path: string) =>
  unwrap(await client.GET('/projects/{project_id}/nodes/by-path', { params: { path: { project_id: projectId }, query: { path } } }))

export const fetchNodes = async (projectId: string, parentId: string | null, sort: SortKey, order: 'asc' | 'desc', cursor?: string) =>
  unwrap(
    await client.GET('/projects/{project_id}/nodes', {
      params: { path: { project_id: projectId }, query: { parent_id: parentId ?? undefined, sort, order, cursor, limit: 200 } },
    }),
  )

/** The sub-folders of one folder, for the folder tree. The server lists folders first, so stop at the first file. */
export async function fetchFolders(projectId: string, parentId: string | null) {
  const folders: Node[] = []
  let cursor: string | undefined
  do {
    const res = await fetchNodes(projectId, parentId, 'name', 'asc', cursor)
    folders.push(...res.items.filter((n) => n.kind === 'dir'))
    cursor = res.items[res.items.length - 1]?.kind === 'dir' ? (res.next_cursor ?? undefined) : undefined
  } while (cursor)
  return folders
}

/**
 * Drops the tree's cached children of folders that are being deleted or moved (and of everything under them),
 * so that refreshing the listings does not ask the server for a folder that is no longer there.
 * Removing alone is not enough: a branch that is still on screen would re-create its query, so the
 * folders are also marked for the tree (see FolderTree) until a newer listing shows them again.
 */
export function forgetTreeFolders(qc: QueryClient, ids: readonly string[]) {
  const gone = new Set<unknown>(ids)
  const isTree = (key: readonly unknown[]) => key[0] === 'nodes' && key[5] === 'tree'
  const cached = qc.getQueriesData<Node[]>({ predicate: (q) => isTree(q.queryKey) })
  for (let size = 0; size !== gone.size; ) {
    size = gone.size
    for (const [key, children] of cached) if (gone.has(key[2])) children?.forEach((c) => gone.add(c.id))
  }
  const at = Date.now()
  qc.setQueryData<Record<string, number>>(keys.treeRemoved(), (prev) => ({ ...prev, ...Object.fromEntries([...gone].map((id) => [String(id), at])) }))
  qc.removeQueries({ predicate: (q) => isTree(q.queryKey) && gone.has(q.queryKey[2]) })
}

export const fetchUploadConfig = async () => unwrap(await client.GET('/uploads/config'))

/** What the file browser, the New menu and the drop target all need to know about the open folder. */
export interface FolderContext {
  projectId: string
  projectName: string
  /** null = project root. */
  folderId: string | null
  name: string
  path: string
  permissions: readonly string[]
  /** Ancestors, root first, each with the path to open it. */
  crumbs: { id: string | null; name: string; path: string }[]
  node: NodeDetail | null
}

export async function fetchFolderContext(projectId: string, path: string): Promise<FolderContext> {
  if (path === '' || path === '/') {
    const p = await fetchProject(projectId)
    return { projectId, projectName: p.name, folderId: null, name: p.name, path: '', permissions: p.permissions, crumbs: [], node: null }
  }
  const n = await fetchNodeByPath(projectId, path)
  if (n.kind !== 'dir') throw new ApiError(404, 'Not a folder', 'not_found')
  let acc = ''
  const crumbs = [
    { id: null, name: n.project.name, path: '' },
    ...n.breadcrumbs.map((c) => {
      acc += `/${c.name}`
      return { id: c.id, name: c.name, path: acc }
    }),
  ]
  return { projectId, projectName: n.project.name, folderId: n.id, name: n.name, path: n.path, permissions: n.permissions, crumbs, node: n }
}

/** Looks like a conflict, quota or permission message a person can act on. */
export function messageForCode(code: string | undefined, fallback = 'Something went wrong. Try again.', rule?: string): string {
  switch (code) {
    case 'name_conflict':
      return 'An item with that name already exists.'
    case 'name_invalid':
      // The server uses this code for a blocked file type too, which is not about slashes or reserved names.
      if (rule === 'extension_not_allowed') return 'This type of file is not allowed here.'
      return 'That name is not allowed. Avoid slashes and reserved names.'
    case 'not_found':
      return 'That item is no longer available.'
    case 'quota_exceeded':
      return 'The project is out of storage space.'
    case 'file_too_large':
      return 'The file is larger than the upload limit.'
    case 'insufficient_storage':
      return 'The server is out of storage space. Try again later or ask your administrator.'
    case 'restore_parent_missing':
      return 'The original folder no longer exists.'
    case 'scan_pending':
      return 'The file is still being checked for viruses.'
    case 'scan_error':
      return 'The virus check did not finish, so the file is held.'
    case 'quarantined':
      return 'The virus scan found a threat. The file cannot be downloaded.'
    case 'audit_unavailable':
      return 'Temporarily unavailable. Try again in a moment.'
    default:
      return fallback
  }
}

/** The `metadata.rule` of a problem, which says which rule of the code was broken. */
export const ruleOf = (p: { metadata?: Record<string, unknown> } | undefined): string | undefined =>
  typeof p?.metadata?.rule === 'string' ? p.metadata.rule : undefined

/** Why a file can't be uploaded under the server's rules, or null. Mirrors the server's check so people hear it before the upload starts. */
export function uploadProblem(file: { name: string; size: number }, cfg: { denied_extensions?: string[]; allowed_extensions?: string[]; max_upload_bytes?: number | null } | null | undefined): string | null {
  if (!cfg) return null
  const dot = file.name.lastIndexOf('.')
  const ext = dot >= 0 ? file.name.slice(dot + 1).toLowerCase() : ''
  const norm = (l?: string[]) => (l ?? []).map((x) => x.toLowerCase().replace(/^\./, ''))
  const denied = norm(cfg.denied_extensions)
  const allowed = norm(cfg.allowed_extensions)
  const what = ext ? `.${ext} files are` : 'Files without a file extension are'
  if (denied.includes(ext) || (allowed.length > 0 && !allowed.includes(ext))) return `${what} not allowed here.`
  if (cfg.max_upload_bytes != null && file.size > cfg.max_upload_bytes) return `Larger than the ${formatBytes(cfg.max_upload_bytes)} upload limit.`
  return null
}

export function errorMessage(e: unknown): string {
  if (e instanceof ApiError) {
    if (e.status === 503) return messageForCode('audit_unavailable')
    // The server says exactly what is wrong with a name (for example its length); prefer that to the generic text.
    if (e.code === 'name_invalid' && e.problem?.detail && ruleOf(e.problem) !== 'extension_not_allowed') return e.problem.detail
    return messageForCode(e.code, e.message || undefined, ruleOf(e.problem))
  }
  return e instanceof Error && e.message ? e.message : 'Something went wrong. Try again.'
}

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms))

/** Bulk endpoints answer 200 with results, or 202 with a Job to poll. Returns the final per-item results. */
export async function settleBulk(res: { data?: unknown; response: Response; error?: unknown }, pollMs = 1500): Promise<BulkResult> {
  const body = unwrap(res as { data?: BulkResult | Job; response: Response })
  if (res.response.status !== 202) return body as BulkResult
  let job = body as Job
  let first = true
  for (;;) {
    if (job.state === 'succeeded') return job.result ?? { correlation_id: job.id, results: [] }
    if (job.state === 'failed' || job.state === 'cancelled') throw new ApiError(500, job.error ?? 'The operation did not finish.', 'job_failed')
    await sleep(first ? 600 : pollMs)
    first = false
    job = unwrap(await client.GET('/jobs/{job_id}', { params: { path: { job_id: job.id } } }))
  }
}

export interface BulkSummary {
  ok: number
  failed: number
  message: string
}

export function summarize(result: BulkResult, verb: string, total = result.results.length): BulkSummary {
  const ok = result.results.filter((r) => r.status === 'ok').length
  const bad = result.results.filter((r) => r.status === 'failed')
  const skipped = result.results.filter((r) => r.status === 'skipped').length
  const noun = (n: number) => (n === 1 ? 'item' : 'items')
  let message = `${verb} ${ok} ${noun(ok)}`
  if (bad.length > 0) {
    const reason = messageForCode(bad[0]?.code, '')
    message = `${ok} of ${total} ${noun(total)} ${verb.toLowerCase()}. ${bad.length} failed${reason ? `: ${reason}` : '.'}`
  } else if (skipped > 0) message += `, ${skipped} skipped`
  return { ok, failed: bad.length, message: bad.length > 0 ? message : `${message}.` }
}

export const nodeApi = {
  rename: async (id: string, name: string): Promise<Node> =>
    unwrap(await client.POST('/nodes/{node_id}/rename', { params: { path: { node_id: id } }, body: { name } })),
  createFolder: async (projectId: string, parentId: string | null, name: string): Promise<Node> =>
    unwrap(await client.POST('/projects/{project_id}/folders', { params: { path: { project_id: projectId } }, body: { parent_node_id: parentId, name } })),
  remove: async (ids: string[]) => settleBulk(await client.POST('/node-operations/delete', { body: { node_ids: ids } })),
  move: async (ids: string[], destinationId: string | null, projectId?: string) =>
    settleBulk(await client.POST('/node-operations/move', { body: { node_ids: ids, destination_folder_id: destinationId, destination_project_id: projectId, conflict: 'fail' } })),
  copy: async (ids: string[], destinationId: string | null, projectId?: string) =>
    settleBulk(await client.POST('/node-operations/copy', { body: { node_ids: ids, destination_folder_id: destinationId, destination_project_id: projectId, conflict: 'keep_both' } })),
  star: async (id: string, on: boolean) => {
    const res = on
      ? await client.PUT('/nodes/{node_id}/star', { params: { path: { node_id: id } } })
      : await client.DELETE('/nodes/{node_id}/star', { params: { path: { node_id: id } } })
    unwrap(res)
  },
}
