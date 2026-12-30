// SPDX-License-Identifier: AGPL-3.0-only

import { Link } from '@tanstack/react-router'
import { useState, type ReactNode } from 'react'
import { Icon } from '../../components/Icon'
import { Badge, Banner, Button } from '../../components/ui'
import { errorMessage } from './api'
import { filesLink, iconFor, scanState, type Node } from './format'
import { openFileLink } from '../office/formats'

/** Scan outcome as a badge or a plain note, per the D9 hold-until-scanned states. */
export function ScanBadge({ node }: { node: Pick<Node, 'scan_status' | 'download_blocked_reason' | 'kind'> }) {
  if (node.kind === 'dir') return null
  switch (scanState(node)) {
    case 'pending':
      return <span className="meta">Checking for viruses{'…'}</span>
    case 'infected':
      return (
        <Badge variant="danger" icon="shield-alert">
          Quarantined
        </Badge>
      )
    case 'error':
      return (
        <Badge variant="warning" icon="triangle-alert">
          Scan did not finish
        </Badge>
      )
    default:
      return null
  }
}

export function ScanBanner({ node }: { node: Pick<Node, 'scan_status' | 'download_blocked_reason' | 'kind'> }) {
  if (node.kind === 'dir') return null
  const s = scanState(node)
  if (s === 'infected')
    return (
      <Banner tone="danger">
        <b>This file can't be downloaded.</b> The virus scan found a threat and the file is held in quarantine. Ask the sender to upload a clean copy, or contact your administrator.
      </Banner>
    )
  if (s === 'pending') return <Banner tone="info">This file is being checked for viruses. You can download it when the check finishes.</Banner>
  if (s === 'error') return <Banner tone="warning">The virus check did not finish, so the file is held. Try again later or contact your administrator.</Banner>
  return null
}

type NameNode = Pick<Node, 'kind' | 'name' | 'mime_type' | 'version_count' | 'starred' | 'scan_status' | 'download_blocked_reason'>

export function NameCell({ node, to, note }: { node: NameNode; to?: ReactNode; note?: ReactNode }) {
  const ic = iconFor(node)
  return (
    <div className="cell-name">
      <Icon name={ic.icon} className={ic.className} />
      <span className="name">{to ?? node.name}</span>
      {node.kind === 'file' && (node.version_count ?? 0) > 1 && <span className="badge badge--outline tag">v{node.version_count}</span>}
      {node.starred && <Icon name="star" size="sm" aria-label="Starred" />}
      <ScanBadge node={node} />
      {note}
    </div>
  )
}

/** A grid thumbnail that falls back to the file-type icon when the server can't make one (too large, unreadable). */
export function TileThumb({ src, icon, className }: { src: string; icon: ReturnType<typeof iconFor>['icon']; className?: string }) {
  const [failed, setFailed] = useState(false)
  if (failed)
    return (
      <span className="tile__thumb--icon">
        <Icon name={icon} className={className} />
      </span>
    )
  return <img src={src} alt="" loading="lazy" onError={() => setFailed(true)} />
}

/** NameCell whose name is a link: a folder opens in the file browser, a file in the preview. For lists outside a folder (search, recent, starred, home). */
export function LinkedNameCell({ projectId, node }: { projectId: string; node: NameNode & { path: string; permissions?: Node['permissions'] } }) {
  const link = node.kind === 'dir' ? filesLink(projectId, node.path) : openFileLink(projectId, node)
  return (
    <NameCell
      node={node}
      to={
        <Link {...link} style={{ color: 'inherit' }}>
          {node.name}
        </Link>
      }
    />
  )
}

/** "Project > Folder > Sub" as a link to the containing folder. */
export function LocationCell({ projectId, project, location, path }: { projectId: string; project: string; location: string; path: string }) {
  const parent = path.replace(/\/[^/]*$/, '')
  const text = location || project
  return (
    <Link className="loc" {...filesLink(projectId, parent)} title={text}>
      <Icon name="building-2" size="sm" />
      <span className="loc__t">{text}</span>
    </Link>
  )
}

export function QueryError({ error, onRetry }: { error: unknown; onRetry?: () => void }) {
  return (
    <Banner
      tone="danger"
      actions={
        onRetry && (
          <Button size="sm" onClick={onRetry}>
            Retry
          </Button>
        )
      }
    >
      {errorMessage(error)}
    </Banner>
  )
}
