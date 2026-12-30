// SPDX-License-Identifier: AGPL-3.0-only

import { PANES } from '../../components/panes'
import { ResizablePane } from '../../components/ResizablePane'
import { skipToken, useQuery } from '@tanstack/react-query'
import { useEffect, useRef, useState, type KeyboardEvent, type ReactNode } from 'react'
import { Icon } from '../../components/Icon'
import { IconButton, Skeleton } from '../../components/ui'
import { fetchFolders, keys } from './api'

export const TREE_ID = 'folder-tree-panel'

/** A top-level node of the tree. The file browser passes one project, the explorer passes all of them. */
export interface TreeProject {
  id: string
  name: string
  permissions: readonly string[]
}

export interface TreeLocation {
  projectId: string
  /** "" = project root, otherwise "/a/b". */
  path: string
}

const keyOf = (projectId: string, path: string) => `${projectId}:${path}`

/** The keys of the folder itself and everything above it. */
function trail({ projectId, path }: TreeLocation): string[] {
  const out = [keyOf(projectId, '')]
  let acc = ''
  for (const part of path.split('/').filter(Boolean)) {
    acc += `/${part}`
    out.push(keyOf(projectId, acc))
  }
  return out
}

interface TreeState {
  current: TreeLocation | null
  expanded: ReadonlySet<string>
  tabbable: string
  /** Folder id to when it was deleted or moved away. */
  removed: Readonly<Record<string, number>>
  toggle: (key: string) => void
  focus: (key: string) => void
  open: (projectId: string, path: string) => void
}

export function FolderTree({
  projects,
  current,
  onOpen,
  onClose,
  children,
}: {
  projects: readonly TreeProject[]
  current: TreeLocation | null
  onOpen: (projectId: string, path: string) => void
  onClose: () => void
  /** Loading or error state for the list of roots. */
  children?: ReactNode
}) {
  const here = current ? keyOf(current.projectId, current.path) : ''
  const [state, setState] = useState(() => ({ here, expanded: new Set(current ? trail(current) : []), focused: '' }))
  // The path to the open folder stays expanded; follow the address bar without an effect.
  if (state.here !== here) setState({ here, expanded: new Set([...state.expanded, ...(current ? trail(current) : [])]), focused: '' })

  const removed = useQuery<Record<string, number>>({ queryKey: keys.treeRemoved(), queryFn: skipToken }).data

  // If the item holding the Tab stop is not on screen (its folder went away, or the open project is
  // not in the list), hand the stop to the first root. Branches load on their own, so watch the DOM.
  const scroll = useRef<HTMLDivElement>(null)
  const firstRoot = projects[0] ? keyOf(projects[0].id, '') : ''
  useEffect(() => {
    const el = scroll.current
    if (!el || !firstRoot) return
    const ensureTabStop = () => {
      if (el.querySelector('[role="treeitem"]') && !el.querySelector('[role="treeitem"][tabindex="0"]')) setState((s) => ({ ...s, focused: firstRoot }))
    }
    ensureTabStop()
    const observer = new MutationObserver(ensureTabStop)
    observer.observe(el, { childList: true, subtree: true })
    return () => observer.disconnect()
  })

  const tree: TreeState = {
    removed: removed ?? {},
    current,
    expanded: state.expanded,
    tabbable: state.focused || keyOf(current?.projectId ?? projects[0]?.id ?? '', ''),
    toggle: (key) =>
      setState((s) => {
        const expanded = new Set(s.expanded)
        if (!expanded.delete(key)) expanded.add(key)
        return { ...s, expanded, focused: key }
      }),
    focus: (key) => setState((s) => (s.focused === key ? s : { ...s, focused: key })),
    open: onOpen,
  }

  const onKeyDown = (e: KeyboardEvent<HTMLUListElement>) => {
    const items = Array.from(e.currentTarget.querySelectorAll<HTMLElement>('[role="treeitem"]'))
    const at = items.indexOf(e.target as HTMLElement)
    const next = e.key === 'ArrowDown' ? at + 1 : e.key === 'ArrowUp' ? at - 1 : e.key === 'Home' ? 0 : e.key === 'End' ? items.length - 1 : null
    if (next === null) return
    e.preventDefault()
    items[next]?.focus()
  }

  return (
    <ResizablePane {...PANES.tree}>
    <aside className="ftree" id={TREE_ID} aria-label="Folder tree">
      <div className="ftree__head">
        <span className="ftree__title">Folders</span>
        <span className="ftree__close">
          <IconButton icon="x" size="sm" aria-label="Close folder tree" onClick={onClose} />
        </span>
      </div>
      <div className="ftree__scroll" ref={scroll}>
        {children}
        {projects.length > 0 && (
          <ul className="ftree__list" role="tree" aria-label="Folders" onKeyDown={onKeyDown}>
            {projects.map((p) => (
              <Branch key={p.id} tree={tree} projectId={p.id} folderId={null} path="" name={p.name} level={1} canExpand={p.permissions.includes('list')} />
            ))}
          </ul>
        )}
      </div>
    </aside>
    </ResizablePane>
  )
}

