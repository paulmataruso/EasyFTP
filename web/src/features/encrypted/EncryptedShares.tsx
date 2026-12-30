// SPDX-License-Identifier: AGPL-3.0-only

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { ApiError } from '../../api/client'
import { Badge, Banner, Button, ConfirmDialog, EmptyState, Skeleton, useToast, type BadgeVariant } from '../../components/ui'
import { formatDateTime } from '../files/format'
import { EncryptedSendDialog } from './EncryptedSendDialog'
import { encryptedKeys, fetchEncryptedShares, isLive, revokeEncryptedShare, type EncryptedShare, type EncryptedShareStatus } from './api'

const STATUS: Record<EncryptedShareStatus, { label: string; variant: BadgeVariant }> = {
  sent: { label: 'Sent', variant: 'info' },
  opened: { label: 'Opened', variant: 'success' },
  expired: { label: 'Expired', variant: 'warning' },
  revoked: { label: 'Revoked', variant: 'neutral' },
}

const POLL_MS = 5000

/** The encrypted sends of one file. `embedded` has its own heading and stays out of sight until there is something to show. */
export function EncryptedShares({ nodeId, embedded, sendable }: { nodeId: string; embedded?: boolean; sendable?: { id: string; name: string } }) {
  const [sending, setSending] = useState(false)
  const qc = useQueryClient()
  const toast = useToast()
  const [revoking, setRevoking] = useState<EncryptedShare | null>(null)
  const q = useQuery({
    queryKey: encryptedKeys.forNode(nodeId),
    queryFn: () => fetchEncryptedShares(nodeId),
    refetchInterval: (query) => (query.state.data?.items.some(isLive) ? POLL_MS : false),
  })
  const revoke = useMutation({
    mutationFn: (id: string) => revokeEncryptedShare(id),
    onSuccess: () => toast.show({ message: 'Revoked. The link no longer works.' }),
    onError: (e) =>
      toast.show({
        message: e instanceof ApiError && e.code === 'encrypted_share_closed' ? 'This send is already revoked or expired.' : 'It could not be revoked. Try again.',
        icon: 'triangle-alert',
      }),
    onSettled: () => qc.invalidateQueries({ queryKey: encryptedKeys.forNode(nodeId) }),
  })

  // The send dialog holds the only copy of the link and code, so it is rendered beside the list
  // and never depends on the state of the list request.
  const list = () => {
    if (embedded && !q.data?.items.length) return null
    if (q.isPending) return <Skeleton height={48} />
    // A failed refresh keeps showing what was loaded before.
    if (!q.data)
      return (
        <Banner tone="danger" actions={<Button size="sm" onClick={() => void q.refetch()}>Try again</Button>}>
          The encrypted sends could not be loaded.
        </Banner>
      )
    return (
      <div className={embedded ? 'sigreqs sigreqs--embedded' : 'sigreqs'}>
        {embedded && <h2>Encrypted sends</h2>}
        {sendable && (
          <div className="sigreqs__send">
            <Button size="sm" icon="lock" onClick={() => setSending(true)}>
              Email Encrypted
            </Button>
          </div>
        )}
        {q.data.items.length === 0 ? (
          <EmptyState icon="lock" title="No encrypted sends">
            Send this file as an encrypted copy. It opens with the emailed link and a one-time code.
          </EmptyState>
        ) : (
          <ul className="sigreqs__list" aria-label="Encrypted sends">
            {q.data.items.map((s) => (
              <li key={s.id}>
                <div className="sigreqs__head">
                  <b>{s.recipient_email}</b>
                  <Badge variant={STATUS[s.status].variant}>{STATUS[s.status].label}</Badge>
                </div>
                <div className="meta">Sent {formatDateTime(s.created_at)}</div>
                <div className="meta">
                  Opened {s.open_count} of {s.max_opens} times
                  {s.status !== 'revoked' && s.open_count >= s.max_opens ? ' (no opens left)' : ''}
                </div>
                {s.status !== 'revoked' && (
                  <div className="meta">
                    {s.status === 'expired' ? 'Expired' : 'Expires'} {formatDateTime(s.expires_at)}
                  </div>
                )}
                {!s.email_sent && <div className="meta">The email was not sent: the link has to be delivered by hand.</div>}
                {s.can_revoke && (
                  <div>
                    <Button size="sm" aria-label={`Revoke send to ${s.recipient_email}`} disabled={revoke.isPending} onClick={() => setRevoking(s)}>
                      Revoke
                    </Button>
                  </div>
                )}
              </li>
            ))}
          </ul>
        )}
        <ConfirmDialog
          open={!!revoking}
          onClose={() => setRevoking(null)}
          onConfirm={() => {
            if (revoking) revoke.mutate(revoking.id)
            setRevoking(null)
          }}
          title="Revoke this encrypted send?"
          confirmLabel="Revoke"
          cancelLabel="Keep it"
          destructive
        >
          The link sent to {revoking?.recipient_email} stops working and the encrypted copy is deleted.
        </ConfirmDialog>
      </div>
    )
  }
  return (
    <>
      {list()}
      {sending && sendable && <EncryptedSendDialog node={sendable} onClose={() => setSending(false)} />}
    </>
  )
}
