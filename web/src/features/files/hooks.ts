// SPDX-License-Identifier: AGPL-3.0-only

import { useQuery } from '@tanstack/react-query'
import { useRouterState } from '@tanstack/react-router'
import { useMemo, useState } from 'react'
import { useMediaQuery } from '../../components/useMediaQuery'
import { fetchFolderContext, keys } from './api'

export const useFolderContext = (projectId: string | undefined, path: string) =>
  useQuery({
    queryKey: keys.folder(projectId ?? '', path),
    queryFn: () => fetchFolderContext(projectId!, path),
    enabled: !!projectId,
  })

/**
 * A search value as text. The router JSON-parses the query string, so a hand-typed or shared
 * `?path=2024` (or `path=true`) arrives as a number or boolean.
 */
export const searchString = (v: unknown): string | undefined => (v == null ? undefined : String(v))

export const pathFromSplat = (splat: unknown) => {
  const s = searchString(splat)
  return s ? `/${s.replace(/^\/+|\/+$/g, '')}` : ''
}

/** The folder the user is looking at, derived from the URL (the shell's New menu lives outside the route). */
export function useCurrentFolderRoute(): { projectId: string; path: string } | null {
  const pathname = useRouterState({ select: (s) => s.location.pathname })
  const search = useRouterState({ select: (s) => s.location.search as { project?: unknown; path?: unknown } })
  if (pathname === '/browse') {
    const projectId = searchString(search.project)
    return projectId ? { projectId, path: pathFromSplat(search.path) } : null
  }
  const m = /^\/p\/([^/]+)\/files(?:\/(.*))?$/.exec(pathname)
  if (!m) return null
  let splat = m[2] ?? ''
  try {
    splat = decodeURIComponent(splat)
  } catch {
    /* keep raw */
  }
  return { projectId: m[1]!, path: pathFromSplat(splat) }
}

/** Set on the preview's history entry when it was opened from the explorer, so Back returns there. */
export interface PreviewOrigin {
  fromBrowse?: { view?: 'grid' }
  /** Open the preview with the signature setup already engaged (from the file menu). */
  startSigning?: boolean
}

export function usePreviewState() {
  const browsing = useRouterState({ select: (s) => s.location.pathname === '/browse' })
  const grid = useRouterState({ select: (s) => (s.location.search as { view?: unknown }).view === 'grid' })
  return useMemo(() => {
    const origin: PreviewOrigin = browsing ? { fromBrowse: grid ? { view: 'grid' } : {} } : {}
    return origin as Record<string, never>
  }, [browsing, grid])
}

export const TREE_KEY = 'ef-tree-open'

/** Below this width the tree is an overlay on top of the file list (the same query as panes.css). */
export const TREE_OVERLAY_QUERY = '(max-width: 1100px)'

/**
 * Whether the folder tree is shown. Wide screens: remembered in this browser, like the theme, and
 * open unless it was closed. Narrow screens, where it covers the files: closed until asked for,
 * and never written to the remembered choice.
 */
export function useTreeOpen(): [boolean, (open: boolean) => void] {
  const overlay = useMediaQuery(TREE_OVERLAY_QUERY)
  const [overlayOpen, setOverlayOpen] = useState(false)
  const [open, setOpen] = useState(() => {
    try {
      return localStorage.getItem(TREE_KEY) !== '0'
    } catch {
      return true
    }
  })
  const set = (next: boolean) => {
    setOpen(next)
    try {
      localStorage.setItem(TREE_KEY, next ? '1' : '0')
    } catch {
      /* storage unavailable */
    }
  }
  return overlay ? [overlayOpen, setOverlayOpen] : [open, set]
}

/**
 * Whether a right-hand panel (details, versions) is shown. Wide screens: open until closed. Narrow
 * screens, where it covers the content: closed until asked for.
 */
export function usePanelOpen(): [boolean, (open: boolean) => void] {
  const overlay = useMediaQuery(TREE_OVERLAY_QUERY)
  const [wideOpen, setWideOpen] = useState(true)
  const [overlayOpen, setOverlayOpen] = useState(false)
  return overlay ? [overlayOpen, setOverlayOpen] : [wideOpen, setWideOpen]
}
