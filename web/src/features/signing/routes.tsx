// SPDX-License-Identifier: AGPL-3.0-only

import { createRoute, type AnyRoute } from '@tanstack/react-router'
import { rootRoute } from '../../routes/tree'
import { PublicSignPage } from './PublicSignPage'
import './signing.css'

const signRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/sign/$token',
  component: function PublicSign() {
    const { token } = signRoute.useParams()
    return <PublicSignPage key={token} token={token} />
  },
})

// The public signing page. The owner's side lives in the file preview and details panel.
export const publicRoutes: AnyRoute[] = [signRoute]
export const shellRoutes: AnyRoute[] = []
