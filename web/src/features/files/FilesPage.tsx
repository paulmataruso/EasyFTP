// SPDX-License-Identifier: AGPL-3.0-only

import { useInfiniteQuery, useQuery, useQueryClient } from '@tanstack/react-query'
import { useNavigate, useParams, useRouter, useSearch } from '@tanstack/react-router'
import { useCallback, useEffect, useMemo, useRef, useState, type DragEvent, type KeyboardEvent, type MouseEvent } from 'react'
import {
  Breadcrumbs,
  Button,
  DataTable,
  DropOverlay,
  EmptyState,
  IconButton,
  Menu,
  Seg,
  SelectionBar,
  Skeleton,
  Tiles,
  useToast,
  type Column,
  type Crumb,
  type MenuEntry,
  type SortState,
  type TileItem,
  DropdownMenu,
} from '../../components/ui'
import { NotFoundPage } from '../../routes/NotFound'
import { ApiError } from '../../api/client'
import { downloadFile, useNodeActions } from './actions'
import { fetchNodes, fetchUploadConfig, keys, type FolderContext, type SortKey } from './api'
import { FolderTree } from './FolderTree'
import { pathFromSplat, useFolderContext, usePanelOpen, usePreviewState, useTreeOpen } from './hooks'
import { NodeDetails } from './Details'
import {
  allows,
  allowsAll,
  browseLink,
  canDownload,
  filesLink,
  formatBytes,
  formatDate,
  iconFor,
  hasThumbnail,
  thumbnailUrl,
  type Node,
} from './format'
import { NameCell, TileThumb, QueryError } from './parts'
import { TreeToggle } from './TreeToggle'
import { copyLink } from './projectActions'
import { useContextMenu } from './useContextMenu'
import { editorNames, fetchOfficeSessions, officeKeys } from '../office/api'
import { usePendingConversions } from '../office/convertStore'
import { isOfficeName, openFileLink } from '../office/formats'
import { Icon } from '../../components/Icon'
import { collectDropped, startUploads } from './startUploads'

const SORT_COLUMNS: Record<string, SortKey> = { name: 'name', modified: 'modified', size: 'size' }

export function FilesRoute() {
  const params = useParams({ strict: false }) as { projectId?: string; _splat?: string }
  const projectId = params.projectId!
  const path = pathFromSplat(params._splat)
  const navigate = useNavigate()
  const [treeOpen, setTreeOpen] = useTreeOpen()
  // The tree sits outside the keyed folder view so it keeps its expanded folders while you move around.
  const root = useFolderContext(projectId, '')
  const folder = useFolderContext(projectId, path)
  return (
    <div className="workspace">
      {treeOpen && root.data && (
        <FolderTree
          projects={[{ id: projectId, name: root.data.name, permissions: root.data.permissions }]}
          current={{ projectId, path: folder.data?.path ?? path }}
          onOpen={(id, p) => void navigate(filesLink(id, p))}
          onClose={() => setTreeOpen(false)}
        />
      )}
      <FolderView
        key={`${projectId}:${path}`}
        projectId={projectId}
        path={path}
        folderLink={(p) => filesLink(projectId, p)}
        treeOpen={treeOpen}
        onTreeOpen={setTreeOpen}
      />
    </div>
  )
}

interface ViewProps {
  /** Where opening a folder (or a crumb) goes: the file browser or the cross-project explorer. */
  folderLink: (path: string) => ReturnType<typeof filesLink> | ReturnType<typeof browseLink>
  treeOpen: boolean
  onTreeOpen: (open: boolean) => void
  /** Crumbs above the project. */
  leadCrumbs?: Crumb[]
}

