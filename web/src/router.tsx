// SPDX-License-Identifier: AGPL-3.0-only

import { createRoute, createRouter } from '@tanstack/react-router'
import * as account from './features/account/routes'
import * as admin from './features/admin/routes'
import * as audit from './features/audit/routes'
import * as auth from './features/auth/routes'
import * as encrypted from './features/encrypted/routes'
import * as files from './features/files/routes'
import * as sharing from './features/sharing/routes'
import * as signing from './features/signing/routes'
import * as team from './features/team/routes'
import { AboutPage } from './routes/About'
import { HomePage } from './routes/Home'
import { LoginPage } from './routes/Login'
import { RouteError } from './routes/RouteError'
import { rootRoute, shellRoute } from './routes/tree'

// Each feature area owns its routes in src/features/<area>/routes.tsx; this file only assembles them.
const areas = [auth, account, team, files, sharing, signing, encrypted, admin, audit]

const loginRoute = createRoute({ getParentRoute: () => rootRoute, path: '/login', component: LoginPage })
const aboutRoute = createRoute({ getParentRoute: () => shellRoute, path: '/about', component: AboutPage })
// The files area replaces this when it provides '/'.
const hasHome = areas.some((a) => a.shellRoutes.some((r) => r.options && 'path' in r.options && r.options.path === '/'))
const homeRoute = hasHome ? [] : [createRoute({ getParentRoute: () => shellRoute, path: '/', component: HomePage })]

const routeTree = rootRoute.addChildren([
  loginRoute,
  ...areas.flatMap((a) => a.publicRoutes),
  shellRoute.addChildren([...homeRoute, aboutRoute, ...areas.flatMap((a) => a.shellRoutes)]),
])

export const router = createRouter({ routeTree, defaultPreload: 'intent', defaultErrorComponent: RouteError })
export { routeTree }

declare module '@tanstack/react-router' {
  interface Register {
    router: typeof router
  }
}
