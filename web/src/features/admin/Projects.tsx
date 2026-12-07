// SPDX-License-Identifier: AGPL-3.0-only

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate } from '@tanstack/react-router'
import { useState } from 'react'
import { client, unwrap } from '../../api/client'
import { fetchAllClients } from './clientsApi'
import { Icon } from '../../components/Icon'
import {
  Banner,
  Button,
  Dialog,
  DropdownMenu,
  EmptyState,
  IconButton,
  Pager,
  Select,
  Skeleton,
  Switch,
  TextField,
  type MenuEntry,
} from '../../components/ui'
import { can, useSession } from '../../session'
import type { components } from '../../api/schema'
import { EditProjectDialog } from './EditProject'
import { filesLink } from '../files/format'
import { AdminPage, FormError, StatusBadge, errorMessage, fieldErrors, formatBytes, parseQuotaGb, formatWhen, useCursorPager, useDebounced, useReauth } from './lib'
import { useToast } from '../../components/ui'

type Project = components['schemas']['ProjectSummary']
type ProjectStatus = components['schemas']['ProjectStatus']

export function ProjectsPage() {
  return (
    <AdminPage caps={['projects.view_all']}>
      <Projects />
    </AdminPage>
  )
}

function accessText(p: Project): string {
  const a = p.access ?? []
  if (a.length === 0) return 'No one yet'
  const clients = a.filter((h) => h.principal_type === 'client')
  const users = a.length - clients.length
  const first = clients[0]?.name
  if (first) {
    const more = clients.length - 1 + users
    return more > 0 ? `${first} + ${more} more` : first
  }
  return users === 1 ? a[0]!.name : `${users} people`
}

