// SPDX-License-Identifier: AGPL-3.0-only

import { useQuery } from '@tanstack/react-query'
import { useState, type MouseEvent } from 'react'
import { Link, useNavigate } from '@tanstack/react-router'
import { client, unwrap } from '../../api/client'
import { Icon } from '../../components/Icon'
import { Badge, Button, DataTable, EmptyState, Skeleton, type Column } from '../../components/ui'
import { can, useSession } from '../../session'
import { fetchAllProjects, keys, type Project } from './api'
import { filesLink, formatBytes, formatDate, type Permission } from './format'
import { openFileLink } from '../office/formats'
import { NewProjectDialog, useCanCreateProject } from './NewProjectDialog'
import { LinkedNameCell, LocationCell, QueryError } from './parts'
import { useNodeActions } from './actions'
import { useProjectActions } from './projectActions'
import { rowFromEvent, useContextMenu } from './useContextMenu'

/** The containing folder of a path (everything before the last segment), for a "Show in folder" jump. */
const folderOf = (p: string) => p.split('/').slice(0, -1).join('/')

export const PROFILE_LABEL: Record<string, string> = {
  full: 'Full access',
  contributor: 'Contributor',
  read_only: 'Read only',
  upload_only: 'Upload only',
  custom: 'Custom access',
}

export function accessLabel(p: { effective_profile: string | null; permissions: readonly Permission[] }): string {
  return p.effective_profile ? (PROFILE_LABEL[p.effective_profile] ?? p.effective_profile) : 'Custom access'
}

function ProjectsTable({ projects, label }: { projects: Project[]; label: string }) {
  const navigate = useNavigate()
  const projectActions = useProjectActions()
  const menu = useContextMenu()
  const cols: Column<Project>[] = [
    {
      id: 'name',
      header: 'Name',
      cell: (p) => (
        <Link className="cell-name" {...filesLink(p.id, '')}>
          <Icon name="building-2" />
          <span className="name">{p.name}</span>
        </Link>
      ),
    },
    {
      id: 'activity',
      header: 'Latest activity',
      cell: (p) =>
        p.last_activity ? (
          <>
            {p.last_activity.actor.display_name} {p.last_activity.action} {'·'} {formatDate(p.last_activity_at ?? p.last_activity.occurred_at)}
          </>
        ) : (
          '—'
        ),
    },
    { id: 'access', header: 'Your access', width: '150px', cell: (p) => <Badge variant="accent">{accessLabel(p)}</Badge> },
    { id: 'size', header: 'Size', numeric: true, width: '100px', cell: (p) => formatBytes(p.live_bytes ?? 0) },
    { id: 'files', header: 'Files', numeric: true, width: '100px', cell: (p) => (p.live_files ?? 0).toLocaleString('en-US') },
  ]
  return (
    <div
      onContextMenu={(e) => {
        const p = rowFromEvent(e, projects, (x) => x.id)
        if (p) menu.open(e, projectActions.menuFor(p))
      }}
    >
      <DataTable
        label={label}
        columns={cols}
        rows={projects}
        getRowId={(p) => p.id}
        selectable={false}
        plain
        onRowActivate={(p) => void navigate(filesLink(p.id, ''))}
      />
      {menu.node}
    </div>
  )
}

function ProjectsSection({ title, scope, pinnedOnly, empty }: { title: string; scope: 'mine' | 'all'; pinnedOnly?: boolean; empty: string }) {
  const q = useQuery({ queryKey: keys.projects(scope), queryFn: () => fetchAllProjects(scope) })
  const canCreate = useCanCreateProject()
  const [creating, setCreating] = useState(false)
  const id = `h-${title.replace(/\s+/g, '-').toLowerCase()}`
  const items = (q.data?.items ?? []).filter((p) => (pinnedOnly ? p.pinned : true))
  return (
    <section className="panel" aria-labelledby={id} style={{ marginBottom: 'var(--space-6)' }}>
      <div className="panel__head">
        <h2 id={id}>{title}</h2>
        {canCreate && scope === 'mine' && (
          <Button size="sm" onClick={() => setCreating(true)}>
            New project
          </Button>
        )}
      </div>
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
          <EmptyState icon="building-2" title="No projects yet">
            {empty}
          </EmptyState>
        ) : (
          <ProjectsTable projects={items} label={title} />
        )}
      </div>
      {creating && <NewProjectDialog onClose={() => setCreating(false)} />}
    </section>
  )
}

