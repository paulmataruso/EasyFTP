// SPDX-License-Identifier: AGPL-3.0-only

import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { useState, type ReactNode } from 'react'
import type { MenuEntry } from '../../components/ui'
import { client } from '../../api/client'
import { errorMessage, forgetTreeFolders, keys, messageForCode, nodeApi, summarize } from './api'
import { allows, allowsAll, canDownload, contentUrl, previewLink, scanState, type Node } from './format'
import { usePreviewState } from './hooks'
import { isPdfName } from '../signing/api'
import { startConversion } from '../office/convertStore'
import { canEditInEditor, canOpenInEditor, convertTargets, editorLink, opensAsPreview } from '../office/formats'
import { DeleteDialog, FolderPickerDialog, RenameDialog } from './NodeDialogs'
import { useToast } from '../../components/ui'
import { useSession } from '../../session'
import { CreateShareDialog } from '../sharing/routes'
import { canSendEncrypted } from '../encrypted/api'
import { EncryptedSendDialog } from '../encrypted/EncryptedSendDialog'
import { isDesktopApp } from '../../desktop/bridge'
import { useOpenInApp } from '../../desktop/openInApp'

type Dialog = { type: 'rename'; node: Node } | { type: 'move' | 'copy'; nodes: Node[]; projectName: string } | { type: 'delete'; nodes: Node[] } | { type: 'share'; node: Node } | { type: 'encrypt'; node: Node }

function saveBlob(blob: Blob, filename: string) {
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = filename
  document.body.appendChild(a)
  a.click()
  a.remove()
  setTimeout(() => URL.revokeObjectURL(url), 10_000)
}

export function downloadFile(node: Pick<Node, 'id' | 'name'>) {
  const a = document.createElement('a')
  a.href = contentUrl(node.id)
  a.download = node.name
  document.body.appendChild(a)
  a.click()
  a.remove()
}

export interface NodeActions {
  /** Render once near the page root: the open dialog, if any. */
  dialogs: ReactNode
  /** Menu entries for a selection. `open` is shown for a single node. */
  menuFor: (nodes: Node[], opts?: { projectName?: string; onOpen?: (n: Node) => void; onShowInFolder?: (n: Node) => void }) => MenuEntry[]
  rename: (n: Node) => void
  /** True when the node can be shared: the share permission and sharing switched on for the portal. */
  canShare: (n: Node) => boolean
  share: (n: Node) => void
  /** True for a file that may be sent as an encrypted copy. */
  canSendEncrypted: (n: Node) => boolean
  sendEncrypted: (n: Node) => void
  move: (nodes: Node[], projectName: string) => void
  copy: (nodes: Node[], projectName: string) => void
  remove: (nodes: Node[]) => void
  zip: (nodes: Node[]) => Promise<void>
  toggleStar: (n: Node) => void
  busy: boolean
}

