// SPDX-License-Identifier: AGPL-3.0-only

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Banner, Badge, Button, EmptyState, Skeleton } from '../../components/ui'
import { client, unwrap } from '../../api/client'
import { errorMessage, keys } from './api'
import { allows, canDownload as nodeCanDownload, formatBytes, formatDateTime, scanState, versionUrl, type Node } from './format'
import { QueryError } from './parts'
import { useToast } from '../../components/ui'

export function VersionsList({ node }: { node: Node }) {
  const qc = useQueryClient()
  const notify = useToast()
  const q = useQuery({
    queryKey: keys.versions(node.id),
    queryFn: async () => unwrap(await client.GET('/files/{node_id}/versions', { params: { path: { node_id: node.id } } })),
  })
  const restore = useMutation({
    mutationFn: async (versionId: string) =>
      unwrap(await client.POST('/files/{node_id}/versions/{version_id}/restore', { params: { path: { node_id: node.id, version_id: versionId } } })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: keys.versions(node.id) })
      void qc.invalidateQueries({ queryKey: keys.nodesAll(node.project_id) })
      void qc.invalidateQueries({ queryKey: ['file-node'] })
      void qc.invalidateQueries({ queryKey: ['folder'] })
      void qc.invalidateQueries({ queryKey: keys.activity(node.id) })
      // The restored bytes live at the same preview URL: drop the old text and bump the revision the viewer keys on.
      qc.removeQueries({ queryKey: ['preview-text', node.id] })
      qc.setQueryData(keys.previewRev(node.id), Date.now())
      notify.show({ message: 'Version restored. The one it replaced stays in history.' })
    },
  })
  const canRestore = allows(node, 'overwrite')
  const canDownload = nodeCanDownload(node)
  const scanHeld = allows(node, 'download') && !canDownload && scanState(node) !== 'clean'
  if (q.isPending) return <Skeleton height={64} />
  if (q.isError) return <QueryError error={q.error} onRetry={() => void q.refetch()} />
  const versions = [...q.data.items].sort((a, b) => b.version_number - a.version_number)
  if (versions.length === 0)
    return (
      <EmptyState icon="history" title="No earlier versions">
        Uploading a file with the same name adds a version.
      </EmptyState>
    )
  return (
    <>
      {canRestore && versions.length > 1 && <Banner tone="info">Restoring an older version makes it the current version. The version it replaces stays in history.</Banner>}
      {scanHeld && <Banner tone="info">Versions can{'’'}t be downloaded while this file is being checked for viruses or is held by the scan.</Banner>}
      {restore.isError && <Banner tone="danger">{errorMessage(restore.error)}</Banner>}
      <ol className="versions">
        {versions.map((v) => (
          <li key={v.id} className={v.is_current ? 'version is-current' : 'version'}>
            <div className="version__head">
              v{v.version_number}
              {v.is_current && <Badge variant="accent">Current</Badge>}
            </div>
            <div>
              {v.created_by?.display_name ?? 'Unknown'} {'·'} {formatDateTime(v.created_at)}
            </div>
            <div>
              {v.created_via && <span className="channel">{v.created_via}</span>} {v.created_via && '·'} <span className="num">{formatBytes(v.size_bytes)}</span>
            </div>
            <div className="version__acts">
              {canDownload && (
                <a className="btn btn--sm" href={versionUrl(node.id, v.id)} download={node.name}>
                  Download
                </a>
              )}
              {canRestore && !v.is_current && (
                <Button size="sm" icon="rotate-ccw" disabled={restore.isPending} onClick={() => restore.mutate(v.id)}>
                  {restore.isPending && restore.variables === v.id ? 'Restoring…' : 'Restore this version'}
                </Button>
              )}
            </div>
          </li>
        ))}
      </ol>
    </>
  )
}