/** One folder's file list and details panel. Its parent provides the `.workspace` row. */
export function FolderView({ projectId, path, ...rest }: ViewProps & { projectId: string; path: string }) {
  const navigate = useNavigate()
  const search = useSearch({ strict: false }) as { view?: string }
  const view = search.view === 'grid' ? 'grid' : 'list'
  const folder = useFolderContext(projectId, path)
  const [sort, setSort] = useState<SortState>({ columnId: 'name', direction: 'ascending' })

  if (folder.isPending)
    return (
      <div className="page">
        <Skeleton height={24} width={320} />
        <Skeleton height={240} style={{ marginTop: 16 }} />
      </div>
    )
  // A failed refresh keeps the folder, and with it any open dialog (such as a link and code shown once).
  const gone = folder.error instanceof ApiError && folder.error.status === 404
  if (folder.isError && (gone || !folder.data)) {
    // NotFoundPage brings its own .page.
    if (gone) return <NotFoundPage />
    return (
      <div className="page">
        <QueryError error={folder.error} onRetry={() => void folder.refetch()} />
      </div>
    )
  }
  return (
    <Browser
      {...rest}
      ctx={folder.data}
      view={view}
      sort={sort}
      onSort={setSort}
      onView={(v) => void navigate({ to: '.', search: ((prev: object) => ({ ...prev, view: v === 'grid' ? 'grid' : undefined })) as never })}
    />
  )
}

/** What happens to a dropped file whose name is already taken, by the company's upload setting. */
const DROP_NOTE: Record<'prompt' | 'replace' | 'keep_both' | 'skip', string> = {
  prompt: 'If a file with the same name is already here, you will be asked what to do.',
  replace: 'Files with the same name become a new version. Older versions stay in history.',
  keep_both: 'Files with the same name are kept as separate copies.',
  skip: 'Files with the same name are skipped.',
}

type BrowserProps = ViewProps & { ctx: FolderContext; view: 'list' | 'grid'; sort: SortState; onSort: (s: SortState) => void; onView: (v: 'list' | 'grid') => void }

