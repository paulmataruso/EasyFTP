// SPDX-License-Identifier: AGPL-3.0-only

import { ApiError } from './api/client'

let handler: (() => void) | null = null

/** The signed-in shell registers how to leave the app when the session dies; returns the unregister function. */
export function registerSessionExpiryHandler(fn: () => void): () => void {
  handler = fn
  return () => {
    if (handler === fn) handler = null
  }
}

/**
 * Query/mutation cache hook. Only `unauthenticated` means the session is gone: other 401s (invalid_credentials,
 * wrong current password) are ordinary answers a form shows inline. Pages outside the shell (login, public shares,
 * invitations) register no handler, so a 401 there is left to the page.
 */
export function notifySessionExpired(err: unknown): void {
  if (err instanceof ApiError && err.status === 401 && err.code === 'unauthenticated') handler?.()
}
