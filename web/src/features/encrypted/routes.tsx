// SPDX-License-Identifier: AGPL-3.0-only

import { createRoute, type AnyRoute } from '@tanstack/react-router'
import { rootRoute } from '../../routes/tree'
import { PublicEncryptedPage } from './PublicEncryptedPage'
import './encrypted.css'

const encryptedRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/enc/$id',
  component: function PublicEncrypted() {
    const { id } = encryptedRoute.useParams()
    return <PublicEncryptedPage key={id} id={id} />
  },
})

// The public decrypt page. The owner's side lives in the file menu, preview and details panel.
export const publicRoutes: AnyRoute[] = [encryptedRoute]
export const shellRoutes: AnyRoute[] = []
