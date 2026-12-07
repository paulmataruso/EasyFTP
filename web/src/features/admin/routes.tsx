// SPDX-License-Identifier: AGPL-3.0-only

import { createRoute, redirect, type AnyRoute } from '@tanstack/react-router'
import { shellRoute } from '../../routes/tree'
import { queryClient } from '../../queryClient'
import { sessionQuery } from '../../session'
import './admin.css'
import { AdminSharesPage } from './AdminShares'
import { ClientDetailPage } from './ClientDetail'
import { ClientsPage } from './Clients'
import { DashboardPage } from './Dashboard'
import { PeoplePage } from './People'
import { ProjectAccessPage } from './ProjectAccess'
import { ProjectsPage } from './Projects'
import { SettingsPage, firstSettingsSection } from './Settings'

// Company-side administration: dashboard, clients, projects, people, settings, shared links.
// /admin/audit and /admin/branding belong to other areas.
export const publicRoutes: AnyRoute[] = []

const r = (path: string, component: () => React.ReactElement) => createRoute({ getParentRoute: () => shellRoute, path, component })

const projectRedirect = createRoute({
  getParentRoute: () => shellRoute,
  path: '/admin/projects/$projectId',
  beforeLoad: ({ params }) => {
    throw redirect({ to: '/admin/projects/$projectId/access', params: { projectId: params.projectId }, replace: true })
  },
})

const settingsRedirect = createRoute({
  getParentRoute: () => shellRoute,
  path: '/admin/settings',
  beforeLoad: async () => {
    const s = await queryClient.ensureQueryData(sessionQuery)
    throw redirect({ to: '/admin/settings/$section', params: { section: firstSettingsSection(s) }, replace: true })
  },
})

export const shellRoutes: AnyRoute[] = [
  r('/admin', DashboardPage),
  r('/admin/clients', ClientsPage),
  r('/admin/clients/$clientId', ClientDetailPage),
  r('/admin/projects', ProjectsPage),
  projectRedirect,
  r('/admin/projects/$projectId/access', ProjectAccessPage),
  r('/admin/people', PeoplePage),
  settingsRedirect,
  r('/admin/settings/$section', SettingsPage),
  r('/admin/shares', AdminSharesPage),
]
