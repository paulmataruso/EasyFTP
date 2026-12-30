// SPDX-License-Identifier: AGPL-3.0-only

import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { Icon } from '../components/Icon'
import { Banner, Button, ConfirmDialog, Dialog, useToast } from '../components/ui'
import {
  bridgeError,
  changePortal,
  desktopInfo,
  downloadFolder,
  editSessions,
  retrySave,
  saveCopyAs,
  setDownloadFolder,
  stopEdit,
  type EditSession,
} from './bridge'

export type DesktopDialogKind = 'edits' | 'folder' | 'about' | 'portal'

function ago(iso: string, now = Date.now()): string {
  const s = Math.max(0, Math.round((now - new Date(iso).getTime()) / 1000))
  if (s < 60) return 'just now'
  const m = Math.round(s / 60)
  if (m < 60) return `${m} minute${m === 1 ? '' : 's'} ago`
  const h = Math.round(m / 60)
  if (h < 24) return `${h} hour${h === 1 ? '' : 's'} ago`
  const d = Math.round(h / 24)
  return `${d} day${d === 1 ? '' : 's'} ago`
}

/** The state in plain words, and whether it needs attention. */
export function describeEdit(e: EditSession): { text: string; tone: 'ok' | 'busy' | 'warn' | 'bad' } {
  switch (e.state) {
    case 'watching':
      return { text: e.lastSavedAt ? `Saved ${ago(e.lastSavedAt)}` : 'Open. Saves go back to the portal.', tone: 'ok' }
    case 'saved':
      return { text: e.lastSavedAt ? `Saved ${ago(e.lastSavedAt)}` : 'Saved', tone: 'ok' }
    case 'uploading':
      return { text: 'Uploading…', tone: 'busy' }
    case 'scanning':
      return { text: 'Being checked for viruses', tone: 'busy' }
    case 'conflict':
      return { text: 'Someone else changed it: choose what to do', tone: 'warn' }
    case 'needs_signin':
      return { text: 'Sign in again to finish saving', tone: 'warn' }
    case 'blocked':
    case 'error':
      return { text: `Can't save${e.message ? `: ${e.message}` : ''}`, tone: 'bad' }
  }
}

function EditRow({ e, onDone }: { e: EditSession; onDone: () => void }) {
  const notify = useToast()
  const d = describeEdit(e)
  const run = (fn: (id: string) => Promise<unknown>) => async () => {
    try {
      await fn(e.nodeId)
    } catch (err) {
      notify.show({ message: bridgeError(err), icon: 'triangle-alert' })
    } finally {
      onDone()
    }
  }
  const hintId = `edit-hint-${e.nodeId}`
  return (
    <li className="edit-row" style={{ display: 'grid', gap: 'var(--space-2)', padding: 'var(--space-3) 0', borderTop: '1px solid var(--border)' }}>
      <div>
        <div style={{ fontWeight: 600 }}>{e.name}</div>
        <div className="help" style={{ margin: 0 }}>
          <Icon name={d.tone === 'ok' ? 'circle-check' : d.tone === 'busy' ? 'refresh-cw' : 'triangle-alert'} size="sm" /> {d.text}
        </div>
      </div>
      <div style={{ display: 'flex', gap: 'var(--space-2)', flexWrap: 'wrap' }}>
        <Button size="sm" onClick={run(retrySave)} aria-label={`Retry ${e.name}`}>
          Retry
        </Button>
        <Button size="sm" onClick={run(saveCopyAs)} aria-label={`Save a copy of ${e.name} as…`}>
          Save a copy as…
        </Button>
        <Button size="sm" disabled={e.pending} aria-describedby={e.pending ? hintId : undefined} onClick={run(stopEdit)} aria-label={`Stop editing ${e.name}`}>
          Stop editing
        </Button>
      </div>
      {e.pending && (
        <p id={hintId} className="help" style={{ margin: 0 }}>
          A save is waiting to go back to the portal. You can stop editing once it has finished.
        </p>
      )}
    </li>
  )
}

