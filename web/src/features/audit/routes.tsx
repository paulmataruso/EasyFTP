// SPDX-License-Identifier: AGPL-3.0-only

import { createRoute, type AnyRoute } from '@tanstack/react-router'
import { NotFoundPage } from '../../routes/NotFound'
import { shellRoute } from '../../routes/tree'
import { can, useSession } from '../../session'
import type { Capability } from '../../session'
import { AuditPage } from './AuditPage'
import { BrandingPage } from './BrandingPage'

/** Users without the capability get the same page as an unknown URL. */
function Gate({ cap, children }: { cap: Capability; children: React.ReactNode }) {
  const s = useSession()
  return can(s, cap) ? <>{children}</> : <NotFoundPage />
}

const auditRoute = createRoute({
  getParentRoute: () => shellRoute,
  path: '/admin/audit',
  component: () => (
    <Gate cap="audit.view">
      <AuditPage />
    </Gate>
  ),
})

const brandingRoute = createRoute({
  getParentRoute: () => shellRoute,
  path: '/admin/branding',
  component: () => (
    <Gate cap="branding.manage">
      <BrandingPage />
    </Gate>
  ),
})

// Audit viewer and branding (admin, company side only).
export const publicRoutes: AnyRoute[] = []
export const shellRoutes: AnyRoute[] = [auditRoute, brandingRoute]
