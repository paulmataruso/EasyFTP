// SPDX-License-Identifier: AGPL-3.0-only

import { createRootRoute, createRoute, redirect } from '@tanstack/react-router'
import { RootLayout } from '../pageTitle'
import { Shell } from '../components/Shell'
import { queryClient } from '../queryClient'
import { isUnauthenticated, sessionQuery } from '../session'
import { NotFoundPage } from './NotFound'
import { RouteError } from './RouteError'

export const rootRoute = createRootRoute({ component: RootLayout, notFoundComponent: NotFoundPage })

/** Layout route for every signed-in page. Signed-out visitors go to /login. */
export const shellRoute = createRoute({
  getParentRoute: () => rootRoute,
  id: 'shell',
  component: Shell,
  errorComponent: RouteError,
  notFoundComponent: NotFoundPage,
  beforeLoad: async ({ location }) => {
    const session = await queryClient.ensureQueryData(sessionQuery).catch((e: unknown) => {
      if (isUnauthenticated(e)) throw redirect({ to: '/login' })
      throw e
    })
    // An admin-set or expired password must be changed before anything else.
    if (session.user.must_change_password && location.pathname !== '/account/password-required')
      throw redirect({ to: '/account/password-required' })
  },
})
