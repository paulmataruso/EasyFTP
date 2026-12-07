// SPDX-License-Identifier: AGPL-3.0-only

import { createRoute, type AnyRoute } from '@tanstack/react-router'
import { rootRoute, shellRoute } from '../../routes/tree'
import { ForgotPage } from './ForgotPage'
import { InvitePage } from './InvitePage'
import { PasswordRequiredPage } from './PasswordRequiredPage'
import { ResetPage } from './ResetPage'

// Public sign-in flows (invitation accept, forgot password, reset password) and the forced password change.
export const publicRoutes: AnyRoute[] = [
  createRoute({ getParentRoute: () => rootRoute, path: '/invite/$token', component: InvitePage }),
  createRoute({ getParentRoute: () => rootRoute, path: '/forgot', component: ForgotPage }),
  createRoute({ getParentRoute: () => rootRoute, path: '/reset/$token', component: ResetPage }),
]
export const shellRoutes: AnyRoute[] = [createRoute({ getParentRoute: () => shellRoute, path: '/account/password-required', component: PasswordRequiredPage })]