export function RecentSection() {
  const navigate = useNavigate()
  const actions = useNodeActions()
  const menu = useContextMenu()
  const q = useQuery({
    queryKey: keys.recentPreview(),
    queryFn: async () => unwrap(await client.GET('/recent', { params: { query: { limit: 8 } } })),
  })
  const rows = q.data?.items ?? []
  const openRow = (r: (typeof rows)[number]) => void navigate(r.node.kind === 'dir' ? filesLink(r.project.id, r.node.path) : openFileLink(r.project.id, r.node))
  const onContextMenu = (e: MouseEvent) => {
    const r = rowFromEvent(e, rows, (x) => x.node.id)
    if (r) menu.open(e, actions.menuFor([r.node], { projectName: r.project.name, onOpen: () => openRow(r), onShowInFolder: () => void navigate(filesLink(r.project.id, folderOf(r.node.path))) }))
  }
  return (
    <section className="panel" aria-labelledby="h-recent">
      <div className="panel__head">
        <h2 id="h-recent">Recent files</h2>
        <Link className="btn btn--ghost btn--sm" to="/recent">
          View all
          <Icon name="arrow-right" />
        </Link>
      </div>
      <div className="panel__body panel__body--flush" onContextMenu={onContextMenu}>
        {q.isPending ? (
          <div style={{ padding: 'var(--space-4)' }}>
            <Skeleton height={32} />
          </div>
        ) : q.isError ? (
          <div style={{ padding: 'var(--space-4)' }}>
            <QueryError error={q.error} onRetry={() => void q.refetch()} />
          </div>
        ) : q.data.items.length === 0 ? (
          <EmptyState icon="clock" title="No recent files">
            Files you open or upload will show up here.
          </EmptyState>
        ) : (
          <DataTable
            label="Recent files"
            selectable={false}
            plain
            rows={q.data.items}
            getRowId={(r) => r.node.id}
            getRowLabel={(r) => r.node.name}
            onRowActivate={(r) => void navigate(r.node.kind === 'dir' ? filesLink(r.project.id, r.node.path) : openFileLink(r.project.id, r.node))}
            columns={[
              { id: 'name', header: 'Name', cell: (r) => <LinkedNameCell projectId={r.project.id} node={r.node} /> },
              { id: 'loc', header: 'Location', cell: (r) => <LocationCell projectId={r.project.id} project={r.project.name} location={r.location} path={r.node.path} /> },
              { id: 'modified', header: 'Modified', width: '150px', cell: (r) => formatDate(r.node.modified_at) },
              { id: 'by', header: 'Modified by', width: '140px', cell: (r) => r.node.modified_by?.display_name ?? '—' },
              { id: 'size', header: 'Size', numeric: true, width: '90px', cell: (r) => (r.node.kind === 'dir' ? '—' : formatBytes(r.node.size_bytes)) },
            ]}
          />
        )}
      </div>
      {actions.dialogs}
      {menu.node}
    </section>
  )
}

export function HomePage() {
  const s = useSession()
  const all = can(s, 'files.access_all')
  return (
    <>
      <div className="page page--wide">
        <div className="page-title">
          <div>
            <h1>Home</h1>
          </div>
        </div>
        {all ? (
          <ProjectsSection title="Pinned projects" scope="all" pinnedOnly empty="Pin projects from Browse all projects in the sidebar." />
        ) : (
          <ProjectsSection title="Your projects" scope="mine" empty="Projects you are invited to will appear here." />
        )}
        <RecentSection />
      </div>
    </>
  )
}
