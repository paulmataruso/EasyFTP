// SPDX-License-Identifier: AGPL-3.0-only

import type { ReactNode } from 'react'
import { Icon } from '../Icon'
import { Button, IconButton } from './Button'
import { Progress } from './Feedback'

export type UploadStatus = 'uploading' | 'paused' | 'connection-lost' | 'waiting' | 'scanning' | 'done' | 'failed'

export interface UploadFile {
  id: string
  name: string
  status: UploadStatus
  /** Lucide icon id and optional file-type class. */
  icon?: string
  iconClassName?: string
  /** 0 to 100. */
  progress?: number
  /** e.g. "1.49 of 2.40 GB" or just the size when waiting or done. */
  sizeLabel?: string
  /** e.g. "38.4 MB/s". */
  speedLabel?: string
  /** e.g. "25 s left". */
  etaLabel?: string
  /** Detail for connection-lost and failed states. */
  message?: string
}

export interface UploadPanelProps {
  files: UploadFile[]
  collapsed: boolean
  onCollapsedChange: (collapsed: boolean) => void
  /** Overrides "Uploading n of m files". */
  title?: string
  /** Name of the destination folder. */
  destination?: string
  /** e.g. "1.4 GB left" and "about 40 s". */
  summaryLeft?: string
  summaryEta?: string
  allPaused?: boolean
  onPauseAll?: () => void
  onResumeAll?: () => void
  onClose?: () => void
  onPause?: (id: string) => void
  onResume?: (id: string) => void
  onRetry?: (id: string) => void
  onRemove?: (id: string) => void
  onShowInFolder?: (id: string) => void
}

function defaultTitle(files: UploadFile[]): string {
  const done = files.filter((f) => f.status === 'done').length
  const failed = files.filter((f) => f.status === 'failed').length
  if (done === files.length) return `${done} ${done === 1 ? 'file' : 'files'} uploaded`
  if (failed > 0 && done + failed === files.length) return `${failed} ${failed === 1 ? 'upload' : 'uploads'} failed`
  return `Uploading ${Math.min(done + 1, files.length)} of ${files.length} files`
}

export function UploadPanel(props: UploadPanelProps) {
  const { files, collapsed, onCollapsedChange, destination, summaryLeft, summaryEta, allPaused, onPauseAll, onResumeAll, onClose } = props
  const title = props.title ?? defaultTitle(files)
  const active = files.filter((f) => f.status !== 'done')
  const overall = files.length === 0 ? 0 : files.reduce((n, f) => n + (f.status === 'done' ? 100 : (f.progress ?? 0)), 0) / files.length

  return (
    <section className={collapsed ? 'upload-panel upload-panel--collapsed' : 'upload-panel'} aria-label="Uploads">
      <div className="upload-panel__head">
        <h2>{title}</h2>
        {active.length > 0 && (allPaused ? onResumeAll : onPauseAll) && (
          <IconButton
            icon={allPaused ? 'play' : 'pause'}
            size="sm"
            aria-label={allPaused ? 'Resume all' : 'Pause all'}
            onClick={allPaused ? onResumeAll : onPauseAll}
          />
        )}
        <IconButton
          icon={collapsed ? 'chevron-up' : 'chevron-down'}
          size="sm"
          aria-label={collapsed ? 'Expand' : 'Collapse'}
          aria-expanded={!collapsed}
          onClick={() => onCollapsedChange(!collapsed)}
        />
        {onClose && <IconButton icon="x" size="sm" aria-label="Close" onClick={onClose} />}
      </div>
      {collapsed ? (
        <Progress line value={overall} label="Overall upload progress" />
      ) : (
        <>
          {(summaryLeft || summaryEta || destination) && (
            <div className="upload-panel__summary">
              {summaryLeft && <span className="num">{summaryLeft}</span>}
              {summaryLeft && summaryEta && <span aria-hidden="true">·</span>}
              {summaryEta && <span className="num">{summaryEta}</span>}
              {destination && <span style={{ marginLeft: 'auto' }}>to {destination}</span>}
            </div>
          )}
          <ul className="upload-panel__list">
            {files.map((f) => (
              <UploadRow key={f.id} file={f} {...props} />
            ))}
          </ul>
        </>
      )}
    </section>
  )
}

