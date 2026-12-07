// SPDX-License-Identifier: AGPL-3.0-only

import { createRoute, type AnyRoute } from '@tanstack/react-router'
import { rootRoute, shellRoute } from '../../routes/tree'
import { PublicSharePage } from './PublicSharePage'
import { SharesPage, type SharesSearch } from './SharesPage'

export { CreateShareDialog, type CreateShareDialogProps } from './CreateShareDialog'

const str = (v: unknown) => (typeof v === 'string' && v ? v : undefined)

// /shares?node=<id>&name=<label>&project=<id> opens the create dialog for that node.
const sharesRoute = createRoute({
  getParentRoute: () => shellRoute,
  path: '/shares',
  validateSearch: (s: Record<string, unknown>): SharesSearch => ({ node: str(s.node), name: str(s.name), project: str(s.project) }),
  component: function Shares() {
    return <SharesPage search={sharesRoute.useSearch()} />
  },
})

const publicShareRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/s/$token',
  component: function PublicShare() {
    return <PublicSharePage token={publicShareRoute.useParams().token} />
  },
})

// Shared links (signed-in list) and the public share and upload-request pages.
export const publicRoutes: AnyRoute[] = [publicShareRoute]
export const shellRoutes: AnyRoute[] = [sharesRoute]
