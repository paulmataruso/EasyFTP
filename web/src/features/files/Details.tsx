// SPDX-License-Identifier: AGPL-3.0-only

import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { useState } from 'react'
import { client, unwrap } from '../../api/client'
import { PANES } from '../../components/panes'
import { ResizablePane } from '../../components/ResizablePane'
import { Avatar, Badge, Banner, DetailsPanel, EmptyState, KeyValue, Skeleton, Button } from '../../components/ui'
import { keys } from './api'
import { downloadFile } from './actions'
import { VersionsList } from './Versions'
import { QueryError, ScanBanner } from './parts'
import { canDownload, filesLink, hasThumbnail, formatBytes, formatDate, formatDateTime, iconFor, parentPath, scanState, thumbnailUrl, typeLabel, type Node } from './format'
import { usePreviewState } from './hooks'
import { editorNames, fetchOfficeStatus, officeKeys } from '../office/api'
import { isOfficeName, openFileLink } from '../office/formats'
import { isPdfName } from '../signing/api'
import { SignatureRequests } from '../signing/SignatureRequests'
import { canSendEncrypted } from '../encrypted/api'
import { EncryptedShares } from '../encrypted/EncryptedShares'
import { useSession } from '../../session'

function ScanValue({ node }: { node: Node }) {
  switch (scanState(node)) {
    case 'pending':
      return <>Checking for viruses{'…'}</>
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
      return node.scan_status === 'skipped' ? (
        <>Not scanned</>
      ) : (
        <Badge variant="success" icon="shield-check">
          Clean
        </Badge>
      )
  }
}

function Activity({ node }: { node: Node }) {
  const q = useQuery({
    queryKey: keys.activity(node.id),
    queryFn: async () => unwrap(await client.GET('/nodes/{node_id}/activity', { params: { path: { node_id: node.id }, query: { limit: 20 } } })),
  })
  if (q.isPending) return <Skeleton height={48} />
  if (q.isError) return <QueryError error={q.error} onRetry={() => void q.refetch()} />
  if (q.data.items.length === 0)
    return (
      <EmptyState icon="history" title="No activity yet">
        Uploads, downloads and changes appear here.
      </EmptyState>
    )
  return (
    <ul className="events">
      {q.data.items.map((e) => (
        <li key={e.id}>
          <Avatar name={e.actor.display_name} size="sm" neutral />
          <div>
            <div className="what">
              <b>{e.actor.display_name}</b> {e.action}
            </div>
            <div className="when">
              {formatDateTime(e.occurred_at)} {'·'} <span className="channel">{e.channel}</span>
            </div>
          </div>
        </li>
      ))}
    </ul>
  )
}

export function NodeDetails({ node, location, onClose }: { node: Node; location: string; onClose: () => void }) {
  const previewState = usePreviewState()
  const session = useSession()
  const [tab, setTab] = useState('details')
  const ic = iconFor(node)
  const isFile = node.kind === 'file'
  const showThumb = hasThumbnail(node)
  const office = useQuery({
    queryKey: officeKeys.status(node.id),
    queryFn: () => fetchOfficeStatus(node.id),
    enabled: isFile && isOfficeName(node.name),
    refetchInterval: 15_000,
    retry: false,
  })
  const content = (
    <>
      <ScanBanner node={node} />
      <KeyValue
        items={[
          { key: 'Type', value: typeLabel(node) },
          ...(isFile ? [{ key: 'Size', value: <span className="num">{formatBytes(node.size_bytes)}</span> }] : []),
          { key: 'Location', value: <Link {...filesLink(node.project_id, parentPath(node.path))}>{location}</Link> },
          {
            key: 'Modified',
            value: (
              <>
                {formatDateTime(node.modified_at)}
                <br />
                <span className="meta">
                  {node.modified_by ? `by ${node.modified_by.display_name}` : ''}
                  {node.modified_via ? `, via ${node.modified_via}` : ''}
                </span>
              </>
            ),
          },
          ...(office.data?.editing
            ? [{ key: 'Being edited by', value: <>{editorNames(office.data.users)}{office.data.editing_since && (<><br /><span className="meta">since {formatDateTime(office.data.editing_since)}</span></>)}</> }]
            : []),
          { key: 'Created', value: formatDate(node.created_at) },
          ...(isFile ? [{ key: 'Version', value: `${node.version_count ?? 1} of ${node.version_count ?? 1}` }, { key: 'Virus scan', value: <ScanValue node={node} /> }] : []),
        ]}
      />
    </>
  )
  const tabs = [
    { id: 'details', label: 'Details', content },
    ...(isFile ? [{ id: 'versions', label: 'Versions', count: node.version_count, content: node.permissions.includes('download') ? <VersionsList node={node} /> : <Banner tone="info">You don{'’'}t have access to earlier versions.</Banner> }] : []),
    ...(isFile && isPdfName(node.name) && canDownload(node) ? [{ id: 'signatures', label: 'Signatures', content: <SignatureRequests nodeId={node.id} /> }] : []),
    // Listed for anyone who may send, so that a send can still be revoked after sharing is switched off.
    ...(isFile && canDownload(node) && node.permissions.includes('share')
      ? [{ id: 'encrypted', label: 'Encrypted', content: <EncryptedShares nodeId={node.id} sendable={canSendEncrypted(node, session.features.sharing_enabled) ? node : undefined} /> }]
      : []),
    { id: 'activity', label: 'Activity', content: <Activity node={node} /> },
  ]
  const active = tabs.some((t) => t.id === tab) ? tab : 'details'
  return (
    <ResizablePane {...PANES.details}>
    <DetailsPanel
      id="details-panel"
      title={node.name}
      icon={ic.icon}
      iconClassName={ic.className}
      onClose={onClose}
      preview={showThumb ? <img src={thumbnailUrl(node.id)} alt="" style={{ width: '100%', height: '100%', objectFit: 'contain' }} onError={(e) => (e.currentTarget.style.display = 'none')} /> : undefined}
      actions={
        <>
          {isFile ? (
            <Link className="btn btn--sm" {...openFileLink(node.project_id, node)} state={previewState}>
              Open
            </Link>
          ) : (
            <Link className="btn btn--sm" {...filesLink(node.project_id, node.path)}>
              Open
            </Link>
          )}
          {canDownload(node) && (
            <Button size="sm" icon="download" onClick={() => downloadFile(node)}>
              Download
            </Button>
          )}
        </>
      }
      tabs={tabs}
      activeTab={active}
      onTabChange={setTab}
    />
    </ResizablePane>
  )
}
