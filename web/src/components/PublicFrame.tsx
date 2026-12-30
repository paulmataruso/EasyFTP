// SPDX-License-Identifier: AGPL-3.0-only

import { Link } from '@tanstack/react-router'
import type { ReactNode } from 'react'
import { useBranding } from '../branding'
import { BrandLogo } from './BrandLogo'
import { EmptyState } from './ui'

/** The branded layout of the pages people outside the company see (signing, encrypted files). */
export function PublicFrame({ company, logo, children }: { company?: string; logo?: string; children: ReactNode }) {
  const b = useBranding()
  const name = company || b.companyName
  return (
    <div className="public public--sign">
      <header className="public__head">{logo ? <img className="logo" src={logo} alt={name} /> : <BrandLogo alt={name} />}</header>
      <main className="public__main">{children}</main>
      <footer className="public__foot">
        <span>Sent by {name}</span>
        <Link to="/about">About and source code</Link>
      </footer>
    </div>
  )
}

export function PublicNotice({ icon, title, children, company, logo }: { icon: string; title: string; children: ReactNode; company?: string; logo?: string }) {
  return (
    <PublicFrame company={company} logo={logo}>
      <section className="public__card panel">
        <div className="panel__body">
          <EmptyState icon={icon} title={title}>
            {children}
          </EmptyState>
        </div>
      </section>
    </PublicFrame>
  )
}
