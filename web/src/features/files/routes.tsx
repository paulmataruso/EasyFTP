// SPDX-License-Identifier: AGPL-3.0-only

import { createRoute } from '@tanstack/react-router'
import type { AnyRoute } from '@tanstack/react-router'
import { shellRoute } from '../../routes/tree'
import './files.css'
import { BrowsePage } from './BrowsePage'
import { FilesRoute } from './FilesPage'
import { HomePage } from './HomePage'
import { searchString } from './hooks'
import { PreviewRoute } from './PreviewPage'
import { RecentPage } from './RecentPage'
import { SearchPage } from './SearchPage'
import { StarredPage } from './StarredPage'
import { TrashPage } from './TrashPage'
import '../office/office.css'
import { EditorRoute } from '../office/EditorPage'

// Home, project file browser, recent, starred, trash, previews, uploads.
// publicRoutes: children of rootRoute (no sign-in). shellRoutes: children of shellRoute (signed in).
export const publicRoutes: AnyRoute[] = []

const homeRoute = createRoute({ getParentRoute: () => shellRoute, path: '/', component: HomePage })
const recentRoute = createRoute({ getParentRoute: () => shellRoute, path: '/recent', component: RecentPage })
const starredRoute = createRoute({ getParentRoute: () => shellRoute, path: '/starred', component: StarredPage })
const searchRoute = createRoute({
  getParentRoute: () => shellRoute,
  path: '/search',
  component: SearchPage,
  validateSearch: (s: Record<string, unknown>): { q?: string } => (typeof s.q === 'string' && s.q ? { q: s.q } : {}),
})
const trashRoute = createRoute({ getParentRoute: () => shellRoute, path: '/trash', component: TrashPage })
const filesRoute = createRoute({
  getParentRoute: () => shellRoute,
  path: '/p/$projectId/files/$',
  component: FilesRoute,
  validateSearch: (s: Record<string, unknown>): { view?: 'grid' } => (s.view === 'grid' ? { view: 'grid' } : {}),
})
const browseRoute = createRoute({
  getParentRoute: () => shellRoute,
  path: '/browse',
  component: BrowsePage,
  validateSearch: (s: Record<string, unknown>): { project?: string; path?: string; view?: 'grid' } => ({
    ...(typeof s.project === 'string' && s.project ? { project: s.project } : {}),
    // Always set: the raw value (a number for ?path=2024) is otherwise merged back in underneath.
    path: searchString(s.path) || undefined,
    ...(s.view === 'grid' ? { view: 'grid' as const } : {}),
  }),
})
const previewRoute = createRoute({ getParentRoute: () => shellRoute, path: '/p/$projectId/preview/$', component: PreviewRoute })
const editorRoute = createRoute({ getParentRoute: () => shellRoute, path: '/p/$projectId/edit/$', component: EditorRoute })

export const shellRoutes: AnyRoute[] = [homeRoute, recentRoute, starredRoute, searchRoute, trashRoute, filesRoute, browseRoute, previewRoute, editorRoute]
