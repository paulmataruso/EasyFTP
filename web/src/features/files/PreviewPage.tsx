// SPDX-License-Identifier: AGPL-3.0-only

import { useQuery } from '@tanstack/react-query'
import { Link, Navigate, useParams, useRouterState } from '@tanstack/react-router'
import { lazy, Suspense, useLayoutEffect, useRef, useState } from 'react'
import { ApiError } from '../../api/client'
import { Icon } from '../../components/Icon'
import { PANES } from '../../components/panes'
import { ResizablePane } from '../../components/ResizablePane'
import { Banner, Button, EmptyState, IconButton, Skeleton } from '../../components/ui'
import { NotFoundPage } from '../../routes/NotFound'
import { downloadFile } from './actions'
import { isDesktopApp } from '../../desktop/bridge'
import { useOpenInApp } from '../../desktop/openInApp'
import { fetchNodeByPath, keys } from './api'
import { browseLink, canDownload, filesLink, iconFor, parentPath, previewUrl, scanState, type Node } from './format'
import { pathFromSplat, usePanelOpen, type PreviewOrigin } from './hooks'
import { QueryError, ScanBanner } from './parts'
import { VersionsList } from './Versions'
import { canEditInEditor, canOpenInEditor, editorLink } from '../office/formats'
import { useSession } from '../../session'
import { CadStage } from '../cad/CadStage'
import { isPdfName } from '../signing/api'
import { canSendEncrypted } from '../encrypted/api'
import { EncryptedSendDialog } from '../encrypted/EncryptedSendDialog'
import { EncryptedShares } from '../encrypted/EncryptedShares'
import { SignatureRequests } from '../signing/SignatureRequests'
import { SignatureSetup } from '../signing/SignatureSetup'

// Each viewer is its own chunk, so three.js and the WASM libraries load only when such a file is opened.
const DxfView = lazy(() => import('../cad/DxfView'))
const MeshView = lazy(() => import('../cad/MeshView'))
const IfcView = lazy(() => import('../cad/IfcView'))
const DwfView = lazy(() => import('../cad/DwfView'))
const ConvertedCadView = lazy(() => import('../cad/ConvertedCadView'))
const RvtInfoCard = lazy(() => import('../cad/RvtInfoCard'))

/** Changes whenever the shown content may have: the node's modified time plus a counter bumped by a version restore. */
function usePreviewRev(node: Node): string {
  const bump = useQuery({ queryKey: keys.previewRev(node.id), queryFn: () => 0, staleTime: Infinity, gcTime: Infinity })
  return `${node.modified_at}.${node.version_count ?? 0}.${bump.data ?? 0}`
}

function TextPreview({ id, rev }: { id: string; rev: string }) {
  const q = useQuery({
    queryKey: ['preview-text', id, rev],
    queryFn: async () => {
      const res = await fetch(previewUrl(id, rev), { credentials: 'include' })
      if (!res.ok) throw new ApiError(res.status, 'The preview could not be loaded.')
      return res.text()
    },
  })
  if (q.isPending) return <Skeleton height={240} width={560} />
  if (q.isError) return <QueryError error={q.error} onRetry={() => void q.refetch()} />
  return (
    <pre className="viewer__text" tabIndex={0} aria-label="File contents">
      {q.data}
    </pre>
  )
}

/**
 * The browser's PDF viewer fits the page to the frame once, when it loads, and does not reliably re-fit when the
 * frame changes size afterwards (Chromium leaves the page off-centre or cut off under the versions panel). So the
 * frame loads only once its box has a settled width, and loads again when that width changes (versions panel
 * shown or hidden, window resized).
 */
