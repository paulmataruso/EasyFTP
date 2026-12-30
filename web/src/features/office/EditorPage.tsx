// SPDX-License-Identifier: AGPL-3.0-only

import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, Navigate, useNavigate, useParams, useRouterState } from '@tanstack/react-router'
import { useCallback, useEffect, useState } from 'react'
import { ApiError } from '../../api/client'
import { Icon } from '../../components/Icon'
import { Badge, Banner, Button, EmptyState, Skeleton } from '../../components/ui'
import { isDesktopApp } from '../../desktop/bridge'
import { useOpenInApp } from '../../desktop/openInApp'
import { NotFoundPage } from '../../routes/NotFound'
import { downloadFile } from '../files/actions'
import { errorMessage, fetchNodeByPath, keys, messageForCode } from '../files/api'
import { browseLink, canDownload, filesLink, iconFor, parentPath, previewLink, type Node } from '../files/format'
import { pathFromSplat, type PreviewOrigin } from '../files/hooks'
import { QueryError } from '../files/parts'
import { officeKeys, openOfficeSession } from './api'
import { DocEditorFrame } from './DocEditorFrame'
import { canEditInEditor, extOf, legacyTarget } from './formats'

/** What to say when the server will not open the file, and whether trying again can help. */
function openProblem(e: unknown): { message: string; retry: boolean } {
  if (e instanceof ApiError) {
    if (e.status === 415) return { message: 'This type of file can’t be opened in the editor.', retry: false }
    if (e.code === 'scan_pending') return { message: messageForCode('scan_pending'), retry: true }
    if (e.code === 'scan_error') return { message: messageForCode('scan_error'), retry: false }
    if (e.code === 'quarantined') return { message: 'The virus scan found a threat. The file can’t be opened.', retry: false }
    if (e.status === 503 && e.code !== 'audit_unavailable') return { message: 'The editor isn’t available right now.', retry: true }
    if (e.status === 403) return { message: 'You don’t have permission to open this file.', retry: false }
  }
  return { message: errorMessage(e), retry: true }
}

function Editor({ node, back }: { node: Node; back: ReturnType<typeof filesLink> | { to: '/browse'; search: object } }) {
  const [attempt, setAttempt] = useState(0)
  const navigate = useNavigate()
  const openInDesktop = useOpenInApp()
  const qc = useQueryClient()
  const wanted = canEditInEditor(node) ? 'edit' : 'view'
  const session = useQuery({
    queryKey: officeKeys.open(node.id, attempt),
    queryFn: () => openOfficeSession(node.id, wanted, (navigator.language || 'en').split('-')[0]!),
    // One session per visit: a refetch would restart the editor under the person's hands.
    staleTime: Infinity,
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  })
  const close = useCallback(() => void navigate(back as never), [navigate, back])
  const reload = useCallback(() => setAttempt((a) => a + 1), [])

  // Saves arrive on the server after the editor closes, so the listings are stale by then.
  useEffect(
    () => () => {
      void qc.invalidateQueries({ queryKey: keys.nodesAll(node.project_id) })
      void qc.invalidateQueries({ queryKey: officeKeys.sessions(node.project_id) })
      void qc.invalidateQueries({ queryKey: ['file-node', node.project_id] })
    },
    [qc, node.project_id],
  )

  const ic = iconFor(node)
  const newFormat = legacyTarget(node.name)
  const editing = session.data?.mode === 'edit'
  const parentName = parentPath(node.path).split('/').pop() || 'the project'
  const problem = session.isError ? openProblem(session.error) : null
  // The document server being down must not take the preview away with it.
  const previewInstead =
    canDownload(node) && node.preview_kind && node.preview_kind !== 'none' ? (
      // Replaces the editor in history, so Back does not return to the failure.
      <Link className="btn btn--sm" {...previewLink(node.project_id, node.path)} state={(s: object) => s as never} replace>
        Preview instead
      </Link>
    ) : null

  return (
    <div className="office">
      <header className="viewer__bar" aria-label="Editor toolbar">
        <Link className="icon-btn" {...(back as ReturnType<typeof filesLink>)} aria-label={`Back to ${parentName}`}>
          <Icon name="chevron-left" size="lg" />
        </Link>
        <h1 className="viewer__title">
          <Icon name={ic.icon} size="lg" className={ic.className} />
          <span className="name">{node.name}</span>
        </h1>
        {session.data && <Badge variant={editing ? 'success' : 'outline'} icon={editing ? 'pencil' : 'eye'}>{editing ? 'Editing' : 'View only'}</Badge>}
        <div className="viewer__actions" style={{ marginLeft: 'auto' }}>
          {canDownload(node) && isDesktopApp() && (
            <Button icon="external-link" onClick={() => void openInDesktop(node)}>
              Open in desktop app
            </Button>
          )}
          {canDownload(node) && (
            <Button icon="download" onClick={() => downloadFile(node)}>
              Download
            </Button>
          )}
        </div>
      </header>
      {editing && newFormat && (
        <Banner tone="info" bar>
          Changes are saved to a new .{newFormat} file beside this one. The original .{extOf(node.name)} file stays as it is.
        </Banner>
      )}
      {session.data ? (
        <DocEditorFrame key={session.dataUpdatedAt} session={session.data} title={node.name} onClose={close} onReload={reload} fallback={previewInstead} />
      ) : problem ? (
        <div className="office__message">
          <Banner
            tone="warning"
            actions={
              problem.retry || previewInstead ? (
                <>
                  {problem.retry && (
                    <Button size="sm" onClick={() => void session.refetch()}>
                      Try again
                    </Button>
                  )}
                  {previewInstead}
                </>
              ) : undefined
            }
          >
            {problem.message}
          </Banner>
        </div>
      ) : (
        <div className="office__message">
          <EmptyState icon="loader" title="Opening the editor…">
            Getting {node.name} ready.
          </EmptyState>
          <Skeleton height={240} />
        </div>
      )}
    </div>
  )
}

function Loader({ projectId, path }: { projectId: string; path: string }) {
  const fromBrowse = useRouterState({ select: (s) => (s.location.state as PreviewOrigin).fromBrowse })
  const q = useQuery({ queryKey: ['file-node', projectId, path], queryFn: () => fetchNodeByPath(projectId, path) })
  if (q.isPending)
    return (
      <div className="page">
        <Skeleton height={32} width={320} />
        <Skeleton height={320} style={{ marginTop: 16 }} />
      </div>
    )
  if (q.isError) {
    if (q.error instanceof ApiError && q.error.status === 404) return <NotFoundPage />
    return (
      <div className="page">
        <QueryError error={q.error} onRetry={() => void q.refetch()} />
      </div>
    )
  }
  const node = q.data
  if (node.kind === 'dir') return <Navigate {...filesLink(projectId, node.path)} replace />
  const parent = parentPath(node.path)
  const explorer = browseLink(projectId, parent)
  const back = fromBrowse ? { to: explorer.to, search: { ...explorer.search, view: fromBrowse.view } } : filesLink(projectId, parent)
  return <Editor key={node.id} node={node} back={back} />
}

export function EditorRoute() {
  const params = useParams({ strict: false }) as { projectId?: string; _splat?: string }
  const path = pathFromSplat(params._splat)
  if (!params.projectId || !path) return <NotFoundPage />
  return <Loader key={`${params.projectId}:${path}`} projectId={params.projectId} path={path} />
}

/** True for the editor route, which takes the whole window. */
export const isEditorPath = (pathname: string) => /^\/p\/[^/]+\/edit\//.test(pathname)
