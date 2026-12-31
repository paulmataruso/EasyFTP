// SPDX-License-Identifier: AGPL-3.0-only

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate, useSearch } from '@tanstack/react-router'
import { useState } from 'react'
import { ApiError, client, unwrap } from '../../api/client'
import { Icon } from '../../components/Icon'
import { Banner, Button, EmptyState, IconButton, Skeleton, TextField } from '../../components/ui'
import { can, useSession } from '../../session'
import { errorMessage, fetchAllProjects, fetchProjects, keys, type Project } from './api'
import { FolderView } from './FilesPage'
import { FolderTree } from './FolderTree'
import { browseLink } from './format'
import { pathFromSplat, useFolderContext, useTreeOpen } from './hooks'
import { QueryError } from './parts'
import { TreeToggle } from './TreeToggle'
import { useProjectActions } from './projectActions'
import { useContextMenu } from './useContextMenu'

/** Every project the user can open, each as a folder: tree on the left, the selected folder's files on the right. */
export function BrowsePage() {
  const all = can(useSession(), 'files.access_all')
  const scope = all ? 'all' : 'mine'
  const search = useSearch({ strict: false }) as { project?: string; path?: string; view?: 'grid' }
  const projectId = search.project
  const path = pathFromSplat(search.path)
  const navigate = useNavigate()
  const [treeOpen, setTreeOpen] = useTreeOpen()
  const projects = useQuery({ queryKey: keys.projects(scope), queryFn: () => fetchAllProjects(scope) })
  const folder = useFolderContext(projectId, path)

  return (
    <div className="workspace">
      {treeOpen && (
        <FolderTree
          projects={projects.data?.items ?? []}
          current={projectId ? { projectId, path: folder.data?.path ?? path } : null}
          onOpen={(id, p) => {
            const to = browseLink(id, p)
            void navigate({ to: to.to, search: { ...to.search, view: search.view } })
          }}
          onClose={() => setTreeOpen(false)}
        >
          {projects.isPending && <Skeleton height={20} />}
          {projects.isError && <QueryError error={projects.error} onRetry={() => void projects.refetch()} />}
        </FolderTree>
      )}
      {projectId ? (
        <FolderView
          key={`${projectId}:${path}`}
          projectId={projectId}
          path={path}
          folderLink={(p) => browseLink(projectId, p)}
          treeOpen={treeOpen}
          onTreeOpen={setTreeOpen}
          leadCrumbs={[{ label: 'All projects', href: `${import.meta.env.BASE_URL}browse`, onClick: () => void navigate({ to: '/browse' }) }]}
        />
      ) : (
        <ProjectFinder scope={scope} treeOpen={treeOpen} onTreeOpen={setTreeOpen} />
      )}
    </div>
  )
}

/** The explorer's top level: search all projects, open one, and (with files.access_all) pin it to the sidebar. */
function ProjectFinder({ scope, treeOpen, onTreeOpen }: { scope: 'mine' | 'all'; treeOpen: boolean; onTreeOpen: (open: boolean) => void }) {
  const [term, setTerm] = useState('')
  const qc = useQueryClient()
  const projectActions = useProjectActions()
  const menu = useContextMenu()
  const q = useQuery({ queryKey: keys.projectsBrowse(term), queryFn: () => fetchProjects(scope, term, undefined, 100) })
  const pin = useMutation({
    mutationFn: async (p: Project) => {
      const path = { project_id: p.id }
      unwrap(p.pinned ? await client.DELETE('/projects/{project_id}/pin', { params: { path } }) : await client.PUT('/projects/{project_id}/pin', { params: { path } }))
    },
    onSuccess: () => void qc.invalidateQueries({ queryKey: ['projects'] }),
  })
  const pinError = pin.error instanceof ApiError && pin.error.code === 'pin_limit' ? 'You can pin up to 8 projects. Unpin one first.' : pin.isError ? errorMessage(pin.error) : null

  return (
    <section className="content pane-center" aria-label="All projects">
      <div className="page-head">
        <TreeToggle open={treeOpen} onChange={onTreeOpen} />
        <h1>All projects</h1>
      </div>
      <div className="scroll">
        <div className="finder">
          <TextField label="Search projects" type="search" value={term} onChange={(e) => setTerm(e.target.value)} autoComplete="off" />
          {pinError && <Banner tone="danger">{pinError}</Banner>}
          {q.isPending ? (
            <Skeleton height={32} />
          ) : q.isError ? (
            <Banner tone="danger" actions={<Button size="sm" onClick={() => void q.refetch()}>Retry</Button>}>
              {errorMessage(q.error)}
            </Banner>
          ) : q.data.items.length === 0 ? (
            <EmptyState icon="folder" title="No projects found">
              {term ? 'Try a different name or code.' : 'No projects have been shared with you yet.'}
            </EmptyState>
          ) : (
            <ul className="finder__list" aria-label="Projects">
              {q.data.items.map((p) => (
                <li key={p.id} onContextMenu={(e) => menu.open(e, projectActions.menuFor(p))}>
                  <Link className="cell-name" {...browseLink(p.id, '')}>
                    <Icon name="folder" className="icon--folder" />
                    <span className="name">{p.name}</span>
                    <span className="meta">{p.code}</span>
                  </Link>
                  {scope === 'all' && (
                    <IconButton
                      icon="star"
                      size="sm"
                      active={p.pinned}
                      aria-pressed={p.pinned}
                      aria-label={p.pinned ? `Unpin ${p.name}` : `Pin ${p.name}`}
                      disabled={pin.isPending}
                      onClick={() => pin.mutate(p)}
                    />
                  )}
                </li>
              ))}
            </ul>
          )}
          {q.data?.next_cursor && <p className="muted">Showing the first {q.data.items.length} projects. Search to find others.</p>}
        </div>
      </div>
      {menu.node}
    </section>
  )
}
