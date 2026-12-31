// SPDX-License-Identifier: AGPL-3.0-only

import { useInfiniteQuery } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { client, unwrap } from '../../api/client'
import { useSession } from '../../session'
import { Button, DataTable, DropdownMenu, EmptyState, IconButton, Skeleton } from '../../components/ui'
import { useNodeActions } from './actions'
import { keys } from './api'
import { filesLink, formatDate } from './format'
import { openFileLink } from '../office/formats'
import { LinkedNameCell, LocationCell, QueryError } from './parts'
import { rowFromEvent, useContextMenu } from './useContextMenu'

/** The containing folder of a path, for a "Show in folder" jump. */
const folderOf = (p: string) => p.split('/').slice(0, -1).join('/')

function StarredInner() {
  const navigate = useNavigate()
  const s = useSession()
  const actions = useNodeActions()
  const menu = useContextMenu()
  const q = useInfiniteQuery({
    queryKey: keys.starred(),
    queryFn: async ({ pageParam }) => unwrap(await client.GET('/starred', { params: { query: { limit: 100, cursor: pageParam } } })),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (l) => l.next_cursor ?? undefined,
  })
  const items = q.data?.pages.flatMap((p) => p.items) ?? []
  const folders = items.filter((i) => i.node.kind === 'dir').length
  const company = s.user.client?.name ?? 'your company'
  const open = (n: (typeof items)[number]) => void navigate(n.node.kind === 'dir' ? filesLink(n.project.id, n.node.path) : openFileLink(n.project.id, n.node))
  return (
    <div className="page page--wide">
      <div className="page-title">
        <div>
          <h1>Starred</h1>
          <p>Stars are private to you. Nobody else on your team or at {company} can see what you star.</p>
        </div>
      </div>
      <section className="panel" aria-label="Starred items">
        <div
          className="panel__body panel__body--flush"
          onContextMenu={(e) => {
            const r = rowFromEvent(e, items, (x) => x.node.id)
            if (r) menu.open(e, actions.menuFor([r.node], { projectName: r.project.name, onOpen: () => open(r), onShowInFolder: () => void navigate(filesLink(r.project.id, folderOf(r.node.path))) }))
          }}
        >
          {q.isPending ? (
            <div style={{ padding: 'var(--space-4)' }}>
              <Skeleton height={32} />
            </div>
          ) : q.isError ? (
            <div style={{ padding: 'var(--space-4)' }}>
              <QueryError error={q.error} onRetry={() => void q.refetch()} />
            </div>
          ) : items.length === 0 ? (
            <EmptyState icon="star" title="Nothing starred yet">
              Star a file or folder to find it here quickly.
            </EmptyState>
          ) : (
            <DataTable
              label="Starred folders and files"
              selectable={false}
              plain
              rows={items}
              getRowId={(r) => r.node.id}
              getRowLabel={(r) => r.node.name}
              onRowActivate={open}
              columns={[
                { id: 'name', header: 'Name', cell: (r) => <LinkedNameCell projectId={r.project.id} node={{ ...r.node, starred: false }} /> },
                { id: 'loc', header: 'Location', cell: (r) => <LocationCell projectId={r.project.id} project={r.project.name} location={r.location} path={r.node.path} /> },
                { id: 'modified', header: 'Modified', width: '150px', cell: (r) => formatDate(r.node.modified_at) },
              ]}
              rowActions={(r) => (
                <>
                  <IconButton icon="star" size="sm" active aria-pressed aria-label={`Remove star from ${r.node.name}`} onClick={() => actions.toggleStar(r.node)} />
                  <DropdownMenu
                    label={`Actions for ${r.node.name}`}
                    align="end"
                    items={actions.menuFor([r.node], { projectName: r.project.name, onOpen: () => open(r) })}
                    trigger={(p) => <IconButton {...p} icon="ellipsis" size="sm" aria-label={`More actions for ${r.node.name}`} />}
                  />
                </>
              )}
            />
          )}
        </div>
      </section>
      {items.length > 0 && (
        <p className="help" style={{ marginTop: 'var(--space-3)' }}>
          {folders} {folders === 1 ? 'folder' : 'folders'}, {items.length - folders} {items.length - folders === 1 ? 'file' : 'files'}
        </p>
      )}
      {q.hasNextPage && (
        <div style={{ textAlign: 'center', marginTop: 'var(--space-4)' }}>
          <Button onClick={() => void q.fetchNextPage()} disabled={q.isFetchingNextPage}>
            Load more
          </Button>
        </div>
      )}
      {actions.dialogs}
      {menu.node}
    </div>
  )
}

export function StarredPage() {
  return (
    <>
      <StarredInner />
    </>
  )
}
