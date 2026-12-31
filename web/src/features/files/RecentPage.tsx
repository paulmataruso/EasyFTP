// SPDX-License-Identifier: AGPL-3.0-only

import { useInfiniteQuery } from '@tanstack/react-query'
import { Fragment, type MouseEvent } from 'react'
import { useNavigate } from '@tanstack/react-router'
import { client, unwrap } from '../../api/client'
import { Button, EmptyState, Skeleton } from '../../components/ui'
import { keys } from './api'
import { dayLabel, filesLink, formatDateTime } from './format'
import { openFileLink } from '../office/formats'
import { LinkedNameCell, LocationCell, QueryError } from './parts'
import { useNodeActions } from './actions'
import { rowFromEvent, useContextMenu } from './useContextMenu'

/** The containing folder of a path, for a "Show in folder" jump. */
const folderOf = (p: string) => p.split('/').slice(0, -1).join('/')

export function RecentPage() {
  const navigate = useNavigate()
  const actions = useNodeActions()
  const menu = useContextMenu()
  const q = useInfiniteQuery({
    queryKey: keys.recent(),
    queryFn: async ({ pageParam }) => unwrap(await client.GET('/recent', { params: { query: { limit: 50, cursor: pageParam } } })),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (l) => l.next_cursor ?? undefined,
  })
  const items = q.data?.pages.flatMap((p) => p.items) ?? []
  const groups: { label: string; rows: typeof items }[] = []
  for (const r of items) {
    const label = dayLabel(r.at)
    const g = groups[groups.length - 1]
    if (g && g.label === label) g.rows.push(r)
    else groups.push({ label, rows: [r] })
  }
  return (
    <>
      <div className="page page--wide">
        <div className="page-title">
          <div>
            <h1>Recent</h1>
            <p>Files you and your team opened, downloaded or uploaded in the last 7 days.</p>
          </div>
        </div>
        <section className="panel" aria-label="Recent activity on files">
          <div className="panel__body panel__body--flush">
            {q.isPending ? (
              <div style={{ padding: 'var(--space-4)' }}>
                <Skeleton height={32} />
              </div>
            ) : q.isError ? (
              <div style={{ padding: 'var(--space-4)' }}>
                <QueryError error={q.error} onRetry={() => void q.refetch()} />
              </div>
            ) : items.length === 0 ? (
              <EmptyState icon="clock" title="No recent files">
                Files you open or upload will show up here.
              </EmptyState>
            ) : (
              <table
                className="table"
                aria-label="Recent files by day"
                onContextMenu={(e: MouseEvent) => {
                  const r = rowFromEvent(e, items, (x) => x.node.id)
                  if (r)
                    menu.open(
                      e,
                      actions.menuFor([r.node], {
                        projectName: r.project.name,
                        onOpen: () => void navigate(r.node.kind === 'dir' ? filesLink(r.project.id, r.node.path) : openFileLink(r.project.id, r.node)),
                        onShowInFolder: () => void navigate(filesLink(r.project.id, folderOf(r.node.path))),
                      }),
                    )
                }}
              >
                <thead>
                  <tr>
                    <th>Name</th>
                    <th>Location</th>
                    <th style={{ width: 200 }}>Activity</th>
                    <th style={{ width: 170 }}>When</th>
                  </tr>
                </thead>
                <tbody>
                  {groups.map((g) => (
                    <Fragment key={g.label}>
                      <tr className="group-row">
                        <th colSpan={4} scope="colgroup">
                          {g.label}
                          <span className="count">{g.rows.length}</span>
                        </th>
                      </tr>
                      {g.rows.map((r) => (
                        <tr key={`${r.node.id}-${r.at}`} data-row-id={r.node.id} onDoubleClick={() => void navigate(r.node.kind === 'dir' ? filesLink(r.project.id, r.node.path) : openFileLink(r.project.id, r.node))}>
                          <td>
                            <LinkedNameCell projectId={r.project.id} node={r.node} />
                          </td>
                          <td>
                            <LocationCell projectId={r.project.id} project={r.project.name} location={r.location} path={r.node.path} />
                          </td>
                          <td>{r.action.charAt(0).toUpperCase() + r.action.slice(1)}</td>
                          <td>{formatDateTime(r.at)}</td>
                        </tr>
                      ))}
                    </Fragment>
                  ))}
                </tbody>
              </table>
            )}
          </div>
        </section>
        {q.hasNextPage && (
          <div style={{ textAlign: 'center', marginTop: 'var(--space-4)' }}>
            <Button onClick={() => void q.fetchNextPage()} disabled={q.isFetchingNextPage}>
              {q.isFetchingNextPage ? 'Loading…' : 'Load more'}
            </Button>
          </div>
        )}
      </div>
      {actions.dialogs}
      {menu.node}
    </>
  )
}
