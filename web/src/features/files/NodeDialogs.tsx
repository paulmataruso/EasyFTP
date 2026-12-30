// SPDX-License-Identifier: AGPL-3.0-only

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useRef, useState, type FormEvent } from 'react'
import { Icon } from '../../components/Icon'
import { Banner, Breadcrumbs, Button, Dialog, EmptyState, FieldError, Skeleton, TextField } from '../../components/ui'
import { errorMessage, fetchNodes, forgetTreeFolders, keys, nodeApi, type BulkResult } from './api'
import { trashKeepPhrase, trashRetentionDays, useSession } from '../../session'
import type { Node } from './format'
import { useToast } from '../../components/ui'

function useRefresh(projectId?: string) {
  const qc = useQueryClient()
  return () => {
    if (projectId) void qc.invalidateQueries({ queryKey: keys.nodesAll(projectId) })
    void qc.invalidateQueries({ queryKey: ['folder'] })
    void qc.invalidateQueries({ queryKey: ['recent'] })
    void qc.invalidateQueries({ queryKey: ['starred'] })
  }
}

export function RenameDialog({ node, onClose }: { node: Node; onClose: () => void }) {
  const [name, setName] = useState(node.name)
  const ref = useRef<HTMLInputElement>(null)
  const notify = useToast()
  const refresh = useRefresh(node.project_id)
  const m = useMutation({
    mutationFn: () => nodeApi.rename(node.id, name.trim()),
    onSuccess: (n) => {
      refresh()
      notify.show({ message: `Renamed to ${n.name}.` })
      onClose()
    },
  })
  const trimmed = name.trim()
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (!trimmed || trimmed === node.name || m.isPending) return
    m.mutate()
  }
  return (
    <Dialog
      open
      onClose={onClose}
      title={node.kind === 'dir' ? 'Rename folder' : 'Rename file'}
      initialFocusRef={ref}
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button variant="primary" type="submit" form="rename-form" disabled={m.isPending || !trimmed || trimmed === node.name}>
            {m.isPending ? 'Renaming…' : 'Rename'}
          </Button>
        </>
      }
    >
      <form id="rename-form" onSubmit={submit}>
        <TextField
          ref={ref}
          label="Name"
          value={name}
          onChange={(e) => setName(e.target.value)}
          error={m.isError ? errorMessage(m.error) : undefined}
          autoComplete="off"
          onFocus={(e) => {
            const dot = node.kind === 'file' ? node.name.lastIndexOf('.') : -1
            e.currentTarget.setSelectionRange(0, dot > 0 ? dot : node.name.length)
          }}
        />
      </form>
    </Dialog>
  )
}

export function NewFolderDialog({
  projectId,
  parentId,
  onClose,
  onCreated,
}: {
  projectId: string
  parentId: string | null
  onClose: () => void
  onCreated?: (n: Node) => void
}) {
  const [name, setName] = useState('')
  const ref = useRef<HTMLInputElement>(null)
  const notify = useToast()
  const refresh = useRefresh(projectId)
  const m = useMutation({
    mutationFn: () => nodeApi.createFolder(projectId, parentId, name.trim()),
    onSuccess: (n) => {
      refresh()
      notify.show({ message: `Created folder ${n.name}.` })
      onCreated?.(n)
      onClose()
    },
  })
  const trimmed = name.trim()
  return (
    <Dialog
      open
      onClose={onClose}
      title="New folder"
      initialFocusRef={ref}
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button variant="primary" type="submit" form="new-folder-form" disabled={m.isPending || !trimmed}>
            {m.isPending ? 'Creating…' : 'Create'}
          </Button>
        </>
      }
    >
      <form
        id="new-folder-form"
        onSubmit={(e) => {
          e.preventDefault()
          if (trimmed && !m.isPending) m.mutate()
        }}
      >
        <TextField ref={ref} label="Folder name" value={name} onChange={(e) => setName(e.target.value)} error={m.isError ? errorMessage(m.error) : undefined} autoComplete="off" />
      </form>
    </Dialog>
  )
}