function Browser({ ctx, view, sort, onSort, onView, folderLink, treeOpen, onTreeOpen, leadCrumbs = [] }: BrowserProps) {
  const navigate = useNavigate()
  const router = useRouter()
  const actions = useNodeActions()
  const notify = useToast()
  const crumbMenu = useContextMenu()
  const [selected, setSelected] = useState<Set<string>>(new Set())
  const [detailsOpen, setDetailsOpen] = usePanelOpen()
  const [dragging, setDragging] = useState<number | null>(null)
  const dragDepth = useRef(0)
  // The same setting startUploads reads; shared cache key, so no extra request in practice.
  const uploadConfig = useQuery({ queryKey: keys.uploadConfig(), queryFn: fetchUploadConfig, staleTime: 5 * 60_000 })
  const dropNote = DROP_NOTE[uploadConfig.data?.default_conflict ?? 'prompt']
  const [menu, setMenu] = useState<{ x: number; y: number; nodes: Node[] } | null>(null)

  const sortKey = SORT_COLUMNS[sort.columnId] ?? 'name'
  const order = sort.direction === 'ascending' ? 'asc' : 'desc'
  const q = useInfiniteQuery({
    queryKey: keys.nodes(ctx.projectId, ctx.folderId, sortKey, order),
    queryFn: ({ pageParam }) => fetchNodes(ctx.projectId, ctx.folderId, sortKey, order, pageParam),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    // Files wait for the virus scan; keep checking while any are pending.
    refetchInterval: (query) => (query.state.data?.pages.some((p) => p.items.some((n) => n.scan_status === 'pending')) ? 4000 : false),
  })
  const nodes = useMemo(() => q.data?.pages.flatMap((p) => p.items) ?? [], [q.data])
  const totals = q.data?.pages[0]?.totals
  // Who has which file open in the editor; asked only while the folder holds office files.
  const sessions = useQuery({
    queryKey: officeKeys.sessions(ctx.projectId),
    queryFn: () => fetchOfficeSessions(ctx.projectId),
    enabled: nodes.some((n) => n.kind === 'file' && isOfficeName(n.name)),
    refetchInterval: 10_000,
    retry: false,
  })
  const editing = useMemo(() => new Map((sessions.data?.items ?? []).map((s) => [s.node_id, editorNames(s.users)])), [sessions.data])
  // A session that ends has usually just saved: show the new version (or the new file).
  const qc = useQueryClient()
  const openBefore = useRef<string[]>([])
  useEffect(() => {
    if (openBefore.current.some((id) => !editing.has(id))) void qc.invalidateQueries({ queryKey: keys.nodesAll(ctx.projectId) })
    openBefore.current = [...editing.keys()]
  }, [editing, qc, ctx.projectId])
  const converting = usePendingConversions()
  const noteFor = (n: Node) => {
    const who = editing.get(n.id)
    const targets = converting[n.id]
    if (who) return `Editing: ${who}`
    if (targets) return `Converting to ${targets.map((t) => t.toUpperCase()).join(', ')}…`
    return null
  }
  const selectedNodes = nodes.filter((n) => selected.has(n.id))
  const canUpload = ctx.permissions.includes('upload')
  const destination = [...ctx.crumbs.map((c) => c.name), ...(ctx.folderId ? [ctx.name] : [])].join(' › ')
  const location = destination

  const previewState = usePreviewState()
  const open = useCallback(
    (n: Node) => void navigate(n.kind === 'dir' ? folderLink(n.path) : { ...openFileLink(ctx.projectId, n), state: previewState }),
    [navigate, folderLink, ctx.projectId, previewState],
  )

  useEffect(() => {
    if (!menu) return
    const close = (e: Event) => {
      if (!(e.target as HTMLElement).closest('[role="menu"]')) setMenu(null)
    }
    document.addEventListener('pointerdown', close)
    return () => document.removeEventListener('pointerdown', close)
  }, [menu])

  const menuFor = (list: Node[]) => actions.menuFor(list, { projectName: ctx.projectName, onOpen: open })

  const columns: Column<Node>[] = [
    {
      id: 'name',
      header: 'Name',
      headerLabel: 'name',
      sortable: true,
      cell: (n) => <NameCell node={n} note={noteFor(n) && (<span className="meta office-note"><Icon name={editing.has(n.id) ? 'pencil' : 'loader'} size="sm" />{noteFor(n)}</span>)} to={<a href="#open" onClick={(e) => { e.preventDefault(); open(n) }} style={{ color: 'inherit' }}>{n.name}</a>} />,
    },
    { id: 'modified', header: 'Modified', headerLabel: 'modified date', sortable: true, width: '180px', cell: (n) => formatDate(n.modified_at) },
    { id: 'by', header: 'Modified by', width: '170px', cell: (n) => n.modified_by?.display_name ?? '—' },
    { id: 'size', header: 'Size', headerLabel: 'size', sortable: true, numeric: true, width: '100px', cell: (n) => (n.kind === 'dir' ? '—' : formatBytes(n.size_bytes)) },
  ]

  const onContextMenu = (e: MouseEvent) => {
    const el = (e.target as HTMLElement).closest<HTMLElement>('tr[data-row-id], .tile')
    if (!el) return
    let node: Node | undefined
    if (el.dataset.rowId) node = nodes.find((n) => n.id === el.dataset.rowId)
    else node = nodes[Array.from(el.parentElement?.querySelectorAll('.tile') ?? []).indexOf(el)]
    if (!node) return
    e.preventDefault()
    const target = selected.has(node.id) ? selectedNodes : [node]
    if (!selected.has(node.id)) setSelected(new Set([node.id]))
    setMenu({ x: e.clientX, y: e.clientY, nodes: target })
  }

  const onKeyDown = (e: KeyboardEvent) => {
    if ((e.target as HTMLElement).closest('input, button, [role="menu"], dialog')) return
    if (e.key === 'Delete' && selectedNodes.length > 0 && allowsAll(selectedNodes, 'delete')) actions.remove(selectedNodes)
    if (e.key === 'F2' && selectedNodes.length === 1 && allows(selectedNodes[0]!, 'rename')) actions.rename(selectedNodes[0]!)
  }

  // Drag and drop upload.
  const hasFiles = (e: DragEvent) => Array.from(e.dataTransfer.types).includes('Files')
  const onDragEnter = (e: DragEvent) => {
    if (!canUpload || !hasFiles(e)) return
    e.preventDefault()
    dragDepth.current++
    setDragging(e.dataTransfer.items.length || 1)
  }
  const onDragOver = (e: DragEvent) => {
    if (canUpload && hasFiles(e)) e.preventDefault()
  }
  const onDragLeave = () => {
    dragDepth.current = Math.max(0, dragDepth.current - 1)
    if (dragDepth.current === 0) setDragging(null)
  }
  const onDrop = (e: DragEvent) => {
    if (!canUpload || !hasFiles(e)) return
    e.preventDefault()
    dragDepth.current = 0
    setDragging(null)
    void collectDropped(e.dataTransfer).then((entries) => startUploads(entries, { projectId: ctx.projectId, parentId: ctx.folderId, label: ctx.name }))
  }

  const single = selectedNodes.length === 1 ? selectedNodes[0]! : null
  const detailsNode = detailsOpen ? single : null
  const tiles: TileItem[] = nodes.map((n) => {
    const ic = iconFor(n)
    const thumb = hasThumbnail(n)
    return {
      id: n.id,
      name: n.name,
      sub: noteFor(n) ?? (n.kind === 'dir' ? `${n.child_count ?? 0} items` : n.scan_status === 'pending' ? 'Checking for viruses…' : n.scan_status === 'infected' ? 'Quarantined' : formatBytes(n.size_bytes)),
      icon: ic.icon,
      iconClassName: ic.className,
      tag: n.kind === 'file' && (n.version_count ?? 0) > 1 ? `v${n.version_count}` : undefined,
      thumb: thumb ? <TileThumb src={thumbnailUrl(n.id)} icon={ic.icon} className={ic.className} /> : undefined,
    }
  })

  const crumbItems = [
    ...leadCrumbs,
    ...ctx.crumbs.map((c) => ({ label: c.name, href: router.buildLocation(folderLink(c.path)).href, onClick: () => void navigate(folderLink(c.path)) })),
  ]
  const crumbMenuFor = (c: Crumb): MenuEntry[] => {
    const items: MenuEntry[] = []
    if (c.onClick) items.push({ id: 'open', label: 'Open', icon: 'folder-open', onSelect: c.onClick })
    if (c.href) {
      const abs = new URL(c.href, window.location.origin).href
      items.push({ id: 'newtab', label: 'Open in new tab', icon: 'external-link', onSelect: () => window.open(abs, '_blank', 'noopener,noreferrer') })
      items.push({ id: 'copy', label: 'Copy link', icon: 'link', onSelect: () => void copyLink(abs, notify) })
    }
    return items
  }

  return (
    <>
      <section
        className="content pane-center"
        aria-label="Files"
        style={{ position: 'relative' }}
        onContextMenu={onContextMenu}
        onKeyDown={onKeyDown}
        onDragEnter={onDragEnter}
        onDragOver={onDragOver}
        onDragLeave={onDragLeave}
        onDrop={onDrop}
      >
        <div className="page-head">
          <TreeToggle open={treeOpen} onChange={onTreeOpen} />
          <Breadcrumbs items={crumbItems} current={ctx.name} onItemContextMenu={(e, c) => crumbMenu.open(e, crumbMenuFor(c))} />
          <div className="page-head__actions">
            <Seg
              label="View"
              value={view}
              onChange={onView}
              options={[
                { value: 'list', icon: 'list', ariaLabel: 'List view' },
                { value: 'grid', icon: 'layout-grid', ariaLabel: 'Grid view' },
              ]}
            />
            <IconButton icon="panel-right" aria-label="Details" aria-controls={detailsNode ? "details-panel" : undefined} aria-expanded={detailsOpen} aria-pressed={detailsOpen} active={detailsOpen} onClick={() => setDetailsOpen(!detailsOpen)} />
          </div>
        </div>

        {selectedNodes.length > 0 && (
          <div className="selection-overlay">
          <SelectionBar count={selectedNodes.length} onClear={() => setSelected(new Set())}>
            {/* Narrow windows start with the panel closed, and this bar covers the header's toggle. */}
            {single && !detailsOpen && (
              <Button variant="ghost" size="sm" icon="panel-right" onClick={() => setDetailsOpen(true)}>
                Show details
              </Button>
            )}
            {single && single.kind === 'file' && canDownload(single) && (
              <Button variant="ghost" size="sm" icon="download" onClick={() => downloadFile(single)}>
                Download
              </Button>
            )}
            {(selectedNodes.length > 1 || single?.kind === 'dir') && allowsAll(selectedNodes, 'download') && (
              <Button variant="ghost" size="sm" icon="file-down" onClick={() => void actions.zip(selectedNodes)} disabled={actions.busy}>
                Download as zip
              </Button>
            )}
            {single && actions.canShare(single) && (
              <Button variant="ghost" size="sm" icon="link" onClick={() => actions.share(single)}>
                Share link
              </Button>
            )}
            {single && actions.canSendEncrypted(single) && (
              <Button variant="ghost" size="sm" icon="lock" onClick={() => actions.sendEncrypted(single)}>
                Email Encrypted
              </Button>
            )}
            {allowsAll(selectedNodes, 'rename') && (
              <Button variant="ghost" size="sm" icon="folder-input" onClick={() => actions.move(selectedNodes, ctx.projectName)}>
                Move
              </Button>
            )}
            {allowsAll(selectedNodes, 'copy') && (
              <Button variant="ghost" size="sm" icon="copy" onClick={() => actions.copy(selectedNodes, ctx.projectName)}>
                Copy
              </Button>
            )}
            {single && allows(single, 'rename') && (
              <Button variant="ghost" size="sm" icon="pencil" onClick={() => actions.rename(single)}>
                Rename
              </Button>
            )}
            {allowsAll(selectedNodes, 'delete') && (
              <Button variant="danger-quiet" size="sm" icon="trash-2" onClick={() => actions.remove(selectedNodes)}>
                Delete
              </Button>
            )}
          </SelectionBar>
          </div>
        )}

        {q.isPending ? (
          <div style={{ padding: 'var(--space-6)' }}>
            <Skeleton height={32} />
            <Skeleton height={32} style={{ marginTop: 8 }} />
            <Skeleton height={32} style={{ marginTop: 8 }} />
          </div>
        ) : q.isError ? (
          <div style={{ padding: 'var(--space-6)' }}>
            <QueryError error={q.error} onRetry={() => void q.refetch()} />
          </div>
        ) : nodes.length === 0 ? (
          <EmptyState icon="folder-open" title="This folder is empty" tight={false}>
            {canUpload ? 'Drag files here, or use New to upload files or create a folder.' : 'Nothing has been added here yet.'}
          </EmptyState>
        ) : view === 'grid' ? (
          <>
            <Tiles
              label={`Contents of ${ctx.name}`}
              items={tiles}
              selectedIds={selected}
              onSelectionChange={setSelected}
              onActivate={(t) => {
                const n = nodes.find((x) => x.id === t.id)
                if (n) open(n)
              }}
            />
            {q.hasNextPage && (
              <div style={{ textAlign: 'center', padding: 'var(--space-4)' }}>
                <Button onClick={() => void q.fetchNextPage()} disabled={q.isFetchingNextPage}>
                  {q.isFetchingNextPage ? 'Loading…' : 'Load more'}
                </Button>
              </div>
            )}
          </>
        ) : (
          <DataTable
            label={`Contents of ${ctx.name}`}
            columns={columns}
            rows={nodes}
            getRowId={(n) => n.id}
            getRowLabel={(n) => n.name}
            selectedIds={selected}
            onSelectionChange={setSelected}
            sort={sort}
            onSortChange={onSort}
            onRowActivate={open}
            busy={q.isFetching}
            rowActions={(n) => (
              <>
                {canDownload(n) && <IconButton icon="download" size="sm" aria-label={`Download ${n.name}`} onClick={() => downloadFile(n)} />}
                <DropdownMenu
                  label={`Actions for ${n.name}`}
                  align="end"
                  items={menuFor([n])}
                  trigger={(p) => <IconButton {...p} icon="ellipsis" size="sm" aria-label={`More actions for ${n.name}`} />}
                />
              </>
            )}
            footer={
              <>
                <span>
                  {totals ? `${totals.folders} ${totals.folders === 1 ? 'folder' : 'folders'}, ${totals.files} ${totals.files === 1 ? 'file' : 'files'}` : ''}
                  {q.hasNextPage && (
                    <>
                      {' '}
                      <Button variant="ghost" size="sm" onClick={() => void q.fetchNextPage()} disabled={q.isFetchingNextPage}>
                        {q.isFetchingNextPage ? 'Loading…' : 'Load more'}
                      </Button>
                    </>
                  )}
                </span>
                <span>{totals ? formatBytes(totals.bytes) : ''}</span>
              </>
            }
          />
        )}

        {dragging != null && (
          <DropOverlay fileCount={dragging} destination={destination} note={dropNote} />
        )}
        {menu && (
          <Menu
            key={`${menu.x}:${menu.y}`}
            label="Actions"
            items={menuFor(menu.nodes)}
            onClose={() => setMenu(null)}
            style={{ position: 'fixed', left: menu.x, top: menu.y }}
          />
        )}
        {crumbMenu.node}
        {actions.dialogs}
      </section>
      {detailsNode && <NodeDetails key={detailsNode.id} node={detailsNode} location={location} onClose={() => setDetailsOpen(false)} />}
    </>
  )
}