function EditsDialog({ onClose }: { onClose: () => void }) {
  const qc = useQueryClient()
  const q = useQuery({ queryKey: ['desktop', 'edit-sessions'], queryFn: editSessions, refetchInterval: 3000, gcTime: 0 })
  const refresh = () => void qc.invalidateQueries({ queryKey: ['desktop', 'edit-sessions'] })
  return (
    <Dialog open onClose={onClose} title="Files open for editing" wide footer={<Button onClick={onClose}>Close</Button>}>
      {q.isError ? (
        <Banner tone="danger">{bridgeError(q.error, "Couldn't get the list of open files.")}</Banner>
      ) : q.isPending ? (
        <p className="help">Loading…</p>
      ) : q.data.length === 0 ? (
        <p className="help">No files are open for editing. Use “Open in default app” on a file to start.</p>
      ) : (
        <ul style={{ listStyle: 'none', margin: 0, padding: 0 }}>
          {q.data.map((e) => (
            <EditRow key={e.nodeId} e={e} onDone={refresh} />
          ))}
        </ul>
      )}
    </Dialog>
  )
}

function FolderDialog({ onClose }: { onClose: () => void }) {
  const notify = useToast()
  const q = useQuery({ queryKey: ['desktop', 'download-folder'], queryFn: downloadFolder, gcTime: 0 })
  const qc = useQueryClient()
  const change = async () => {
    try {
      const r = await setDownloadFolder()
      if (r) {
        qc.setQueryData(['desktop', 'download-folder'], r)
        notify.show({ message: 'Downloads will now go to that folder.' })
      }
    } catch (e) {
      notify.show({ message: bridgeError(e), icon: 'triangle-alert' })
    }
  }
  return (
    <Dialog open onClose={onClose} title="Download folder" footer={<Button onClick={onClose}>Close</Button>}>
      <p>Files you download are saved here.</p>
      <p style={{ fontWeight: 600, wordBreak: 'break-all' }}>{q.isPending ? 'Loading…' : q.isError ? 'Not available' : q.data.folder}</p>
      <Button onClick={() => void change()}>Change…</Button>
    </Dialog>
  )
}

function AboutDialog({ onClose }: { onClose: () => void }) {
  const q = useQuery({ queryKey: ['desktop', 'info'], queryFn: desktopInfo, gcTime: 0 })
  const i = q.data
  return (
    <Dialog open onClose={onClose} title="About this app" footer={<Button onClick={onClose}>Close</Button>}>
      {q.isError && <Banner tone="danger">{bridgeError(q.error)}</Banner>}
      {i && (
        <div className="form-stack">
          <p style={{ margin: 0 }}>
            <b>EasyFTP for Windows</b>, version {i.appVersion}
          </p>
          <p style={{ margin: 0 }}>
            Connected to <b>{i.portal}</b>
          </p>
          {!i.secure && <p className="help" style={{ margin: 0 }}>This portal isn’t using HTTPS, so your files travel unencrypted on the network.</p>}
          {i.update && (
            <Banner tone="info" actions={<a className="btn btn--primary btn--sm" href={`/downloads/${i.update.file}`}>Download</a>}>
              Update available: version {i.update.version}
            </Banner>
          )}
        </div>
      )}
    </Dialog>
  )
}

/** The dialog behind a user-menu item of the Windows app. Render only when isDesktopApp(). */
export function DesktopDialog({ kind, onClose }: { kind: DesktopDialogKind | null; onClose: () => void }) {
  const notify = useToast()
  const [busy, setBusy] = useState(false)
  if (kind === 'edits') return <EditsDialog onClose={onClose} />
  if (kind === 'folder') return <FolderDialog onClose={onClose} />
  if (kind === 'about') return <AboutDialog onClose={onClose} />
  if (kind === 'portal')
    return (
      <ConfirmDialog
        open
        onClose={onClose}
        title="Change portal?"
        confirmLabel="Change portal"
        onConfirm={() => {
          if (busy) return
          setBusy(true)
          changePortal().catch((e) => {
            setBusy(false)
            notify.show({ message: bridgeError(e), icon: 'triangle-alert' })
          })
        }}
      >
        You’ll be signed out of this window and asked for a different portal address. Files you have open for editing keep saving to this one.
      </ConfirmDialog>
    )
  return null
}
