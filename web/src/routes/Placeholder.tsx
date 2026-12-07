// SPDX-License-Identifier: AGPL-3.0-only

import { EmptyState } from '../components/EmptyState'

export function Placeholder({ title }: { title: string }) {
  return (
    <div className="page">
      <div className="page-title">
        <div>
          <h1>{title}</h1>
        </div>
      </div>
      <section className="panel" aria-label={title}>
        <div className="panel__body">
          <EmptyState icon="clock" title="Not available yet">
            This part of the portal is still being built.
          </EmptyState>
        </div>
      </section>
    </div>
  )
}