function PdfFrame({ title, src }: { title: string; src: string }) {
  const box = useRef<HTMLDivElement>(null)
  const [width, setWidth] = useState<number | null>(typeof ResizeObserver === 'undefined' ? -1 : null)
  useLayoutEffect(() => {
    const el = box.current
    if (!el || typeof ResizeObserver === 'undefined') return
    let timer: ReturnType<typeof setTimeout> | undefined
    const measure = () => {
      const r = el.getBoundingClientRect()
      const next = r.width > 0 && r.height > 0 ? Math.round(r.width) : null
      clearTimeout(timer)
      timer = setTimeout(() => setWidth(next), 150)
    }
    const ro = new ResizeObserver(measure)
    ro.observe(el)
    return () => {
      ro.disconnect()
      clearTimeout(timer)
    }
  }, [])
  return (
    <div ref={box} className="viewer__frame-box">
      {width !== null && <iframe key={width} className="viewer__frame" title={title} src={src} />}
    </div>
  )
}

function Stage({ node, projectId }: { node: Node; projectId: string }) {
  const rev = usePreviewRev(node)
  const blocked = scanState(node) !== 'clean' || !allowsPreview(node)
  if (blocked && scanState(node) !== 'clean') return <ScanBanner node={node} />
  switch (node.preview_kind) {
    case 'cad2d':
      return <CadStage node={node} projectId={projectId} rev={rev} view={DxfView} />
    case 'model3d':
      return <CadStage node={node} projectId={projectId} rev={rev} view={MeshView} />
    case 'bim':
      return <CadStage node={node} projectId={projectId} rev={rev} view={IfcView} />
    case 'dwf':
      return <CadStage node={node} projectId={projectId} rev={rev} view={DwfView} />
    case 'cad2d_converted':
      return <CadStage node={node} projectId={projectId} rev={rev} view={ConvertedCadView} />
    case 'cad_info':
      // No geometry, so none of CadStage's WebGL gate.
      return (
        <Suspense fallback={<Skeleton height={240} width={560} />}>
          <RvtInfoCard node={node} rev={rev} />
        </Suspense>
      )
    case 'pdf':
      // Open parameters for the browser's PDF viewer: no thumbnail pane (it
      // crowds the preview pane), page fitted to the width.
      return <PdfFrame title={`Preview of ${node.name}`} src={`${previewUrl(node.id, rev)}#navpanes=0&view=FitH`} />
    case 'image':
      return (
        <div className="paper">
          <img src={previewUrl(node.id, rev)} alt={node.name} />
        </div>
      )
    case 'text':
      return <TextPreview id={node.id} rev={rev} />
    default:
      return (
        <EmptyState
          icon="file"
          title="No preview"
          actions={
            canDownload(node) ? (
              <Button variant="primary" icon="download" onClick={() => downloadFile(node)}>
                Download
              </Button>
            ) : undefined
          }
        >
          This file type can{'’'}t be previewed in the browser. Download it to open it.
        </EmptyState>
      )
  }
}

const allowsPreview = (n: Node) => n.permissions.includes('download')

