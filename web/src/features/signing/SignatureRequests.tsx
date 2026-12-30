// SPDX-License-Identifier: AGPL-3.0-only

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { useEffect, useRef, useState } from 'react'
import { ApiError, client, unwrap } from '../../api/client'
import { Badge, Banner, Button, ConfirmDialog, EmptyState, Skeleton, useToast, type BadgeVariant } from '../../components/ui'
import { formatDateTime } from '../files/format'
import { openFileLink } from '../office/formats'
import { cancelSignatureRequest, fetchSignatureRequests, isOpenStatus, signatureKeys, type SignatureRequest, type SignatureStatus } from './api'

const STATUS: Record<SignatureStatus, { label: string; variant: BadgeVariant }> = {
  sent: { label: 'Sent', variant: 'info' },
  viewed: { label: 'Viewed', variant: 'accent' },
  signed: { label: 'Signed', variant: 'success' },
  declined: { label: 'Declined', variant: 'danger' },
  expired: { label: 'Expired', variant: 'warning' },
  canceled: { label: 'Canceled', variant: 'neutral' },
}

const POLL_MS = 5000

/** `embedded` sits under another panel: it has its own heading and stays out of sight until there is something to show. */
export function SignatureRequests({ nodeId, embedded }: { nodeId: string; embedded?: boolean }) {
  const qc = useQueryClient()
  const toast = useToast()
  const [canceling, setCanceling] = useState<SignatureRequest | null>(null)
  const q = useQuery({
    queryKey: signatureKeys.forNode(nodeId),
    queryFn: () => fetchSignatureRequests(nodeId),
    refetchInterval: (query) => (query.state.data?.items.some((r) => isOpenStatus(r.status)) ? POLL_MS : false),
  })
  const cancel = useMutation({
    mutationFn: (id: string) => cancelSignatureRequest(id),
    onSuccess: () => toast.show({ message: 'Signature request canceled. The link no longer works.' }),
    onError: (e) =>
      toast.show({ message: e instanceof ApiError && e.code === 'signature_closed' ? 'This request is already closed.' : 'The request could not be canceled. Try again.' }),
    onSettled: () => qc.invalidateQueries({ queryKey: signatureKeys.forNode(nodeId) }),
  })

  // A new signature means a new "(signed).pdf" beside the source: refresh the listings.
  const signed = q.data?.items.filter((r) => r.status === 'signed').length
  const seen = useRef(signed)
  useEffect(() => {
    if (signed != null && seen.current != null && signed > seen.current) void qc.invalidateQueries({ queryKey: ['nodes'] })
    seen.current = signed
  }, [signed, qc])

  if (embedded && !q.data?.items.length) return null
  if (q.isPending) return <Skeleton height={48} />
  if (q.isError)
    return (
      <Banner tone="danger" actions={<Button size="sm" onClick={() => void q.refetch()}>Try again</Button>}>
        The signature requests could not be loaded.
      </Banner>
    )
  return (
    <div className={embedded ? 'sigreqs sigreqs--embedded' : 'sigreqs'}>
      {embedded && <h2>Signatures</h2>}
      {q.data.items.length === 0 ? (
        <EmptyState icon="pencil" title="No signature requests">
          Open the PDF and choose Get Signature to send it to someone.
        </EmptyState>
      ) : (
        <ul className="sigreqs__list" aria-label="Signature requests">
          {q.data.items.map((r) => (
            <li key={r.id}>
              <div className="sigreqs__head">
                <b>{r.recipient_email}</b>
                <Badge variant={STATUS[r.status].variant}>{STATUS[r.status].label}</Badge>
              </div>
              <div className="meta">Sent {formatDateTime(r.created_at)}</div>
              {isOpenStatus(r.status) && (
                <div className="meta">
                  {r.viewed_at && <>Viewed {formatDateTime(r.viewed_at)} {'·'} </>}
                  Expires {formatDateTime(r.expires_at)}
                </div>
              )}
              {r.status === 'signed' && (
                <div className="meta">
                  Signed{r.signer_name ? ` by ${r.signer_name}` : ''}
                  {r.signed_at ? ` on ${formatDateTime(r.signed_at)}` : ''}
                </div>
              )}
              {r.status === 'declined' && r.decline_reason && <div className="meta">Reason: {r.decline_reason}</div>}
              {r.result_node_id && <SignedCopy nodeId={r.result_node_id} />}
              {r.can_cancel && (
                <div>
                  <Button size="sm" aria-label={`Cancel request to ${r.recipient_email}`} disabled={cancel.isPending} onClick={() => setCanceling(r)}>
                    Cancel request
                  </Button>
                </div>
              )}
            </li>
          ))}
        </ul>
      )}
      <ConfirmDialog
        open={!!canceling}
        onClose={() => setCanceling(null)}
        onConfirm={() => {
          if (canceling) cancel.mutate(canceling.id)
          setCanceling(null)
        }}
        title="Cancel this signature request?"
        confirmLabel="Cancel the request"
        cancelLabel="Keep it"
        destructive
      >
        The link sent to {canceling?.recipient_email} stops working.
      </ConfirmDialog>
    </div>
  )
}

function SignedCopy({ nodeId }: { nodeId: string }) {
  const q = useQuery({
    queryKey: ['signed-copy', nodeId],
    queryFn: async () => unwrap(await client.GET('/nodes/{node_id}', { params: { path: { node_id: nodeId } } })),
    retry: false,
  })
  if (q.isError) return <div className="meta">The signed copy is no longer available.</div>
  if (!q.data) return null
  return (
    <div>
      <Link {...openFileLink(q.data.project_id, q.data)}>Open {q.data.name}</Link>
    </div>
  )
}
