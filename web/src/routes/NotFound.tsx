// SPDX-License-Identifier: AGPL-3.0-only

import { Link } from '@tanstack/react-router'
import { EmptyState } from '../components/EmptyState'

export function NotFoundPage() {
  return (
    <div className="page">
      <div className="panel">
        <div className="panel__body">
          <EmptyState icon="folder-lock" title="This page isn't available">
            It may have been moved or deleted, or it doesn't exist yet.
          </EmptyState>
          <div style={{ textAlign: 'center' }}>
            <Link className="btn btn--primary" to="/">
              Go to Home
            </Link>
          </div>
        </div>
      </div>
    </div>
  )
}
