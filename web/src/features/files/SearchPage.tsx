// SPDX-License-Identifier: AGPL-3.0-only

import { useInfiniteQuery } from '@tanstack/react-query'
import { useNavigate, useSearch } from '@tanstack/react-router'
import { client, unwrap } from '../../api/client'
import { Button, EmptyState, Skeleton } from '../../components/ui'
import { filesLink, formatDateTime } from './format'
import { openFileLink } from '../office/formats'
import { LinkedNameCell, LocationCell, QueryError } from './parts'

export function SearchPage() {
  const { q } = useSearch({ strict: false }) as { q?: string }
  const term = (q ?? '').trim()
  const navigate = useNavigate()
  const res = useInfiniteQuery({
    queryKey: ['search', term],
    enabled: term.length > 0,
    queryFn: async ({ pageParam }) => unwrap(await client.GET('/search', { params: { query: { q: term, limit: 50, cursor: pageParam } } })),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (l) => l.next_cursor ?? undefined,
  })
  const items = res.data?.pages.flatMap((p) => p.items) ?? []
  return (
    <div className="page page--wide">
      <div className="page-title">
        <div>
          <h1>Search</h1>
          <p>{term ? `Files and folders with “${term}” in the name, across all your projects.` : 'Type a name in the search box at the top and press Enter.'}</p>
        </div>
      </div>
      <section className="panel" aria-label="Search results">
        <div className="panel__body panel__body--flush">
          {!term ? (
            <EmptyState icon="search" title="Search your projects">
              Search looks at file and folder names in every project you can open.
            </EmptyState>
          ) : res.isPending ? (
            <div style={{ padding: 'var(--space-4)' }}>
              <Skeleton height={32} />
            </div>
          ) : res.isError ? (
            <div style={{ padding: 'var(--space-4)' }}>
              <QueryError error={res.error} onRetry={() => void res.refetch()} />
            </div>
          ) : items.length === 0 ? (
            <EmptyState icon="search" title="Nothing found">
              No file or folder is named like “{term}”. Check the spelling or try a shorter word.
            </EmptyState>
          ) : (
            <table className="table" aria-label="Search results">
              <thead>
                <tr>
                  <th>Name</th>
                  <th>Location</th>
                  <th style={{ width: 170 }}>Changed</th>
                </tr>
              </thead>
              <tbody>
                {items.map((r) => (
                  <tr key={r.node.id} onDoubleClick={() => void navigate(r.node.kind === 'dir' ? filesLink(r.project.id, r.node.path) : openFileLink(r.project.id, r.node))}>
                    <td>
                      <LinkedNameCell projectId={r.project.id} node={r.node} />
                    </td>
                    <td>
                      <LocationCell projectId={r.project.id} project={r.project.name} location={r.location} path={r.node.path} />
                    </td>
                    <td>{formatDateTime(r.node.modified_at)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </div>
      </section>
      {res.hasNextPage && (
        <div style={{ textAlign: 'center', marginTop: 'var(--space-4)' }}>
          <Button onClick={() => void res.fetchNextPage()} disabled={res.isFetchingNextPage}>
            {res.isFetchingNextPage ? 'Loading…' : 'Load more'}
          </Button>
        </div>
      )}
    </div>
  )
}
