// SPDX-License-Identifier: AGPL-3.0-only

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useRouterState } from '@tanstack/react-router'
import { useState } from 'react'
import { client, unwrap } from '../../api/client'
import { Icon } from '../../components/Icon'
import { Banner, Dialog, EmptyState, IconButton, Skeleton, TextField } from '../../components/ui'
import { can, useSession } from '../../session'
import { ApiError } from '../../api/client'
import { errorMessage, fetchAllProjects, fetchProjects, keys, type Project } from './api'
import { filesLink } from './format'
import { NewProjectDialog, useCanCreateProject } from './NewProjectDialog'

function ProjectLink({ p, active }: { p: Project; active: boolean }) {
  return (
    <Link className={active ? 'nav-item is-active' : 'nav-item'} aria-current={active ? 'page' : undefined} {...filesLink(p.id, '')}>
      <Icon name="building-2" />
      <span className="label">{p.name}</span>
    </Link>
  )
}

// Sidebar "Projects" group (IA §2): the user's projects, or Pinned + "Browse all projects" for files.access_all.
export function SidebarProjects() {
  const s = useSession()
  const all = can(s, 'files.access_all')
  const [browse, setBrowse] = useState(false)
  const [creating, setCreating] = useState(false)
  const canCreate = useCanCreateProject()
  const pathname = useRouterState({ select: (st) => st.location.pathname })
  const activeId = /^\/p\/([^/]+)\//.exec(pathname)?.[1]
  const q = useQuery({ queryKey: keys.projects(all ? 'all' : 'mine'), queryFn: () => fetchAllProjects(all ? 'all' : 'mine') })
  const list = (q.data?.items ?? []).filter((p) => (all ? p.pinned : true))

  return (
    <>
      <div className="nav-label">{all ? 'Pinned' : 'Projects'}</div>
      {q.isPending && <Skeleton height={20} style={{ margin: '4px 8px' }} />}
      {q.isError && (
        <button type="button" className="nav-item" onClick={() => void q.refetch()}>
          <Icon name="refresh-cw" />
          <span className="label">Couldn{'’'}t load projects. Retry</span>
        </button>
      )}
      {list.map((p) => (
        <ProjectLink key={p.id} p={p} active={p.id === activeId} />
      ))}
      {q.isSuccess && list.length === 0 && !all && <div className="nav-item" style={{ cursor: 'default', color: 'var(--text-tertiary)' }}><span className="label">No projects yet</span></div>}
      {canCreate && (
        <>
          <button type="button" className="nav-item" onClick={() => setCreating(true)}>
            <Icon name="plus" />
            <span className="label">New project</span>
          </button>
          {creating && <NewProjectDialog onClose={() => setCreating(false)} />}
        </>
      )}
      {all && (
        <>
          <button type="button" className="nav-item" onClick={() => setBrowse(true)}>
            <Icon name="search" />
            <span className="label">Browse all projects</span>
          </button>
          {browse && <BrowseDialog onClose={() => setBrowse(false)} />}
        </>
      )}
    </>
  )
}

function BrowseDialog({ onClose }: { onClose: () => void }) {
  const [term, setTerm] = useState('')
  const qc = useQueryClient()
  const q = useQuery({ queryKey: keys.projectsBrowse(term), queryFn: () => fetchProjects('all', term, undefined, 50) })
  const pin = useMutation({
    mutationFn: async (p: Project) => {
      const path = { project_id: p.id }
      unwrap(p.pinned ? await client.DELETE('/projects/{project_id}/pin', { params: { path } }) : await client.PUT('/projects/{project_id}/pin', { params: { path } }))
    },
    onSuccess: () => void qc.invalidateQueries({ queryKey: ['projects'] }),
  })
  const pinError = pin.error instanceof ApiError && pin.error.code === 'pin_limit' ? 'You can pin up to 8 projects. Unpin one first.' : pin.isError ? errorMessage(pin.error) : null
  return (
    <Dialog open onClose={onClose} title="Browse all projects" wide>
      <TextField label="Search projects" type="search" value={term} onChange={(e) => setTerm(e.target.value)} autoComplete="off" />
      {pinError && <Banner tone="danger">{pinError}</Banner>}
      <div style={{ maxHeight: 360, overflow: 'auto', marginTop: 'var(--space-3)' }}>
        {q.isPending ? (
          <Skeleton height={32} />
        ) : q.isError ? (
          <Banner tone="danger">{errorMessage(q.error)}</Banner>
        ) : q.data.items.length === 0 ? (
          <EmptyState icon="building-2" title="No projects found">
            Try a different name or code.
          </EmptyState>
        ) : (
          <ul style={{ listStyle: 'none', margin: 0, padding: 0 }}>
            {q.data.items.map((p) => (
              <li key={p.id} style={{ display: 'flex', alignItems: 'center', gap: 'var(--space-2)', padding: 'var(--space-1) 0' }}>
                <Link className="cell-name" style={{ flex: 1 }} {...filesLink(p.id, '')} onClick={onClose}>
                  <Icon name="building-2" />
                  <span className="name">{p.name}</span>
                  <span className="meta">{p.code}</span>
                </Link>
                <IconButton
                  icon="star"
                  size="sm"
                  active={p.pinned}
                  aria-pressed={p.pinned}
                  aria-label={p.pinned ? `Unpin ${p.name}` : `Pin ${p.name}`}
                  disabled={pin.isPending}
                  onClick={() => pin.mutate(p)}
                />
              </li>
            ))}
          </ul>
        )}
      </div>
    </Dialog>
  )
}
