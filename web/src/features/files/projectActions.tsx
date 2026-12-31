// SPDX-License-Identifier: AGPL-3.0-only

import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useNavigate, useRouter } from '@tanstack/react-router'
import { ApiError, client, unwrap } from '../../api/client'
import type { MenuEntry } from '../../components/ui'
import { useToast } from '../../components/ui'
import { can, useSession } from '../../session'
import { errorMessage, type Project } from './api'
import { filesLink } from './format'

/** Right-click / menu actions for a project row: open, open in a new tab, copy a link, and (with access to all) pin. */
export function useProjectActions() {
  const navigate = useNavigate()
  const router = useRouter()
  const qc = useQueryClient()
  const notify = useToast()
  const canPin = can(useSession(), 'files.access_all')

  const pin = useMutation({
    mutationFn: async (p: Project) => {
      const path = { project_id: p.id }
      unwrap(p.pinned ? await client.DELETE('/projects/{project_id}/pin', { params: { path } }) : await client.PUT('/projects/{project_id}/pin', { params: { path } }))
    },
    onSuccess: (_d, p) => {
      void qc.invalidateQueries({ queryKey: ['projects'] })
      notify.show({ message: p.pinned ? `Unpinned ${p.name}.` : `Pinned ${p.name}.` })
    },
    onError: (e) => notify.show({ message: e instanceof ApiError && e.code === 'pin_limit' ? 'You can pin up to 8 projects. Unpin one first.' : errorMessage(e), icon: 'triangle-alert' }),
  })

  function menuFor(p: Project): MenuEntry[] {
    const loc = filesLink(p.id, '')
    const href = new URL(router.buildLocation(loc).href, window.location.origin).href
    const out: MenuEntry[] = [
      { id: 'open', label: 'Open', icon: 'folder-open', onSelect: () => void navigate(loc) },
      { id: 'newtab', label: 'Open in new tab', icon: 'external-link', onSelect: () => window.open(href, '_blank', 'noopener,noreferrer') },
      { id: 'copy', label: 'Copy link', icon: 'link', onSelect: () => void copyLink(href, notify) },
    ]
    if (canPin) {
      out.push({ type: 'separator', id: 'sep-pin' })
      out.push({ id: 'pin', label: p.pinned ? 'Unpin' : 'Pin', icon: 'star', disabled: pin.isPending, onSelect: () => pin.mutate(p) })
    }
    return out
  }

  return { menuFor, busy: pin.isPending }
}

/** Copy a link to the clipboard, with a toast either way. Shared by the project and folder menus. */
export async function copyLink(href: string, notify: ReturnType<typeof useToast>) {
  try {
    await navigator.clipboard.writeText(href)
    notify.show({ message: 'Link copied.', icon: 'link' })
  } catch {
    notify.show({ message: 'Could not copy the link.', icon: 'triangle-alert' })
  }
}
