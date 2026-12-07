// SPDX-License-Identifier: AGPL-3.0-only

import { useQueryClient } from '@tanstack/react-query'
import { useRouterState } from '@tanstack/react-router'
import { useEffect, useState } from 'react'
import { Button, Dialog, UploadPanel, type UploadFile } from '../../components/ui'
import { formatBytes, iconFor } from './format'
import './tusDriver'
import { isActive, uploads, useUploads, type UploadItem } from './uploadStore'

function eta(seconds: number): string {
  if (seconds < 90) return `${Math.max(1, Math.round(seconds))} s`
  return `${Math.round(seconds / 60)} min`
}

export function toPanelFile(i: UploadItem): UploadFile {
  const ic = iconFor({ kind: 'file', name: i.name, mime_type: null })
  const left = Math.max(0, i.size - i.loaded)
  const base: UploadFile = { id: i.id, name: i.name, status: i.status, icon: ic.icon, iconClassName: ic.className, message: i.message }
  if (i.status === 'done' || i.status === 'waiting') return { ...base, sizeLabel: formatBytes(i.size) }
  const progress = i.size > 0 ? (i.loaded / i.size) * 100 : 0
  return {
    ...base,
    progress,
    sizeLabel: `${formatBytes(i.loaded)} of ${formatBytes(i.size)}`,
    speedLabel: i.status === 'uploading' && i.rate > 0 ? `${formatBytes(i.rate)}/s` : undefined,
    etaLabel: i.status === 'uploading' && i.rate > 0 ? `${eta(left / i.rate)} left` : undefined,
  }
}

/** The global upload panel and conflict prompt. Mounted once, by the New menu in the shell. */
export function UploadHost() {
  const state = useUploads()
  const qc = useQueryClient()
  const pathname = useRouterState({ select: (s) => s.location.pathname })
  const [pref, setPref] = useState<boolean | null>(null)

  useEffect(
    () =>
      uploads.onComplete((item) => {
        void qc.invalidateQueries({ queryKey: ['nodes', item.dest.projectId] })
        void qc.invalidateQueries({ queryKey: ['recent'] })
        void qc.invalidateQueries({ queryKey: ['project', item.dest.projectId] })
      }),
    [qc],
  )

  const active = state.items.filter(isActive)
  useEffect(() => {
    if (active.length === 0) return
    const warn = (e: BeforeUnloadEvent) => e.preventDefault()
    window.addEventListener('beforeunload', warn)
    return () => window.removeEventListener('beforeunload', warn)
  }, [active.length])

  const items = state.items
  const left = active.reduce((n, i) => n + Math.max(0, i.size - i.loaded), 0)
  const rate = active.filter((i) => i.status === 'uploading').reduce((n, i) => n + i.rate, 0)
  const dests = new Set(items.map((i) => i.dest.label))
  const collapsed = pref ?? pathname === '/'
  const allPaused = active.length > 0 && active.every((i) => i.status === 'paused')

  return (
    <>
      {items.length > 0 && (
        <UploadPanel
          files={items.map(toPanelFile)}
          collapsed={collapsed}
          onCollapsedChange={setPref}
          destination={dests.size === 1 ? [...dests][0] : undefined}
          summaryLeft={active.length > 0 ? `${formatBytes(left)} left` : undefined}
          summaryEta={active.length > 0 && rate > 0 ? `about ${eta(left / rate)}` : undefined}
          allPaused={allPaused}
          onPauseAll={() => uploads.pauseAll()}
          onResumeAll={() => uploads.resumeAll()}
          onClose={active.length === 0 ? () => uploads.clearFinished() : undefined}
          onPause={(id) => uploads.pause(id)}
          onResume={(id) => uploads.resume(id)}
          onRetry={(id) => uploads.retry(id)}
          onRemove={(id) => uploads.remove(id)}
        />
      )}
      {state.prompt && (
        <Dialog
          open
          title={state.prompt.names.length === 1 ? 'A file with this name exists' : `${state.prompt.names.length} files already exist`}
          onClose={() => uploads.answerConflict(null)}
          footer={
            <>
              <Button onClick={() => uploads.answerConflict(null)}>Cancel</Button>
              <Button onClick={() => uploads.answerConflict('skip')}>Skip</Button>
              <Button onClick={() => uploads.answerConflict('keep_both')}>Keep both</Button>
              <Button variant="primary" onClick={() => uploads.answerConflict('replace')}>
                Replace
              </Button>
            </>
          }
        >
          <p>
            {state.prompt.names.slice(0, 3).join(', ')}
            {state.prompt.names.length > 3 ? ` and ${state.prompt.names.length - 3} more` : ''} already {state.prompt.names.length === 1 ? 'exists' : 'exist'} in this folder.
          </p>
          <p className="help">Replace adds a new version and keeps the older ones in history.</p>
        </Dialog>
      )}
    </>
  )
}
