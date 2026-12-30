// SPDX-License-Identifier: AGPL-3.0-only

import { useCallback, useSyncExternalStore } from 'react'

/** Whether a CSS media query currently matches. False where matchMedia is unavailable (jsdom). */
export function useMediaQuery(query: string): boolean {
  const subscribe = useCallback(
    (onChange: () => void) => {
      const mq = window.matchMedia?.(query)
      mq?.addEventListener('change', onChange)
      return () => mq?.removeEventListener('change', onChange)
    },
    [query],
  )
  return useSyncExternalStore(subscribe, () => window.matchMedia?.(query).matches ?? false)
}
