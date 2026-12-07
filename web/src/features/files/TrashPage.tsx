// SPDX-License-Identifier: AGPL-3.0-only

import { useInfiniteQuery, useMutation, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { ApiError, client, unwrap } from '../../api/client'
import { Banner, Button, ConfirmDialog, DataTable, EmptyState, SelectionBar, Skeleton, useToast, type Column } from '../../components/ui'
import { can, trashRetentionDays, useSession } from '../../session'
import { errorMessage, keys, messageForCode, summarize, type TrashItem } from './api'
import { formatBytes, formatDate, iconFor } from './format'
import { Icon } from '../../components/Icon'
import { QueryError } from './parts'

function TrashInner() {
  const s = useSession()
  const retention = trashRetentionDays(s)
  const qc = useQueryClient()
  const notify = useToast()
  const canPurge = can(s, 'files.access_all')
  const [selected, setSelected] = useState<Set<string>>(new Set())
  const [confirmPurge, setConfirmPurge] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const q = useInfiniteQuery({
    queryKey: keys.trash(),
    queryFn: async ({ pageParam }) => unwrap(await client.GET('/trash', { params: { query: { limit: 100, cursor: pageParam } } })),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (l) => l.next_cursor ?? undefined,
  })
  const items = q.data?.pages.flatMap((p) => p.items) ?? []
  const chosen = items.filter((i) => selected.has(i.id))

  const refresh = () => {
    void qc.invalidateQueries({ queryKey: keys.trash() })
    void qc.invalidateQueries({ queryKey: ['nodes'] })
    void qc.invalidateQueries({ queryKey: ['recent'] })
    setSelected(new Set())
  }

  const restore = useMutation({
    mutationFn: async (ids: string[]) => unwrap(await client.POST('/trash/restore', { body: { item_ids: ids, conflict: 'fail' } })),
    onSuccess: (r, ids) => {
      setError(null)
      refresh()
      const sum = summarize(r, 'Restored', ids.length)
      notify.show({ message: sum.message, icon: sum.failed > 0 ? 'triangle-alert' : 'circle-check' })
    },
    onError: (e) => setError(e instanceof ApiError && e.code === 'restore_parent_missing' ? messageForCode(e.code) : errorMessage(e)),
  })

  const purge = useMutation({
    mutationFn: async (ids: string[]) => {
      for (const id of ids) unwrap(await client.DELETE('/trash/items/{trash_item_id}', { params: { path: { trash_item_id: id } } }))
    },
    onSuccess: (_d, ids) => {
      setConfirmPurge(false)
      setError(null)
      refresh()
      notify.show({ message: `Permanently deleted ${ids.length} ${ids.length === 1 ? 'item' : 'items'}.` })
    },
    onError: (e) => {
      setConfirmPurge(false)
      setError(errorMessage(e))
      refresh()
    },
  })

  const columns: Column<TrashItem>[] = [
    {
      id: 'name',
      header: 'Name',
      cell: (t) => {
        const ic = iconFor({ kind: t.kind, name: t.name, mime_type: null })
        return (
          <div className="cell-name">
            <Icon name={ic.icon} className={ic.className} />
            <span className="name">{t.name}</span>
            {(t.child_item_count ?? 0) > 1 && <span className="badge badge--outline tag">{t.child_item_count} items</span>}
          </div>
        )
      },
    },
    {
      id: 'loc',
      header: 'Original location',
      width: '340px',
      cell: (t) => (
        <span className="loc" title={`${t.project.name}${t.original_path}`}>
          <Icon name="building-2" size="sm" />
          <span className="loc__t">
            {t.project.name}
            {t.original_path.replace(/\/[^/]*$/, '').split('/').filter(Boolean).map((p) => ` › ${p}`).join('')}
          </span>
        </span>
      ),
    },
    { id: 'deleted', header: 'Deleted', width: '120px', cell: (t) => formatDate(t.deleted_at) },
    { id: 'by', header: 'Deleted by', width: '150px', cell: (t) => t.deleted_by?.display_name ?? '—' },
    { id: 'purge', header: 'Removed permanently', width: '160px', cell: (t) => formatDate(t.purge_after) },
    { id: 'size', header: 'Size', numeric: true, width: '90px', cell: (t) => (t.kind === 'dir' ? '—' : formatBytes(t.size_bytes)) },
  ]

  const bytes = items.reduce((n, i) => n + (i.size_bytes ?? 0), 0)
  return (
    <div className="workspace">
      <section className="content" aria-label="Trash">
        <div className="page-head">
          <h1>Trash</h1>
        </div>
        <div className="banner banner--inset" role="note">
          <Icon name="info" />
          <div>{retention > 0 ? `Items in Trash are deleted permanently after ${retention} ${retention === 1 ? 'day' : 'days'}.` : 'Items in Trash are deleted permanently when Trash is emptied.'}</div>
        </div>
        {error && (
          <Banner tone="danger" className="banner--inset">
            {error}
          </Banner>
        )}
        {chosen.length > 0 && (
          <SelectionBar count={chosen.length} onClear={() => setSelected(new Set())}>
            {chosen.every((c) => c.can_restore) && (
              <Button variant="ghost" size="sm" icon="undo-2" disabled={restore.isPending} onClick={() => restore.mutate(chosen.map((c) => c.id))}>
                {restore.isPending ? 'Restoring…' : 'Restore'}
              </Button>
            )}
            {canPurge && (
              <Button variant="danger-quiet" size="sm" icon="trash-2" disabled={purge.isPending} onClick={() => setConfirmPurge(true)}>
                Delete permanently
              </Button>
            )}
          </SelectionBar>
        )}
        {q.isPending ? (
          <div style={{ padding: 'var(--space-6)' }}>
            <Skeleton height={32} />
          </div>
        ) : q.isError ? (
          <div style={{ padding: 'var(--space-6)' }}>
            <QueryError error={q.error} onRetry={() => void q.refetch()} />
          </div>
        ) : items.length === 0 ? (
          <EmptyState icon="trash-2" title="Trash is empty" tight={false}>
            {retention > 0 ? `Deleted files and folders wait here for ${retention} ${retention === 1 ? 'day' : 'days'} before they are removed for good.` : 'Deleted files and folders wait here until Trash is emptied.'}
          </EmptyState>
        ) : (
          <DataTable
            label="Items in Trash"
            columns={columns}
            rows={items}
            getRowId={(t) => t.id}
            getRowLabel={(t) => t.name}
            selectedIds={selected}
            onSelectionChange={setSelected}
            footer={
              <>
                <span>
                  {items.length} {items.length === 1 ? 'item' : 'items'}
                  {q.hasNextPage && (
                    <>
                      {' '}
                      <Button variant="ghost" size="sm" onClick={() => void q.fetchNextPage()} disabled={q.isFetchingNextPage}>
                        Load more
                      </Button>
                    </>
                  )}
                </span>
                <span>{formatBytes(bytes)}</span>
              </>
            }
          />
        )}
        <ConfirmDialog
          open={confirmPurge}
          onClose={() => setConfirmPurge(false)}
          onConfirm={() => !purge.isPending && purge.mutate(chosen.map((c) => c.id))}
          title={`Delete ${chosen.length === 1 ? chosen[0]?.name : `${chosen.length} items`} permanently?`}
          confirmLabel={purge.isPending ? 'Deleting…' : 'Delete permanently'}
          destructive
        >
          This can{'’'}t be undone. The {chosen.length === 1 ? 'item' : 'items'} will be removed from storage.
        </ConfirmDialog>
      </section>
    </div>
  )
}

export function TrashPage() {
  return (
    <>
      <TrashInner />
    </>
  )
}
