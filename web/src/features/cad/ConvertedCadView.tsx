// SPDX-License-Identifier: AGPL-3.0-only

import { useQuery } from '@tanstack/react-query'
import { useEffect, useState } from 'react'
import { ApiError, client, unwrap } from '../../api/client'
import { Button } from '../../components/ui'
import { errorMessage, messageForCode } from '../files/api'
import { cadPreviewContentUrl, type Node } from '../files/format'
import { ScanBanner } from '../files/parts'
import { CadInfoCard } from './CadInfoCard'
import { Loading } from './CadStage'
import DxfView from './DxfView'
import type { ViewerProps } from './source'

/** The server queues a passing failure again only for a call at least this long after it. */
export const RETRY_COOLDOWN_MS = 60_000

const DOWNLOAD = 'Download it to open it in CAD software.'
const PERMANENT: Record<string, string> = {
  too_large: `This drawing is too large to convert for preview. ${DOWNLOAD}`,
  dgn_v8_unsupported: 'DGN v8 isn’t supported for preview — download to open in CAD software.',
}
const RETRYABLE: Record<string, string> = {
  converter_unavailable: 'The drawing converter isn’t available right now.',
  disk_full: 'The server is out of storage space.',
  internal_error: 'Something went wrong while converting this drawing.',
  source_changed: 'The file changed while it was being converted.',
  source_missing: 'The file couldn’t be read for conversion.',
  scan_pending: messageForCode('scan_pending'),
  scan_error: messageForCode('scan_error'),
  quarantined: 'The virus scan found a threat. The file can’t be opened.',
}

function TryAgain({ since = 0, busy, onClick }: { since?: number; busy: boolean; onClick: () => void }) {
  const [now, setNow] = useState(() => Date.now())
  const left = since ? Math.max(0, Math.ceil((since + RETRY_COOLDOWN_MS - now) / 1000)) : 0
  const waiting = left > 0
  useEffect(() => {
    if (!waiting) return
    const timer = setInterval(() => setNow(Date.now()), 1000)
    return () => clearInterval(timer)
  }, [waiting])
  return (
    <Button icon="refresh-cw" disabled={waiting || busy} onClick={onClick}>
      {waiting ? `Try again in ${left} s` : 'Try again'}
    </Button>
  )
}

function RequestError({ node, error, busy, onRetry }: { node: Node; error: unknown; busy: boolean; onRetry: () => void }) {
  const e = error instanceof ApiError ? error : undefined
  const retry = <TryAgain busy={busy} onClick={onRetry} />
  if (e?.code === 'scan_pending' || e?.code === 'scan_error' || e?.code === 'quarantined')
    return (
      <div>
        <ScanBanner node={{ kind: 'file', scan_status: node.scan_status, download_blocked_reason: e.code }} />
        {e.code !== 'quarantined' && retry}
      </div>
    )
  if (e?.status === 415) return <CadInfoCard node={node} message="This file can’t be previewed. Download it to open it." />
  if (e?.status === 429) return <CadInfoCard node={node} message="Too many conversions are queued. Try again shortly." action={retry} />
  return <CadInfoCard node={node} message={errorMessage(error)} action={retry} />
}

/** DWG and DGN: the server converts the file to DXF, which the ordinary drawing viewer then shows. */
export default function ConvertedCadView({ node, projectId, url }: ViewerProps) {
  const q = useQuery({
    // `url` carries the file's revision, so changed content asks again.
    queryKey: ['cad-preview', node.id, url],
    queryFn: async () => unwrap(await client.GET('/files/{node_id}/cad-preview', { params: { path: { node_id: node.id } } })),
    refetchInterval: (query) => {
      const d = query.state.data
      if (query.state.status === 'error' || (d?.status !== 'pending' && d?.status !== 'running')) return false
      return (d.retry_after_seconds ?? 2) * 1000
    },
    // A focus refetch would restart the retry cooldown.
    refetchOnWindowFocus: false,
    gcTime: 0,
  })
  const retry = () => void q.refetch()

  // Once ready, a failed background refetch must not tear the drawing down.
  if (q.data?.status === 'ready') return <DxfView node={node} projectId={projectId} url={cadPreviewContentUrl(node.id)} />
  if (q.isError) return <RequestError node={node} error={q.error} busy={q.isFetching} onRetry={retry} />
  if (q.data?.status === 'failed') {
    const code = q.data.detail ?? ''
    const passing = RETRYABLE[code]
    return (
      <CadInfoCard
        node={node}
        message={passing ?? PERMANENT[code] ?? `This drawing couldn’t be converted for preview. ${DOWNLOAD}`}
        action={passing ? <TryAgain key={q.dataUpdatedAt} since={q.dataUpdatedAt} busy={q.isFetching} onClick={retry} /> : undefined}
      />
    )
  }
  return <Loading text="Converting drawing… DWG and DGN files are turned into a viewable drawing first." />
}