export function DeleteDialog({ nodes, onClose, onDone }: { nodes: Node[]; onClose: () => void; onDone?: (r: BulkResult) => void }) {
  const qc = useQueryClient()
  const retention = trashRetentionDays(useSession())
  const notify = useToast()
  const refresh = useRefresh(nodes[0]?.project_id)
  const cancel = useRef<HTMLButtonElement>(null)
  const m = useMutation({
    mutationFn: () => nodeApi.remove(nodes.map((n) => n.id)),
    onSuccess: (r) => {
      forgetTreeFolders(qc, nodes.map((n) => n.id))
      refresh()
      const failed = r.results.filter((x) => x.status === 'failed').length
      notify.show({
        message: failed > 0 ? `${r.results.length - failed} of ${r.results.length} moved to Trash. ${failed} could not be deleted.` : `Moved ${nodes.length === 1 ? nodes[0]!.name : `${nodes.length} items`} to Trash.`,
        icon: failed > 0 ? 'triangle-alert' : 'circle-check',
      })
      onDone?.(r)
      onClose()
    },
  })
  const one = nodes.length === 1 ? nodes[0]! : null
  return (
    <Dialog
      open
      onClose={onClose}
      title={one ? `Delete ${one.name}?` : `Delete ${nodes.length} items?`}
      initialFocusRef={cancel}
      footer={
        <>
          <Button ref={cancel} onClick={onClose}>
            Cancel
          </Button>
          <Button variant="danger" onClick={() => m.mutate()} disabled={m.isPending}>
            {m.isPending ? 'Deleting…' : 'Delete'}
          </Button>
        </>
      }
    >
      <p>{one?.kind === 'dir' ? 'The folder and everything in it move to Trash.' : 'It moves to Trash.'} You can restore it from Trash {trashKeepPhrase(retention)}.</p>
      {m.isError && <FieldError>{errorMessage(m.error)}</FieldError>}
    </Dialog>
  )
}

interface Level {
  id: string | null
  name: string
}

/** Pick a destination folder inside one project. Used by Move and Copy. */
export function FolderPickerDialog({
  projectId,
  projectName,
  title,
  confirmLabel,
  excludeIds,
  currentFolderId,
  startAt,
  onClose,
  onPick,
}: {
  projectId: string
  projectName: string
  title: string
  confirmLabel: string
  /** Folders that cannot be chosen (the items being moved). */
  excludeIds: ReadonlySet<string>
  /** The folder the items are already in (null = project root); it cannot be the destination. */
  currentFolderId?: string | null
  startAt?: Level[]
  onClose: () => void
  onPick: (folderId: string | null) => Promise<void>
}) {
  const [trail, setTrail] = useState<Level[]>(startAt ?? [{ id: null, name: projectName }])
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const here = trail[trail.length - 1]!
  const q = useQuery({
    queryKey: [...keys.nodes(projectId, here.id, 'name', 'asc'), 'picker'],
    queryFn: () => fetchNodes(projectId, here.id, 'name', 'asc'),
  })
  const folders = (q.data?.items ?? []).filter((n) => n.kind === 'dir' && !excludeIds.has(n.id))
  const isCurrent = currentFolderId !== undefined && (here.id ?? null) === currentFolderId
  const blocked = excludeIds.has(here.id ?? '') || isCurrent
  const confirm = async () => {
    setBusy(true)
    setError(null)
    try {
      await onPick(here.id)
      onClose()
    } catch (e) {
      setError(errorMessage(e))
      setBusy(false)
    }
  }
  return (
    <Dialog
      open
      onClose={onClose}
      title={title}
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button variant="primary" onClick={() => void confirm()} disabled={busy || blocked}>
            {busy ? 'Working…' : `${confirmLabel} here`}
          </Button>
        </>
      }
    >
      <Breadcrumbs
        label="Destination path"
        items={trail.slice(0, -1).map((l, i) => ({ label: l.name, onClick: () => setTrail(trail.slice(0, i + 1)) }))}
        current={here.name}
      />
      <div style={{ minHeight: 200, maxHeight: 320, overflow: 'auto', marginTop: 'var(--space-3)' }}>
        {q.isPending ? (
          <Skeleton height={20} />
        ) : q.isError ? (
          <Banner tone="danger" actions={<Button size="sm" onClick={() => void q.refetch()}>Retry</Button>}>
            {errorMessage(q.error)}
          </Banner>
        ) : folders.length === 0 ? (
          <EmptyState icon="folder" title="No folders here">
            You can still {confirmLabel.toLowerCase()} into this folder.
          </EmptyState>
        ) : (
          <ul className="menu" role="list" style={{ boxShadow: 'none', padding: 0 }}>
            {folders.map((f) => (
              <li key={f.id} style={{ listStyle: 'none' }}>
                <button type="button" className="menu__item" style={{ width: '100%' }} onClick={() => setTrail([...trail, { id: f.id, name: f.name }])}>
                  <Icon name="folder" className="icon--folder" />
                  {f.name}
                  <Icon name="chevron-right" size="sm" />
                </button>
              </li>
            ))}
          </ul>
        )}
      </div>
      {isCurrent && <p className="muted" style={{ marginTop: 'var(--space-2)' }}>{confirmLabel === 'Move' ? 'These items are already in this folder. Open another folder to move them.' : 'These items are already in this folder. Open another folder to copy them.'}</p>}
      {error && <FieldError>{error}</FieldError>}
    </Dialog>
  )
}