function Branch({
  tree,
  projectId,
  folderId,
  path,
  name,
  level,
  canExpand,
  listedAt = 0,
}: {
  tree: TreeState
  projectId: string
  folderId: string | null
  path: string
  name: string
  level: number
  canExpand: boolean
  /** When the parent listing that names this folder was fetched. */
  listedAt?: number
}) {
  const key = keyOf(projectId, path)
  // Deleted or moved since that listing: don't ask the server for its children.
  const stale = folderId !== null && (tree.removed[folderId] ?? -1) >= listedAt
  const wanted = !stale && canExpand && tree.expanded.has(key)
  const q = useQuery({
    // Its own key shape: the folder view caches the same listing as an infinite query.
    queryKey: [...keys.nodes(projectId, folderId, 'name', 'asc'), 'tree'],
    queryFn: () => fetchFolders(projectId, folderId),
    enabled: wanted,
  })
  const expandable = canExpand && q.data?.length !== 0
  const expanded = expandable && wanted
  const active = tree.current?.projectId === projectId && tree.current.path === path
  const indent = (n: number) => ({ paddingLeft: `calc(var(--space-1) + ${n - 1} * var(--space-4))` })

  const onKeyDown = (e: KeyboardEvent<HTMLButtonElement>) => {
    const item = e.currentTarget
    if (e.key === 'ArrowRight' && expandable) {
      e.preventDefault()
      if (!expanded) tree.toggle(key)
      else item.parentElement?.querySelector<HTMLElement>(':scope > ul [role="treeitem"]')?.focus()
    } else if (e.key === 'ArrowLeft') {
      e.preventDefault()
      if (expanded) tree.toggle(key)
      else item.closest('[role="group"]')?.parentElement?.querySelector<HTMLElement>(':scope > [role="treeitem"]')?.focus()
    }
  }

  return (
    <li role="none">
      <button
        type="button"
        role="treeitem"
        className={active ? 'nav-item ftree__item is-active' : 'nav-item ftree__item'}
        style={indent(level)}
        aria-level={level}
        aria-selected={active}
        aria-expanded={expandable ? expanded : undefined}
        tabIndex={tree.tabbable === key ? 0 : -1}
        title={name}
        onFocus={() => tree.focus(key)}
        onKeyDown={onKeyDown}
        onClick={() => tree.open(projectId, path)}
      >
        {/* A pointer shortcut only; the keyboard uses the arrow keys on the item. */}
        <span
          className="ftree__twisty"
          aria-hidden="true"
          onClick={(e) => {
            if (!expandable) return
            e.stopPropagation()
            tree.toggle(key)
          }}
        >
          {expandable && <Icon name={expanded ? 'chevron-down' : 'chevron-right'} size="sm" />}
        </span>
        <Icon name="folder" className="icon--folder" />
        <span className="label">{name}</span>
      </button>
      {expanded && (
        <ul className="ftree__list" role="group" aria-busy={q.isPending || undefined}>
          {q.isPending && (
            <li role="none" style={indent(level + 2)}>
              <Skeleton height={16} width={96} />
            </li>
          )}
          {q.isError && (
            <li role="none">
              <button type="button" role="treeitem" className="nav-item ftree__item" style={indent(level + 1)} aria-level={level + 1} aria-selected={false} tabIndex={-1} onClick={() => void q.refetch()}>
                <Icon name="refresh-cw" />
                <span className="label">Couldn{'\u2019'}t load folders. Retry</span>
              </button>
            </li>
          )}
          {q.data?.map((n) => (
            <Branch
              key={n.id}
              tree={tree}
              projectId={projectId}
              folderId={n.id}
              path={n.path}
              name={n.name}
              level={level + 1}
              listedAt={q.dataUpdatedAt}
              canExpand={n.permissions.includes('list') && n.child_count !== 0}
            />
          ))}
        </ul>
      )}
    </li>
  )
}