function UploadRow({ file: f, onPause, onResume, onRetry, onRemove, onShowInFolder }: UploadPanelProps & { file: UploadFile }) {
  const failed = f.status === 'failed'
  const lost = f.status === 'connection-lost'
  const paused = f.status === 'paused'
  const removeLabel = f.status === 'done' ? 'Remove from list' : f.status === 'waiting' ? 'Remove from queue' : 'Cancel'
  const remove = onRemove && <IconButton icon="x" size="sm" aria-label={`${removeLabel}: ${f.name}`} onClick={() => onRemove(f.id)} />

  let acts: ReactNode = remove
  if (f.status === 'uploading')
    acts = (
      <>
        {onPause && <IconButton icon="pause" size="sm" aria-label={`Pause ${f.name}`} onClick={() => onPause(f.id)} />}
        {remove}
      </>
    )
  else if (paused)
    acts = (
      <>
        {onResume && <IconButton icon="play" size="sm" aria-label={`Resume ${f.name}`} onClick={() => onResume(f.id)} />}
        {remove}
      </>
    )
  else if (lost)
    acts = (
      <>
        {onRetry && <IconButton icon="rotate-ccw" size="sm" aria-label={`Retry ${f.name} now`} onClick={() => onRetry(f.id)} />}
        {remove}
      </>
    )
  else if (failed)
    acts = (
      <>
        {onRetry && (
          <Button size="sm" onClick={() => onRetry(f.id)} aria-label={`Retry ${f.name}`}>
            Retry
          </Button>
        )}
        {remove}
      </>
    )
  else if (f.status === 'done')
    acts = (
      <>
        {onShowInFolder && <IconButton icon="folder-open" size="sm" aria-label={`Show ${f.name} in folder`} onClick={() => onShowInFolder(f.id)} />}
        {remove}
      </>
    )
  else if (f.status === 'scanning') acts = null

  const icon = failed ? 'circle-alert' : (f.icon ?? 'file-text')
  return (
    <li className="upload-item" data-status={f.status}>
      <Icon name={icon} className={f.iconClassName} />
      <span className="name">{f.name}</span>
      <span className="acts">{acts}</span>
      {f.status === 'uploading' && <Progress value={f.progress ?? 0} label={`${f.name} upload progress`} />}
      {(paused || lost) && <Progress value={f.progress ?? 0} tone="warn" label={`${f.name} upload progress`} />}
      {failed && f.progress != null && <Progress value={f.progress} tone="bad" label={`${f.name} upload progress`} />}
      {f.status === 'scanning' && <Progress label={`${f.name} virus scan`} />}
      <span className="line">
        {f.status === 'uploading' && (
          <>
            {f.sizeLabel && <span>{f.sizeLabel}</span>}
            {f.speedLabel && <span>{f.speedLabel}</span>}
            {f.etaLabel && <span>{f.etaLabel}</span>}
          </>
        )}
        {paused && (
          <>
            <span className="state-warn">Paused</span>
            {f.progress != null && <span>at {Math.round(f.progress)}%</span>}
          </>
        )}
        {lost && (
          <>
            <span className="state-warn">Connection lost</span>
            {f.message && <span>{f.message}</span>}
          </>
        )}
        {f.status === 'scanning' && <span>Checking for viruses…</span>}
        {f.status === 'waiting' && <span>Waiting{f.sizeLabel ? ` · ${f.sizeLabel}` : ''}</span>}
        {f.status === 'done' && (
          <>
            <span className="state-ok">Uploaded</span>
            {f.sizeLabel && <span>{f.sizeLabel}</span>}
          </>
        )}
        {failed && (
          <>
            <span className="state-bad">Failed</span>
            {f.message && <span>{f.message}</span>}
          </>
        )}
      </span>
    </li>
  )
}
