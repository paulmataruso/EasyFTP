// SPDX-License-Identifier: AGPL-3.0-only

import { Link } from '@tanstack/react-router'
import { EmptyState } from '../components/EmptyState'
import { Icon } from '../components/Icon'

export function HomePage() {
  return (
    <div className="page page--wide">
      <div className="page-title">
        <div>
          <h1>Home</h1>
        </div>
      </div>
      <section className="panel" aria-labelledby="h-projects" style={{ marginBottom: 'var(--space-6)' }}>
        <div className="panel__head">
          <h2 id="h-projects">Your projects</h2>
        </div>
        <div className="panel__body">
          <EmptyState icon="building-2" title="No projects yet">
            Projects you are invited to will appear here.
          </EmptyState>
        </div>
      </section>
      <section className="panel" aria-labelledby="h-recent">
        <div className="panel__head">
          <h2 id="h-recent">Recent files</h2>
          <Link className="btn btn--ghost btn--sm" to="/recent">
            View all
            <Icon name="arrow-right" />
          </Link>
        </div>
        <div className="panel__body">
          <EmptyState icon="clock" title="No recent files">
            Files you open or upload will show up here.
          </EmptyState>
        </div>
      </section>
    </div>
  )
}
