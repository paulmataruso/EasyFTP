// SPDX-License-Identifier: AGPL-3.0-only

import { MutationCache, QueryCache, QueryClient } from '@tanstack/react-query'
import { notifySessionExpired } from './sessionExpiry'

const isClientError = (err: unknown) =>
  err instanceof Error && 'status' in err && (err as { status: number }).status < 500

// One client for the app; route guards (beforeLoad) read the session through it.
export const queryClient = new QueryClient({
  queryCache: new QueryCache({ onError: notifySessionExpired }),
  mutationCache: new MutationCache({ onError: notifySessionExpired }),
  defaultOptions: {
    queries: {
      // Retry server errors twice; never retry 4xx (denials, not found, validation).
      retry: (n, err) => n < 2 && !isClientError(err),
      // No backoff under test, so error states render immediately.
      ...(import.meta.env.MODE === 'test' ? { retryDelay: 0 } : {}),
    },
  },
})
