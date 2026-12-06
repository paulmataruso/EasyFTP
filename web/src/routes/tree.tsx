import { createRootRoute, createRoute, Outlet, redirect } from '@tanstack/react-router'
import { Shell } from '../components/Shell'
import { queryClient } from '../queryClient'
import { isUnauthenticated, sessionQuery } from '../session'
import { NotFoundPage } from './NotFound'

export const rootRoute = createRootRoute({ component: Outlet, notFoundComponent: NotFoundPage })

/** Layout route for every signed-in page. Signed-out visitors go to /login. */
export const shellRoute = createRoute({
  getParentRoute: () => rootRoute,
  id: 'shell',
  component: Shell,
  notFoundComponent: NotFoundPage,
  beforeLoad: async () => {
    try {
      await queryClient.ensureQueryData(sessionQuery)
    } catch (e) {
      if (isUnauthenticated(e)) throw redirect({ to: '/login' })
      throw e
    }
  },
})
