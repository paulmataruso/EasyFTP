// SPDX-License-Identifier: AGPL-3.0-only

import { useCallback } from 'react'
import { useToast } from '../components/ui'
import { bridgeError, openInApp } from './bridge'

/** Opens a file in its Windows program and tells the person what happened. */
export function useOpenInApp() {
  const notify = useToast()
  return useCallback(
    async (node: { project_id: string; path: string }) => {
      try {
        const r = await openInApp(node.project_id, node.path)
        if (r.mode === 'edit') notify.show({ message: 'Opened on your PC. Saves go back to the portal.' })
        else if (r.mode === 'readonly') notify.show({ message: 'Opened a read-only copy. Changes you make won’t go back to the portal.', icon: 'info' })
      } catch (e) {
        notify.show({ message: bridgeError(e), icon: 'triangle-alert' })
      }
    },
    [notify],
  )
}
