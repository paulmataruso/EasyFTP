// SPDX-License-Identifier: AGPL-3.0-only

import { useQuery } from '@tanstack/react-query'
import { useRouterState } from '@tanstack/react-router'
import { fetchFolderContext, keys } from './api'

export const useFolderContext = (projectId: string | undefined, path: string) =>
  useQuery({
    queryKey: keys.folder(projectId ?? '', path),
    queryFn: () => fetchFolderContext(projectId!, path),
    enabled: !!projectId,
  })

export const pathFromSplat = (splat: string | undefined) => (splat ? `/${splat.replace(/^\/+|\/+$/g, '')}` : '')


/** The folder the user is looking at, derived from the URL (the shell's New menu lives outside the route). */
export function useCurrentFolderRoute(): { projectId: string; path: string } | null {
  const pathname = useRouterState({ select: (s) => s.location.pathname })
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