function Projects() {
  const s = useSession()
  const manage = can(s, 'projects.manage')
  const toast = useToast()
  const qc = useQueryClient()
  const reauth = useReauth()
  const navigate = useNavigate()
  const [q, setQ] = useState('')
  const [status, setStatus] = useState<'' | ProjectStatus>('')
  const dq = useDebounced(q)
  const pager = useCursorPager()
  const [creating, setCreating] = useState(false)
  const [archiving, setArchiving] = useState<Project | null>(null)
  const [editingProject, setEditingProject] = useState<Project | null>(null)
  const [deleting, setDeleting] = useState<Project | null>(null)

  const list = useQuery({
    queryKey: ['admin', 'projects', { q: dq, status, cursor: pager.cursor }],
    queryFn: async () =>
      unwrap(await client.GET('/admin/projects', { params: { query: { q: dq || undefined, status: status || undefined, cursor: pager.cursor, limit: 25 } } })),
  })

  const unarchive = useMutation({
    mutationFn: async (p: Project) => unwrap(await client.POST('/admin/projects/{project_id}/unarchive', { params: { path: { project_id: p.id } } })),
    onSuccess: (p) => {
      void qc.invalidateQueries({ queryKey: ['admin', 'projects'] })
      toast.show({ message: `${p.name} is active again.` })
    },
    onError: (e) => toast.show({ message: errorMessage(e) }),
  })

  const del = useMutation({
    mutationFn: async (p: Project) =>
      reauth(async () => {
        const res = await client.DELETE('/admin/projects/{project_id}', { params: { path: { project_id: p.id } } })
        unwrap(res)
      }),
  })

  const items = list.data?.items ?? []

  function menu(p: Project): MenuEntry[] {
    const e: MenuEntry[] = [{ id: 'open', label: 'Open access', icon: 'shield-check', onSelect: () => void navigate({ to: '/admin/projects/$projectId/access', params: { projectId: p.id } }) }]
    if (p.status !== 'deleted') e.push({ id: 'files', label: 'Open files', icon: 'folder-open', onSelect: () => void navigate(filesLink(p.id, '')) })
    if (manage && p.status !== 'deleted') e.push({ id: 'edit', label: 'Edit project', icon: 'pencil', onSelect: () => setEditingProject(p) })
    if (manage && p.status === 'active') e.push({ id: 'archive', label: 'Archive', icon: 'archive', onSelect: () => setArchiving(p) })
    if (manage && p.status === 'archived') e.push({ id: 'unarchive', label: 'Unarchive', icon: 'archive-restore', onSelect: () => unarchive.mutate(p) })
    if (manage && p.status !== 'deleted') {
      e.push({ type: 'separator' })
      e.push({ id: 'delete', label: 'Delete project', icon: 'trash-2', danger: true, onSelect: () => setDeleting(p) })
    }
    return e
  }

  return (
    <main className="page" aria-label="Projects">
      <div className="page-title">
        <div>
          <h1>Projects</h1>
          <p>Each project has one storage root. Access comes only from grants.</p>
        </div>
        {manage && (
          <div className="page-title__actions">
            <Button variant="primary" icon="plus" onClick={() => setCreating(true)}>
              New project
            </Button>
          </div>
        )}
      </div>
      <section className="panel" aria-label="Projects">
        <div className="panel-filters">
          <div className="search-inline">
            <Icon name="search" />
            <label className="visually-hidden" htmlFor="ps">
              Search projects
            </label>
            <input
              id="ps"
              className="input input--sm"
              type="search"
              placeholder="Search projects"
              value={q}
              onChange={(e) => {
                setQ(e.target.value)
                pager.reset()
              }}
            />
          </div>
          <label className="visually-hidden" htmlFor="pf">
            Status
          </label>
          <select
            id="pf"
            className="select select--sm"
            value={status}
            onChange={(e) => {
              setStatus(e.target.value as '' | ProjectStatus)
              pager.reset()
            }}
          >
            <option value="">All statuses</option>
            <option value="active">Active</option>
            <option value="archived">Archived</option>
            <option value="deleted">Deleted</option>
          </select>
        </div>
        {list.isPending ? (
          <div className="panel__body" aria-busy="true" aria-label="Loading projects">
            <Skeleton height={16} style={{ display: 'block', marginBottom: 12 }} />
            <Skeleton height={16} style={{ display: 'block', marginBottom: 12 }} />
            <Skeleton height={16} style={{ display: 'block' }} />
          </div>
        ) : list.isError ? (
          <div className="panel__body">
            <Banner tone="danger" actions={<Button size="sm" onClick={() => void list.refetch()}>Try again</Button>}>
              {errorMessage(list.error)}
            </Banner>
          </div>
        ) : items.length === 0 ? (
          <div className="panel__body">
            <EmptyState icon="folder-kanban" title={dq || status ? 'No projects match' : 'No projects yet'}>
              {dq || status ? 'Try a different search or status.' : 'Create a project to give a client a place for files.'}
            </EmptyState>
          </div>
        ) : (
          <div className="panel__body panel__body--flush" style={{ overflow: 'auto' }}>
            <table className="table table--tight">
              <thead>
                <tr>
                  <th scope="col">Project</th>
                  <th scope="col">Primary client</th>
                  <th scope="col">Access</th>
                  <th scope="col">Size</th>
                  <th scope="col">Files</th>
                  <th scope="col">Last activity</th>
                  <th scope="col">Status</th>
                  <th scope="col">
                    <span className="visually-hidden">Actions</span>
                  </th>
                </tr>
              </thead>
              <tbody>
                {items.map((p) => (
                  <tr key={p.id}>
                    <td>
                      <Link className="cell-name" to="/admin/projects/$projectId/access" params={{ projectId: p.id }}>
                        <Icon name="building-2" />
                        <span className="name">{p.name}</span>
                      </Link>
                    </td>
                    <td className="wrap">
                      {p.primary_client?.name ?? 'None'}
                      {p.created_by_client && p.created_by && (
                        <div className="help">
                          Created by {p.created_by.display_name}, {p.created_by_client.name}
                        </div>
                      )}
                    </td>
                    <td className="wrap">{accessText(p)}</td>
                    <td className="num">{formatBytes(p.usage.total_bytes)}</td>
                    <td className="num">{(p.file_count ?? p.usage.live_files).toLocaleString('en-US')}</td>
                    <td>{formatWhen(p.last_activity_at)}</td>
                    <td>
                      <StatusBadge status={p.status} />
                    </td>
                    <td className="col-actions">
                      <DropdownMenu
                        align="end"
                        label={`Actions for ${p.name}`}
                        items={menu(p)}
                        trigger={(props) => <IconButton {...props} icon="ellipsis" size="sm" aria-label={`More actions for ${p.name}`} />}
                      />
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        {(pager.hasPrevious || list.data?.next_cursor) && (
          <Pager
            summary={`Page ${pager.page}`}
            hasPrevious={pager.hasPrevious}
            hasNext={!!list.data?.next_cursor}
            onPrevious={pager.previous}
            onNext={() => list.data?.next_cursor && pager.next(list.data.next_cursor)}
            previousLabel="Previous"
            nextLabel="Next"
          />
        )}
      </section>

      {creating && <CreateProjectDialog onClose={() => setCreating(false)} />}
      {editingProject && <EditProjectDialog key={editingProject.id} project={editingProject} onClose={() => setEditingProject(null)} />}
      {archiving && <ArchiveDialog project={archiving} onClose={() => setArchiving(null)} />}
      {deleting && (
        <DeleteDialog
          project={deleting}
          busy={del.isPending}
          error={del.error}
          onClose={() => {
            setDeleting(null)
            del.reset()
          }}
          onConfirm={() =>
            del.mutate(deleting, {
              onSuccess: () => {
                void qc.invalidateQueries({ queryKey: ['admin', 'projects'] })
                toast.show({ message: `${deleting.name} was deleted.` })
                setDeleting(null)
              },
            })
          }
        />
      )}
    </main>
  )

}

function CreateProjectDialog({ onClose }: { onClose: () => void }) {
  const s = useSession()
  const toast = useToast()
  const qc = useQueryClient()
  const [code, setCode] = useState('')
  const [name, setName] = useState('')
  const [clientId, setClientId] = useState('')
  const [description, setDescription] = useState('')
  const [quota, setQuota] = useState('')
  const [sharing, setSharing] = useState(true)
  const canClients = can(s, 'clients.view')
  const clients = useQuery({
    queryKey: ['admin', 'clients', 'picker'],
    enabled: canClients,
    queryFn: () => fetchAllClients(),
  })
  const create = useMutation({
    mutationFn: async () => {
      const gb = parseQuotaGb(quota).bytes
      return unwrap(
        await client.POST('/admin/projects', {
          body: {
            code: code.trim(),
            name: name.trim(),
            primary_client_id: clientId,
            description: description.trim() || undefined,
            quota_bytes: gb,
            sharing_enabled: sharing,
          },
        }),
      )
    },
    onSuccess: (p) => {
      void qc.invalidateQueries({ queryKey: ['admin', 'projects'] })
      toast.show({ message: `${p.name} was created.` })
      onClose()
    },
  })
  const fe = fieldErrors(create.error)
  const quotaError = parseQuotaGb(quota).error
  const quotaBad = !!quotaError
  // Every project belongs to a client (it organises the SFTP folder layout); the server requires one.
  const noClients = canClients && clients.isSuccess && clients.data.length === 0
  const valid = canClients && code.trim() !== '' && name.trim() !== '' && !quotaBad && clientId !== ''

  return (
    <Dialog
      open
      onClose={onClose}
      title="New project"
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button variant="primary" disabled={!valid || create.isPending} onClick={() => create.mutate()}>
            {create.isPending ? 'Creating' : 'Create project'}
          </Button>
        </>
      }
    >
      <form
        className="admin-dialog-grid"
        onSubmit={(e) => {
          e.preventDefault()
          if (valid && !create.isPending) create.mutate()
        }}
      >
        <TextField label="Project name" value={name} onChange={(e) => setName(e.target.value)} error={fe.name} />
        <TextField label="Project code" help="Short and unique, for example RCX-2026." value={code} onChange={(e) => setCode(e.target.value)} error={fe.code} />
        {noClients && (
          <Banner tone="info">
            Every project belongs to a client. <Link to="/admin/clients">Add a client</Link> first, then create the project.
          </Banner>
        )}
        {!canClients && (
          <Banner tone="warning">You need permission to view clients to create a project, because every project belongs to a client. Ask an administrator to give you that permission.</Banner>
        )}
        {canClients && !noClients && (
          <Select label="Client" value={clientId} onChange={(e) => setClientId(e.target.value)} error={fe.primary_client_id}>
            <option value="" disabled>
              Choose a client
            </option>
            {(clients.data ?? []).map((c) => (
              <option key={c.id} value={c.id}>
                {c.name}
              </option>
            ))}
          </Select>
        )}
        <TextField label="Description" value={description} onChange={(e) => setDescription(e.target.value)} />
        <TextField
          label="Storage quota in GB"
          help="Leave empty for no quota."
          inputMode="decimal"
          value={quota}
          onChange={(e) => setQuota(e.target.value)}
          error={quotaError ?? fe.quota_bytes}
        />
        <Switch label="Allow share links in this project" checked={sharing} onChange={(e) => setSharing(e.target.checked)} />
        <FormError error={create.error} />
      </form>
    </Dialog>
  )
}

function ArchiveDialog({ project, onClose }: { project: Project; onClose: () => void }) {
  const toast = useToast()
  const qc = useQueryClient()
  const [mode, setMode] = useState<'read_only' | 'hidden'>('read_only')
  const m = useMutation({
    mutationFn: async () => unwrap(await client.POST('/admin/projects/{project_id}/archive', { params: { path: { project_id: project.id } }, body: { mode } })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['admin', 'projects'] })
      toast.show({ message: `${project.name} was archived.` })
      onClose()
    },
  })
  return (
    <Dialog
      open
      onClose={onClose}
      title={`Archive ${project.name}`}
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button variant="primary" disabled={m.isPending} onClick={() => m.mutate()}>
            {m.isPending ? 'Archiving' : 'Archive project'}
          </Button>
        </>
      }
    >
      <div className="admin-dialog-grid">
        <Select label="What people see" value={mode} onChange={(e) => setMode(e.target.value as 'read_only' | 'hidden')}>
          <option value="read_only">Read only: people can still open and download files</option>
          <option value="hidden">Hidden: the project disappears for clients</option>
        </Select>
        <FormError error={m.error} />
      </div>
    </Dialog>
  )
}

function DeleteDialog({
  project,
  busy,
  error,
  onClose,
  onConfirm,
}: {
  project: Project
  busy: boolean
  error: unknown
  onClose: () => void
  onConfirm: () => void
}) {
  const [typed, setTyped] = useState('')
  const ok = typed === project.name
  return (
    <Dialog
      open
      onClose={onClose}
      title={`Delete ${project.name}`}
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button variant="danger" disabled={!ok || busy} onClick={onConfirm}>
            {busy ? 'Deleting' : 'Delete project'}
          </Button>
        </>
      }
    >
      <form
        className="admin-dialog-grid"
        onSubmit={(e) => {
          e.preventDefault()
          if (ok && !busy) onConfirm()
        }}
      >
        <p>This removes the project and its access. Files are kept until they are purged.</p>
        <TextField label={`Type ${project.name} to confirm`} value={typed} onChange={(e) => setTyped(e.target.value)} autoComplete="off" />
        <FormError error={error} />
      </form>
    </Dialog>
  )
}
