// SPDX-License-Identifier: AGPL-3.0-only

import { createRoute, type AnyRoute } from '@tanstack/react-router'
import { shellRoute } from '../../routes/tree'
import { ActivityPage } from './ActivityPage'
import { TeamPage } from './TeamPage'

// Client team (master manages members and their project access) and client activity.
export const publicRoutes: AnyRoute[] = []
export const shellRoutes: AnyRoute[] = [
  createRoute({ getParentRoute: () => shellRoute, path: '/team', component: TeamPage }),
  createRoute({ getParentRoute: () => shellRoute, path: '/activity', component: ActivityPage }),
]
