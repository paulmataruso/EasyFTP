// SPDX-License-Identifier: AGPL-3.0-only

import { useQuery } from '@tanstack/react-query'
import { Link, useRouterState } from '@tanstack/react-router'
import { useState } from 'react'
import { Icon } from '../../components/Icon'
import { Skeleton } from '../../components/ui'
import { can, useSession } from '../../session'
import { fetchAllProjects, keys, type Project } from './api'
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
        <Link to="/browse" className="nav-item" activeProps={{ className: 'nav-item is-active', 'aria-current': 'page' }}>
          <Icon name="folder-open" />
          <span className="label">Browse all projects</span>
        </Link>
      )}
    </>
  )
}
