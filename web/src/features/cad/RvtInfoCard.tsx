// SPDX-License-Identifier: AGPL-3.0-only

import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { client, unwrap } from '../../api/client'
import { Button } from '../../components/ui'
import { errorMessage } from '../files/api'
import { cadThumbnailUrl, canDownload, type Node } from '../files/format'
import { CadInfoCard } from './CadInfoCard'
import { Loading } from './CadStage'
import './cad.css'

const NO_PREVIEW = '3D preview isn’t available for Revit files — export IFC from Revit to view it here, or download.'

/** Revit: what the file says about itself and the picture stored in it. No geometry is read. */
export default function RvtInfoCard({ node, rev }: { node: Node; rev: string }) {
  const allowed = canDownload(node)
  const [brokenFor, setBrokenFor] = useState('')
  const q = useQuery({
    queryKey: ['cad-info', node.id, rev],
    queryFn: async () => unwrap(await client.GET('/files/{node_id}/cad-info', { params: { path: { node_id: node.id } } })),
    enabled: allowed,
    refetchOnWindowFocus: false,
  })
  const title = 'Revit file'
  if (!allowed) return <CadInfoCard node={node} title={title} message="You don’t have permission to open this file’s contents." />
  if (q.isPending) return <Loading text="Reading Revit file…" />
  if (q.isError)
    return (
      <CadInfoCard
        node={node}
        title={title}
        message={errorMessage(q.error)}
        action={
          <Button icon="refresh-cw" disabled={q.isFetching} onClick={() => void q.refetch()}>
            Try again
          </Button>
        }
      />
    )
  const info = q.data
  if (!info.readable) return <CadInfoCard node={node} title={title} message="This doesn’t look like a valid Revit file." />
  const facts = [info.application, info.version && `Version ${info.version}`, info.build && `Build ${info.build}`].filter(Boolean)
  return (
    <CadInfoCard node={node} title={title} message={NO_PREVIEW}>
      {facts.map((f) => (
        <span key={f} className="cad-card__meta">
          {f}
        </span>
      ))}
      {info.has_thumbnail && brokenFor !== rev && (
        <img className="cad-card__thumb" src={cadThumbnailUrl(node.id)} alt={`Preview image stored in ${node.name}`} onError={() => setBrokenFor(rev)} />
      )}
    </CadInfoCard>
  )
}