function Viewer({ projectId, path }: { projectId: string; path: string }) {
  const [side, setSide] = usePanelOpen()
  const openInDesktop = useOpenInApp()
  const session = useSession()
  const fromBrowse = useRouterState({ select: (s) => (s.location.state as PreviewOrigin).fromBrowse })
  const startSigning = useRouterState({ select: (s) => (s.location.state as PreviewOrigin).startSigning })
  const [signing, setSigning] = useState(!!startSigning)
  const [encrypting, setEncrypting] = useState(false)
  const q = useQuery({ queryKey: ['file-node', projectId, path], queryFn: () => fetchNodeByPath(projectId, path) })
  if (q.isPending)
    return (
      <div className="page">
        <Skeleton height={32} width={320} />
        <Skeleton height={320} style={{ marginTop: 16 }} />
      </div>
    )
  // A failed refresh keeps the page, and with it any open dialog (such as a link and code shown once).
  const gone = q.error instanceof ApiError && q.error.status === 404
  if (q.isError && (!q.data || (gone && !encrypting))) {
    if (gone) return <NotFoundPage />
    return (
      <div className="page">
        <QueryError error={q.error} onRetry={() => void q.refetch()} />
      </div>
    )
  }
  const node = q.data
  if (node.kind === 'dir') return <Navigate {...filesLink(projectId, node.path)} replace />
  const ic = iconFor(node)
  const parent = parentPath(node.path)
  const parentName = node.breadcrumbs[node.breadcrumbs.length - 1]?.name ?? node.project.name
  const explorer = browseLink(projectId, parent)
  const back = fromBrowse ? { to: explorer.to, search: { ...explorer.search, view: fromBrowse.view } } : filesLink(projectId, parent)
  // The signed copy is saved beside the source and the link leaves the company, so it takes
  // download, upload and share together (the server checks the same).
  const canRequestSignature =
    isPdfName(node.name) && scanState(node) === 'clean' && session.features.sharing_enabled && (['download', 'upload', 'share'] as const).every((p) => node.permissions.includes(p))
  return (
    <div className="viewer viewer--shell">
      <header className="viewer__bar" aria-label="Viewer toolbar">
        <Link className="icon-btn" {...back} aria-label={`Back to ${parentName}`}>
          <Icon name="chevron-left" size="lg" />
        </Link>
        <div className="viewer__title">
          <Icon name={ic.icon} size="lg" className={ic.className} />
          <span className="name">{node.name}</span>
          {(node.version_count ?? 0) > 1 && <span className="badge badge--outline tag">v{node.version_count}</span>}
        </div>
        <div className="viewer__actions" style={{ marginLeft: 'auto' }}>
          {canOpenInEditor(node) && (
            <Link className="btn" {...editorLink(projectId, node.path)} state={(s: object) => s as never}>
              <Icon name={canEditInEditor(node) ? 'pencil' : 'eye'} />
              {canEditInEditor(node) ? 'Edit' : 'Open in editor'}
            </Link>
          )}
          {canRequestSignature && !signing && (
            <Button icon="pencil" onClick={() => setSigning(true)}>
              Get Signature
            </Button>
          )}
          {canSendEncrypted(node, session.features.sharing_enabled) && (
            <Button icon="lock" onClick={() => setEncrypting(true)}>
              Email Encrypted
            </Button>
          )}
          {canDownload(node) && isDesktopApp() && (
            <Button icon="external-link" onClick={() => void openInDesktop(node)}>
              Open in default app
            </Button>
          )}
          {canDownload(node) && (
            <Button icon="download" onClick={() => downloadFile(node)}>
              Download
            </Button>
          )}
          <IconButton icon="panel-right" aria-label={side ? 'Hide versions' : 'Show versions'} aria-pressed={side} active={side} onClick={() => setSide(!side)} />
        </div>
      </header>
      {encrypting && <EncryptedSendDialog node={node} onClose={() => setEncrypting(false)} />}
      {signing && canRequestSignature ? (
        <SignatureSetup node={node} onClose={() => setSigning(false)} />
      ) : (
        <div className="viewer__body">
          <main className="viewer__stage pane-center" aria-label="Document">
            <Stage node={node} projectId={projectId} />
          </main>
          {side && (
            <ResizablePane {...PANES.versions}>
            <aside className="viewer__side" aria-label="Versions">
              <h2>Versions</h2>
              {node.permissions.includes('download') ? <VersionsList node={node} /> : <Banner tone="info">You don{'’'}t have access to earlier versions.</Banner>}
              {isPdfName(node.name) && canDownload(node) && <SignatureRequests nodeId={node.id} embedded />}
              {canDownload(node) && node.permissions.includes('share') && <EncryptedShares nodeId={node.id} embedded />}
            </aside>
            </ResizablePane>
          )}
        </div>
      )}
    </div>
  )
}

export function PreviewRoute() {
  const params = useParams({ strict: false }) as { projectId?: string; _splat?: string }
  const path = pathFromSplat(params._splat)
  if (!params.projectId || !path) return <NotFoundPage />
  return (
    <>
      <Viewer key={`${params.projectId}:${path}`} projectId={params.projectId} path={path} />
    </>
  )
}
