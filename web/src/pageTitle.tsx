// SPDX-License-Identifier: AGPL-3.0-only

import { Outlet, useRouterState } from '@tanstack/react-router'
import { useEffect } from 'react'
import { useBranding } from './branding'

// First match wins. Keep specific paths above their parents.
const TITLES: [RegExp, string][] = [
  [/^\/login/, 'Sign in'],
  [/^\/forgot/, 'Forgot password'],
  [/^\/reset\//, 'Reset password'],
  [/^\/invite\//, 'Accept invitation'],
  [/^\/s\//, 'Shared files'],
  [/^\/sign\//, 'Sign document'],
  [/^\/enc\//, 'Encrypted file'],
  [/^\/about/, 'About'],
  [/^\/recent/, 'Recent'],
  [/^\/starred/, 'Starred'],
  [/^\/search/, 'Search'],
  [/^\/browse/, 'All projects'],
  [/^\/trash/, 'Trash'],
  [/^\/shares/, 'Shared links'],
  [/^\/team/, 'Team'],
  [/^\/activity/, 'Activity'],
  [/^\/p\/[^/]+\/preview/, 'Preview'],
  [/^\/p\/[^/]+\/edit\//, 'Editor'],
  [/^\/p\//, 'Files'],
  [/^\/account\/connect/, 'Connect a drive'],
  [/^\/account\/password-required/, 'Change your password'],
  [/^\/account/, 'Your account'],
  [/^\/admin\/clients/, 'Clients'],
  [/^\/admin\/projects/, 'Projects'],
  [/^\/admin\/people/, 'People'],
  [/^\/admin\/shares/, 'Shared links'],
  [/^\/admin\/audit/, 'Audit log'],
  [/^\/admin\/settings/, 'Settings'],
  [/^\/admin\/branding/, 'Branding'],
  [/^\/admin/, 'Dashboard'],
  [/^\/$/, 'Home'],
]

export function titleFor(pathname: string): string | null {
  return TITLES.find(([re]) => re.test(pathname))?.[1] ?? null
}

/** Sets the browser tab title to "<page> · <company name>". */
export function useDocumentTitle(page: string | null) {
  const { companyName } = useBranding()
  useEffect(() => {
    document.title = page ? `${page} · ${companyName}` : companyName
  }, [page, companyName])
}

/** Root layout: renders the page and keeps the tab title in step with the route. */
export function RootLayout() {
  const pathname = useRouterState({ select: (s) => s.location.pathname })
  useDocumentTitle(titleFor(pathname))
  return <Outlet />
}
