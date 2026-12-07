// SPDX-License-Identifier: AGPL-3.0-only

import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { client, unwrap } from '../../api/client'
import type { components } from '../../api/schema'
import { Icon } from '../../components/Icon'
import { Badge, Banner, Button, ConfirmDialog, EmptyState, Skeleton } from '../../components/ui'
import { activeAgo, errorMessage } from '../auth/format'
import { useToast } from '../../components/ui'

type AccountSession = components['schemas']['AccountSession']

const sessionsKey = ['account', 'sessions'] as const

const CHANNEL: Record<AccountSession['channel'], { label: string; icon: string }> = {
  web: { label: 'Web browser', icon: 'laptop' },
  sftp: { label: 'SFTP app', icon: 'terminal' },
  ftps: { label: 'FTPS app', icon: 'terminal' },
  ftp: { label: 'FTP app', icon: 'terminal' },
  webdav: { label: 'WebDAV drive', icon: 'hard-drive' },
  share: { label: 'Shared link', icon: 'link' },
  system: { label: 'System', icon: 'cpu' },
}

export function SessionsPanel() {
  const qc = useQueryClient()
  const notify = useToast()
  const [confirmAll, setConfirmAll] = useState(false)
  const list = useQuery({
    queryKey: sessionsKey,
    queryFn: async () => unwrap(await client.GET('/account/sessions')),
  })
  const revoke = useMutation({
    mutationFn: async (id: string) => unwrap(await client.DELETE('/account/sessions/{session_id}', { params: { path: { session_id: id } } })),
    onSuccess: () => {
      notify.show({ message: 'Session signed out.' })
      return qc.invalidateQueries({ queryKey: sessionsKey })
    },
    onError: (e) => notify.show({ message: errorMessage(e, "Couldn't sign out that session."), icon: 'triangle-alert' }),
  })
  const revokeOthers = useMutation({
    mutationFn: async () => unwrap(await client.DELETE('/account/sessions')),
    onSuccess: () => {
      setConfirmAll(false)
      notify.show({ message: 'Other sessions signed out.' })
      return qc.invalidateQueries({ queryKey: sessionsKey })
    },
  })

  const items = list.data?.items ?? []
  const others = items.filter((i) => !i.current)

  return (
    <section className="panel" aria-labelledby="a4">
      <div className="panel__head">
        <h2 id="a4">Signed-in sessions</h2>
        {others.length > 0 && (
          <Button size="sm" onClick={() => setConfirmAll(true)}>
            Sign out other sessions
          </Button>
        )}
      </div>
      <div className="panel__body--flush">
        {list.isPending ? (
          <div className="panel__body" role="status" aria-label="Loading sessions">
            <Skeleton height={20} width="60%" />
          </div>
        ) : list.isError ? (
          <div className="panel__body">
            <Banner tone="danger" actions={<Button size="sm" onClick={() => void list.refetch()}>Try again</Button>}>
              {errorMessage(list.error, "Couldn't load your sessions.")}
            </Banner>
          </div>
        ) : items.length === 0 ? (
          <EmptyState icon="laptop" title="No sessions">
            Nothing is signed in right now.
          </EmptyState>
        ) : (
          <table className="table table--plain" aria-label="Signed-in sessions">
            <thead>
              <tr>
                <th>Session</th>
                <th>Details</th>
                <th style={{ width: 190 }}>
                  <span className="visually-hidden">Status</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {items.map((i) => {
                const c = CHANNEL[i.channel]
                return (
                  <tr key={i.id}>
                    <td>
                      <span className="cell-name">
                        <Icon name={c.icon} />
                        <span className="name">{i.client_description || c.label}</span>
                      </span>
                    </td>
                    <td>
                      {i.ip ? `${i.ip} · ` : ''}
                      {i.current ? 'Active now' : activeAgo(i.last_active_at)}
                    </td>
                    <td>
                      {i.current ? (
                        <Badge variant="success" icon="circle-check">
                          This browser
                        </Badge>
                      ) : (
                        <Button size="sm" variant="ghost" disabled={revoke.isPending && revoke.variables === i.id} onClick={() => revoke.mutate(i.id)} aria-label={`Sign out ${i.client_description || c.label}`}>
                          Sign out
                        </Button>
                      )}
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        )}
      </div>
      <ConfirmDialog
        open={confirmAll}
        onClose={() => setConfirmAll(false)}
        onConfirm={() => {
          if (!revokeOthers.isPending) revokeOthers.mutate()
        }}
        title="Sign out other sessions"
        confirmLabel={revokeOthers.isPending ? 'Signing out…' : 'Sign out'}
      >
        <p>This signs out every other browser and connected app. This browser stays signed in.</p>
        {revokeOthers.isError && <Banner tone="danger">{errorMessage(revokeOthers.error)}</Banner>}
      </ConfirmDialog>
    </section>
  )
}
