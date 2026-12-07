// SPDX-License-Identifier: AGPL-3.0-only

import { Link, useRouter, type ErrorComponentProps } from '@tanstack/react-router'
import { EmptyState } from '../components/EmptyState'
import { Button } from '../components/ui'

/** Shown when a page fails while rendering or loading. Rendered inside the shell, so the navigation stays usable. */
export function RouteError({ reset }: ErrorComponentProps) {
  const router = useRouter()
  return (
    <div className="page">
      <div className="panel" role="alert">
        <div className="panel__body">
          <EmptyState icon="triangle-alert" title="This page couldn't be shown">
            Something went wrong on our side. Your files are safe. Try again, or go back to Home.
          </EmptyState>
          <div style={{ display: 'flex', justifyContent: 'center', gap: 'var(--space-2)' }}>
            <Button
              variant="primary"
              onClick={() => {
                reset()
                void router.invalidate()
              }}
            >
              Try again
            </Button>
            <Link className="btn" to="/">
              Go home
            </Link>
          </div>
        </div>
      </div>
    </div>
  )
}
