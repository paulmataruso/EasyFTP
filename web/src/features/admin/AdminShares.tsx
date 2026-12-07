// SPDX-License-Identifier: AGPL-3.0-only

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { client, unwrap } from '../../api/client'
import type { components } from '../../api/schema'
import { Icon } from '../../components/Icon'
import { Banner, Button, Dialog, EmptyState, Pager, Skeleton, TextField, useToast } from '../../components/ui'
import { AdminPage, FormError, StatusBadge, errorMessage, formatDate, useCursorPager, useDebounced } from './lib'

type Share = components['schemas']['ShareLink']
type ShareStatus = components['schemas']['ShareStatus']

export function AdminSharesPage() {
  return (
    <AdminPage caps={['shares.manage_all']}>
      <AdminShares />
    </AdminPage>
  )
}

function AdminShares() {
  const toast = useToast()
  const qc = useQueryClient()
  const [q, setQ] = useState('')
  const [status, setStatus] = useState<'' | ShareStatus>('')
  const dq = useDebounced(q)
  const pager = useCursorPager()
  const [revoking, setRevoking] = useState<Share | null>(null)

  const list = useQuery({
    queryKey: ['admin', 'shares', { q: dq, status, cursor: pager.cursor }],
    queryFn: async () =>
      unwrap(await client.GET('/admin/shares', { params: { query: { q: dq || undefined, status: status || undefined, cursor: pager.cursor, limit: 25 } } })),
  })
  const items = list.data?.items ?? []

  return (
    <main className="page" aria-label="Shared links">
      <div className="page-title">
        <div>
          <h1>Shared links</h1>
          <p>Every link created in the portal. Revoke a link to stop access straight away.</p>
        </div>
      </div>
      <section className="panel" aria-label="Shared links">
        <div className="panel-filters">
          <div className="search-inline">
            <Icon name="search" />
            <label className="visually-hidden" htmlFor="shs">
              Search shared links
            </label>
            <input
              id="shs"
              className="input input--sm"
              type="search"
              placeholder="Search by item or person"
              value={q}
              onChange={(e) => {
                setQ(e.target.value)
                pager.reset()
              }}
            />
          </div>
          <label className="visually-hidden" htmlFor="shf">
            Status
          </label>
          <select
            id="shf"
            className="select select--sm"
            value={status}
            onChange={(e) => {
              setStatus(e.target.value as '' | ShareStatus)
              pager.reset()
            }}
          >
            <option value="">All statuses</option>
            <option value="active">Active</option>
            <option value="expired">Expired</option>
            <option value="revoked">Revoked</option>
            <option value="locked">Locked</option>
            <option value="disabled">Turned off</option>
          </select>
        </div>
        {list.isPending ? (
          <div className="panel__body" aria-busy="true" aria-label="Loading shared links">
            <Skeleton height={16} style={{ display: 'block', marginBottom: 12 }} />
            <Skeleton height={16} style={{ display: 'block', marginBottom: 12 }} />
            <Skeleton height={16} style={{ display: 'block' }} />
          </div>
        ) : list.isError ? (
          <div className="panel__body">
            <Banner tone="danger" actions={<Button size="sm" onClick={() => void list.refetch()}>Try again</Button>}>
              {errorMessage(list.error)}
            </Banner>
          </div>
        ) : items.length === 0 ? (
          <div className="panel__body">
            <EmptyState icon="link" title={dq || status ? 'No links match' : 'No shared links yet'}>
              {dq || status ? 'Try a different search or status.' : 'Links people create for files and folders will appear here.'}
            </EmptyState>
          </div>
        ) : (
          <div className="panel__body--flush" style={{ overflow: 'auto' }}>
            <table className="table table--plain" aria-label="Shared links">
              <thead>
                <tr>
                  <th>Item</th>
                  <th style={{ width: 130 }}>Type</th>
                  <th style={{ width: 130 }}>Created by</th>
                  <th style={{ width: 110 }}>Created</th>
                  <th style={{ width: 120 }}>Expires</th>
                  <th style={{ width: 120 }}>Password</th>
                  <th className="num" style={{ width: 100, textAlign: 'right' }}>
                    Downloads
                  </th>
                  <th style={{ width: 170 }}>Status</th>
                  <th className="col-actions">
                    <span className="visually-hidden">Actions</span>
                  </th>
                </tr>
              </thead>
              <tbody>
                {items.map((s) => (
                  <tr key={s.id}>
                    <td>
                      <span className="cell-name">
                        <Icon name={s.node.kind === 'dir' ? 'folder' : 'file-text'} className={s.node.kind === 'dir' ? 'icon--folder' : undefined} />
                        <span className="name">{s.label || s.node.name}</span>
                      </span>
                      <span className="person__sub">{s.project.name}</span>
                    </td>
                    <td>{s.kind === 'upload_request' ? 'Upload request' : 'Download link'}</td>
                    <td>{s.created_by.display_name}</td>
                    <td>{formatDate(s.created_at)}</td>
                    <td>{s.expires_at ? formatDate(s.expires_at) : <span className="muted">Never</span>}</td>
                    <td>{s.password_protected ? 'Required' : <span className="muted">None</span>}</td>
                    <td className="num" style={{ textAlign: 'right' }}>
                      {s.download_count}
                    </td>
                    <td>
                      <StatusBadge status={s.status} />
                    </td>
                    <td className="col-actions">
                      {s.status !== 'revoked' && s.status !== 'expired' && (
                        <Button size="sm" variant="ghost" className="btn--danger-quiet" onClick={() => setRevoking(s)}>
                          Revoke
                          <span className="visually-hidden"> {s.label || s.node.name}</span>
                        </Button>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        {(pager.hasPrevious || list.data?.next_cursor) && (
          <Pager
            summary={`Page ${pager.page}`}
            hasPrevious={pager.hasPrevious}
            hasNext={!!list.data?.next_cursor}
            onPrevious={pager.previous}
            onNext={() => list.data?.next_cursor && pager.next(list.data.next_cursor)}
            previousLabel="Previous"
            nextLabel="Next"
          />
        )}
      </section>
      {revoking && (
        <RevokeDialog
          share={revoking}
          onClose={() => setRevoking(null)}
          onDone={() => {
            void qc.invalidateQueries({ queryKey: ['admin', 'shares'] })
            toast.show({ message: 'The link was revoked.' })
            setRevoking(null)
          }}
        />
      )}
    </main>
  )
}

function RevokeDialog({ share, onClose, onDone }: { share: Share; onClose: () => void; onDone: () => void }) {
  const [reason, setReason] = useState('')
  const m = useMutation({
    mutationFn: async () =>
      unwrap(await client.POST('/admin/shares/{share_id}/revoke', { params: { path: { share_id: share.id } }, body: { reason: reason.trim() || undefined } })),
    onSuccess: onDone,
  })
  return (
    <Dialog
      open
      onClose={onClose}
      title="Revoke this link"
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button variant="danger" disabled={m.isPending} onClick={() => m.mutate()}>
            {m.isPending ? 'Revoking' : 'Revoke link'}
          </Button>
        </>
      }
    >
      <div className="admin-dialog-grid">
        <p>Anyone with the link to {share.label || share.node.name} loses access immediately.</p>
        <TextField label="Reason (optional)" value={reason} onChange={(e) => setReason(e.target.value)} />
        <FormError error={m.error} />
      </div>
    </Dialog>
  )
}
