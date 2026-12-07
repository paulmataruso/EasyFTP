// SPDX-License-Identifier: AGPL-3.0-only

import { BrandLogo } from '../../components/BrandLogo'
import type { ReactNode } from 'react'
import { Link } from '@tanstack/react-router'
import { useBranding } from '../../branding'

export function SupportLine({ lead = 'Need help?' }: { lead?: string }) {
  const { supportLine: support } = useBranding()
  if (!support) return <>{lead} Contact your administrator.</>
  return (
    <>
      {support.text}
      {support.email && (
        <>
          {' '}
          <a href={`mailto:${support.email}`}>{support.email}</a>
        </>
      )}
      {support.phone && <> · {support.phone}</>}
    </>
  )
}

/** The signed-out card shared by invite, forgot and reset. Matches the login page. */
export function AuthLayout({ children }: { children: ReactNode }) {
  return (
    <div className="auth">
      <div className="auth__panel">
        <main className="auth__form">
          <div className="auth__logo">
            <BrandLogo />
          </div>
          {children}
        </main>
        <footer className="auth__foot" aria-label="Support">
          <span>
            <SupportLine />
          </span>
          <Link to="/about" style={{ marginLeft: 'auto' }}>
            About and source code
          </Link>
        </footer>
      </div>
    </div>
  )
}
