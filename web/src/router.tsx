import { createRootRoute, createRoute, createRouter, Outlet } from '@tanstack/react-router'
import { Shell } from './components/Shell'
import { AboutPage } from './routes/About'
import { HomePage } from './routes/Home'
import { LoginPage } from './routes/Login'
import { NotFoundPage } from './routes/NotFound'
import { Placeholder } from './routes/Placeholder'

const rootRoute = createRootRoute({ component: Outlet, notFoundComponent: NotFoundPage })

const loginRoute = createRoute({ getParentRoute: () => rootRoute, path: '/login', component: LoginPage })

// Layout route for signed-in pages.
// TODO(Phase 4): beforeLoad session check (GET /api/v1/auth/session); redirect to /login when signed out.
const shellRoute = createRoute({
  getParentRoute: () => rootRoute,
  id: 'shell',
  component: Shell,
  notFoundComponent: NotFoundPage,
})
const homeRoute = createRoute({ getParentRoute: () => shellRoute, path: '/', component: HomePage })
const aboutRoute = createRoute({ getParentRoute: () => shellRoute, path: '/about', component: AboutPage })

// Sidebar targets that later phases fill in.
const placeholders = (
  [
    ['/recent', 'Recent'],
    ['/starred', 'Starred'],
    ['/shares', 'Shared links'],
    ['/trash', 'Trash'],
    ['/connect', 'Connect a drive or FTP app'],
  ] as const
).map(([path, title]) =>
  createRoute({ getParentRoute: () => shellRoute, path, component: () => <Placeholder title={title} /> }),
)

const routeTree = rootRoute.addChildren([loginRoute, shellRoute.addChildren([homeRoute, aboutRoute, ...placeholders])])

export const router = createRouter({ routeTree, defaultPreload: 'intent' })
export { routeTree }

declare module '@tanstack/react-router' {
  interface Register {
    router: typeof router
  }
}