export function useNodeActions(): NodeActions {
  const [dialog, setDialog] = useState<Dialog | null>(null)
  const [zipping, setZipping] = useState(false)
  const notify = useToast()
  const qc = useQueryClient()
  const session = useSession()
  const openInDesktop = useOpenInApp()
  const navigate = useNavigate()
  const previewState = usePreviewState()
  const canShare = (n: Node) => allows(n, 'share') && session.features.sharing_enabled

  const canEncrypt = (n: Node) => canSendEncrypted(n, session.features.sharing_enabled)

  // Mirrors the preview toolbar: a clean PDF the owner can download, upload and share (the signed copy
  // is written beside it and the link leaves the company, so the server checks the same three rights).
  const canSign = (n: Node) =>
    n.kind === 'file' &&
    isPdfName(n.name) &&
    scanState(n) === 'clean' &&
    session.features.sharing_enabled &&
    (['download', 'upload', 'share'] as const).every((p) => n.permissions.includes(p))

  const refresh = (projectId?: string) => {
    if (projectId) void qc.invalidateQueries({ queryKey: keys.nodesAll(projectId) })
    void qc.invalidateQueries({ queryKey: ['recent'] })
    void qc.invalidateQueries({ queryKey: ['starred'] })
  }

  const star = useMutation({
    mutationFn: (n: Node) => nodeApi.star(n.id, !n.starred),
    onSuccess: (_d, n) => {
      refresh(n.project_id)
      notify.show({ message: n.starred ? `Removed ${n.name} from Starred.` : `Starred ${n.name}.` })
    },
    onError: (e) => notify.show({ message: errorMessage(e), icon: 'triangle-alert' }),
  })

  async function zip(nodes: Node[]) {
    const first = nodes[0]
    if (!first || zipping) return
    setZipping(true)
    try {
      const res = await client.POST('/projects/{project_id}/downloads', {
        params: { path: { project_id: first.project_id } },
        body: { node_ids: nodes.map((n) => n.id), name: nodes.length === 1 ? first.name : 'Download' },
        parseAs: 'blob',
      })
      if (!res.response.ok) {
        const body = (await res.response.clone().json().catch(() => null)) as { code?: string; detail?: string } | null
        throw new Error(messageForCode(body?.code, body?.detail ?? 'The download could not be prepared.'))
      }
      saveBlob(res.data as Blob, `${nodes.length === 1 ? first.name : 'Download'}.zip`)
    } catch (e) {
      notify.show({ message: e instanceof Error ? e.message : errorMessage(e), icon: 'triangle-alert' })
    } finally {
      setZipping(false)
    }
  }

  const transfer = (kind: 'move' | 'copy', nodes: Node[]) => async (folderId: string | null) => {
    const ids = nodes.map((n) => n.id)
    const r = kind === 'move' ? await nodeApi.move(ids, folderId) : await nodeApi.copy(ids, folderId)
    if (kind === 'move') forgetTreeFolders(qc, ids)
    const s = summarize(r, kind === 'move' ? 'Moved' : 'Copied', ids.length)
    refresh(nodes[0]?.project_id)
    notify.show({ message: s.message, icon: s.failed > 0 ? 'triangle-alert' : 'circle-check' })
    if (s.ok === 0 && s.failed > 0) throw new Error(s.message)
  }

  const dialogs = dialog ? (
    dialog.type === 'share' ? (
      <CreateShareDialog projectId={dialog.node.project_id} nodeId={dialog.node.id} nodeName={dialog.node.name} open onClose={() => setDialog(null)} />
    ) : dialog.type === 'encrypt' ? (
      <EncryptedSendDialog node={dialog.node} onClose={() => setDialog(null)} />
    ) : dialog.type === 'rename' ? (
      <RenameDialog node={dialog.node} onClose={() => setDialog(null)} />
    ) : dialog.type === 'delete' ? (
      <DeleteDialog nodes={dialog.nodes} onClose={() => setDialog(null)} />
    ) : (
      <FolderPickerDialog
        projectId={dialog.nodes[0]!.project_id}
        projectName={dialog.projectName}
        title={`${dialog.type === 'move' ? 'Move' : 'Copy'} ${dialog.nodes.length === 1 ? dialog.nodes[0]!.name : `${dialog.nodes.length} items`}`}
        confirmLabel={dialog.type === 'move' ? 'Move' : 'Copy'}
        excludeIds={new Set(dialog.nodes.filter((n) => n.kind === 'dir').map((n) => n.id))}
        currentFolderId={dialog.nodes.every((n) => (n.parent_id ?? null) === (dialog.nodes[0]!.parent_id ?? null)) ? (dialog.nodes[0]!.parent_id ?? null) : undefined}
        onClose={() => setDialog(null)}
        onPick={transfer(dialog.type, dialog.nodes)}
      />
    )
  ) : null

  function menuFor(nodes: Node[], opts: { projectName?: string; onOpen?: (n: Node) => void; onShowInFolder?: (n: Node) => void } = {}): MenuEntry[] {
    const one = nodes.length === 1 ? nodes[0]! : null
    const out: MenuEntry[] = []
    if (one && opts.onOpen && canOpenInEditor(one)) {
      const edit = canEditInEditor(one)
      const openEditor = () => void navigate({ ...editorLink(one.project_id, one.path), state: previewState })
      if (opensAsPreview(one.name)) {
        // Preview is what opening the file does, so it leads; the editor is only offered to people who can save.
        out.push({ id: 'preview', label: 'Preview', icon: 'eye', onSelect: () => opts.onOpen!(one) })
        if (edit) out.push({ id: 'editor', label: 'Edit', icon: 'pencil', onSelect: openEditor })
      } else {
        out.push({ id: 'editor', label: edit ? 'Edit' : 'Open', icon: edit ? 'pencil' : 'eye', onSelect: openEditor })
        if (one.preview_kind && one.preview_kind !== 'none')
          out.push({ id: 'preview', label: 'Preview', icon: 'eye', onSelect: () => void navigate({ ...previewLink(one.project_id, one.path), state: previewState }) })
      }
    } else if (one && opts.onOpen) out.push({ id: 'open', label: one.kind === 'dir' ? 'Open folder' : 'Open', icon: one.kind === 'dir' ? 'folder-open' : 'eye', onSelect: () => opts.onOpen!(one) })
    if (one && opts.onShowInFolder) out.push({ id: 'show', label: 'Show in folder', icon: 'folder-open', onSelect: () => opts.onShowInFolder!(one) })
    if (one && one.kind === 'file' && canDownload(one)) out.push({ id: 'download', label: 'Download', icon: 'download', onSelect: () => downloadFile(one) })
    else if (nodes.length > 0 && allowsAll(nodes, 'download') && (nodes.length > 1 || one?.kind === 'dir'))
      out.push({ id: 'zip', label: 'Download as zip', icon: 'file-down', disabled: zipping, onSelect: () => void zip(nodes) })
    if (one && one.kind === 'file' && canDownload(one) && isDesktopApp())
      out.push({ id: 'open-in-app', label: 'Open in default app', icon: 'external-link', onSelect: () => void openInDesktop(one) })
    const targets = one && one.kind === 'file' ? convertTargets(one) : []
    if (one && targets.length > 0)
      out.push({
        id: 'convert',
        label: 'Convert to…',
        icon: 'refresh-cw',
        children: targets.map((t) => ({ id: `convert-${t}`, label: t.toUpperCase(), onSelect: () => void startConversion(one, t, { notify, qc }) })),
      })
    if (one && allows(one, 'list')) out.push({ id: 'star', label: one.starred ? 'Remove star' : 'Star', icon: 'star', onSelect: () => star.mutate(one) })
    if (one && canShare(one)) out.push({ id: 'share', label: 'Share link', icon: 'link', onSelect: () => setDialog({ type: 'share', node: one }) })
    if (one && canSign(one))
      out.push({
        id: 'sign',
        label: 'Request signature',
        icon: 'pencil',
        onSelect: () => void navigate({ ...previewLink(one.project_id, one.path), state: { ...(previewState as object), startSigning: true } as never }),
      })
    if (one && canEncrypt(one)) out.push({ id: 'encrypt', label: 'Email Encrypted', icon: 'lock', onSelect: () => setDialog({ type: 'encrypt', node: one }) })
    const edit: MenuEntry[] = []
    if (one && allows(one, 'rename')) edit.push({ id: 'rename', label: 'Rename', icon: 'pencil', onSelect: () => setDialog({ type: 'rename', node: one }) })
    if (allowsAll(nodes, 'rename') && opts.projectName)
      edit.push({ id: 'move', label: 'Move', icon: 'folder-input', onSelect: () => setDialog({ type: 'move', nodes, projectName: opts.projectName! }) })
    if (allowsAll(nodes, 'copy') && opts.projectName)
      edit.push({ id: 'copy', label: 'Copy', icon: 'copy', onSelect: () => setDialog({ type: 'copy', nodes, projectName: opts.projectName! }) })
    if (edit.length > 0 && out.length > 0) out.push({ type: 'separator', id: 'sep-edit' })
    out.push(...edit)
    if (allowsAll(nodes, 'delete')) {
      if (out.length > 0) out.push({ type: 'separator', id: 'sep-del' })
      out.push({ id: 'delete', label: 'Delete', icon: 'trash-2', danger: true, onSelect: () => setDialog({ type: 'delete', nodes }) })
    }
    return out
  }

  return {
    dialogs,
    menuFor,
    rename: (node) => setDialog({ type: 'rename', node }),
    canShare,
    share: (node) => setDialog({ type: 'share', node }),
    canSendEncrypted: canEncrypt,
    sendEncrypted: (node) => setDialog({ type: 'encrypt', node }),
    move: (nodes, projectName) => setDialog({ type: 'move', nodes, projectName }),
    copy: (nodes, projectName) => setDialog({ type: 'copy', nodes, projectName }),
    remove: (nodes) => setDialog({ type: 'delete', nodes }),
    zip,
    toggleStar: (n) => star.mutate(n),
    busy: zipping || star.isPending,
  }
}
