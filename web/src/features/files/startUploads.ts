// SPDX-License-Identifier: AGPL-3.0-only

import { client, unwrap } from '../../api/client'
import { queryClient } from '../../queryClient'
import { fetchUploadConfig, keys, uploadProblem, type ConflictPolicy } from './api'
import { uploads, type UploadDest, type UploadEntry } from './uploadStore'

/**
 * Checks for name conflicts, asks what to do when the server's policy is "prompt", then queues the uploads.
 * Returns the number of files queued.
 */
export async function startUploads(allEntries: UploadEntry[], dest: UploadDest): Promise<number> {
  if (allEntries.length === 0) return 0
  const config = await queryClient.fetchQuery({ queryKey: keys.uploadConfig(), queryFn: fetchUploadConfig, staleTime: 5 * 60_000 }).catch(() => null)
  // Refuse blocked file types and oversize files up front, with the reason shown in the upload panel.
  const rejected: { entry: UploadEntry; message: string }[] = []
  const entries: UploadEntry[] = []
  for (const e of allEntries) {
    const why = uploadProblem(e.file, config)
    if (why) rejected.push({ entry: e, message: why })
    else entries.push(e)
  }
  uploads.addRejected(rejected, dest, 'keep_both')
  if (entries.length === 0) return 0
  const configured = config?.default_conflict ?? 'prompt'

  // Only files placed directly in the destination are pre-checked; folder uploads merge by the server's policy.
  const direct = entries.filter((e) => !e.relativePath).map((e) => e.file.name)
  let conflicts: string[] = []
  if (direct.length > 0) {
    try {
      const res = unwrap(
        await client.POST('/projects/{project_id}/nodes/check-names', {
          params: { path: { project_id: dest.projectId } },
          body: { project_id: dest.projectId, parent_node_id: dest.parentId, names: direct },
        }),
      )
      conflicts = res.conflicts.map((c) => c.name)
    } catch {
      conflicts = []
    }
  }

  let policy: ConflictPolicy = configured === 'prompt' ? 'keep_both' : configured
  if (conflicts.length > 0 && configured === 'prompt') {
    const answer = await uploads.askConflict(conflicts)
    if (answer == null) return 0
    policy = answer
  }
  const taken = new Set(conflicts)
  const queue = policy === 'skip' ? entries.filter((e) => e.relativePath || !taken.has(e.file.name)) : entries
  uploads.add(queue, dest, policy)
  return queue.length
}

/** Files and folders from a drop, with folder structure preserved through the entries API when available. */
export async function collectDropped(dt: DataTransfer): Promise<UploadEntry[]> {
  const items = Array.from(dt.items ?? [])
  const roots = items
    .map((i) => (i.kind === 'file' ? (i as DataTransferItem & { webkitGetAsEntry?: () => FileSystemEntry | null }).webkitGetAsEntry?.() : null))
    .filter((e): e is FileSystemEntry => !!e)
  if (roots.length === 0) return Array.from(dt.files).map((file) => ({ file }))
  const out: UploadEntry[] = []
  async function walk(entry: FileSystemEntry, dir: string): Promise<void> {
    if (entry.isFile) {
      const file = await new Promise<File>((res, rej) => (entry as FileSystemFileEntry).file(res, rej))
      out.push({ file, relativePath: dir || undefined })
    } else if (entry.isDirectory) {
      const reader = (entry as FileSystemDirectoryEntry).createReader()
      const sub = dir ? `${dir}/${entry.name}` : entry.name
      for (;;) {
        const batch = await new Promise<FileSystemEntry[]>((res, rej) => reader.readEntries(res, rej))
        if (batch.length === 0) break
        for (const child of batch) await walk(child, sub)
      }
    }
  }
  for (const r of roots) await walk(r, '')
  return out
}

/** Entries from an <input type=file webkitdirectory>: webkitRelativePath is "Folder/sub/name.ext". */
export function entriesFromInput(list: FileList): UploadEntry[] {
  return Array.from(list).map((file) => {
    const rel = (file as File & { webkitRelativePath?: string }).webkitRelativePath
    const dir = rel && rel.includes('/') ? rel.slice(0, rel.lastIndexOf('/')) : ''
    return { file, relativePath: dir || undefined }
  })
}
