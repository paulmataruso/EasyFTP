// SPDX-License-Identifier: AGPL-3.0-only

import { createRoute, type AnyRoute } from '@tanstack/react-router'
import { shellRoute } from '../../routes/tree'
import { AccountPage } from './AccountPage'
import { ConnectPage } from './ConnectPage'

// Account settings, sessions, notification preferences and connection info for SFTP/FTPS/WebDAV.
export const publicRoutes: AnyRoute[] = []
export const shellRoutes: AnyRoute[] = [
  createRoute({ getParentRoute: () => shellRoute, path: '/account', component: AccountPage }),
  createRoute({ getParentRoute: () => shellRoute, path: '/account/connect', component: ConnectPage }),
]
