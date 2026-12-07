// SPDX-License-Identifier: AGPL-3.0-only

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { client, unwrap } from '../../api/client'
import type { components } from '../../api/schema'
import { Banner, Button, Checkbox, Dialog, Skeleton, useToast } from '../../components/ui'
import { useSession } from '../../session'
import { FormError, useReauth } from './lib'

type Protocol = components['schemas']['Protocol']
type UserLike = { id: string; display_name: string; kind: 'admin' | 'staff' | 'client'; allowed_protocols: Protocol[]; client?: { id: string; name: string } | null }

const OPTIONS: { id: Protocol; label: string; help: string }[] = [
  { id: 'sftp', label: 'SFTP', help: 'For WinSCP, FileZilla and Cyberduck.' },
  { id: 'ftps', label: 'FTPS', help: 'FTP over TLS.' },
  { id: 'webdav', label: 'WebDAV', help: 'Map a project as a network drive.' },
  { id: 'ftp', label: 'Plain FTP (not encrypted)', help: 'Passwords and files travel unencrypted.' },
]

export const protocolSummary = (p: Protocol[]) => (p.length === 0 ? 'Off' : p.map((x) => (x === 'webdav' ? 'WebDAV' : x.toUpperCase())).join(', '))

/** Lets an administrator choose which file-transfer apps (SFTP, FTPS, WebDAV) a person may use. */
export function UserProtocolsDialog({ user, clientProtocols, onClose }: { user: UserLike; clientProtocols?: Protocol[]; onClose: () => void }) {
  const s = useSession()
  const qc = useQueryClient()
  const toast = useToast()
  const withReauth = useReauth()
  const isClientUser = user.kind === 'client'
  // A client user's choices are capped by the client's own setting; fetch it when the caller does not have it.
  const clientQ = useQuery({
    queryKey: ['admin', 'clients', 'detail', user.client?.id],
    enabled: isClientUser && clientProtocols === undefined && !!user.client?.id,
    retry: false,
    queryFn: async () => unwrap(await client.GET('/admin/clients/{client_id}', { params: { path: { client_id: user.client!.id } } })),
  })
  const system = s.features.protocols_enabled ?? []
  const ceilingKnown = !isClientUser || clientProtocols !== undefined || clientQ.isSuccess
  const clientSet = clientProtocols ?? clientQ.data?.allowed_protocols ?? []
  const ceiling = OPTIONS.map((o) => o.id).filter((p) => (isClientUser ? clientSet.includes(p) : system.includes(p)))
  const [sel, setSel] = useState<Set<Protocol>>(new Set(user.allowed_protocols))
  const save = useMutation({
    mutationFn: async () => {
      const allowed_protocols = ceiling.filter((p) => sel.has(p))
      return withReauth(async () => unwrap(await client.PUT('/admin/users/{user_id}/protocols', { params: { path: { user_id: user.id } }, body: { allowed_protocols } })))
    },
    onSuccess: () => {
      toast.show({ message: `${user.display_name}'s file-transfer access is saved.` })
      void qc.invalidateQueries({ queryKey: ['admin', 'users'] })
      void qc.invalidateQueries({ queryKey: ['admin', 'clients'] })
      onClose()
    },
  })
  return (
    <Dialog
      open
      onClose={onClose}
      title={`File-transfer access for ${user.display_name}`}
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button variant="primary" disabled={save.isPending || !ceilingKnown || ceiling.length === 0} onClick={() => save.mutate()}>
            {save.isPending ? 'Saving' : 'Save'}
          </Button>
        </>
      }
    >
      <div className="admin-dialog-grid">
        <p className="help">File-transfer apps let {user.display_name} work with files outside the web browser, with the same username and password.</p>
        {!isClientUser && (
          <Banner tone="warning">
            In a file-transfer app, {user.display_name} sees every project they can open here, all in one place. Turn this on only when that is intended.
          </Banner>
        )}
        {isClientUser && (
          <p className="help">
            The most {user.display_name} can use is what is switched on for {user.client?.name ?? 'their client'}. To allow more, change the client&apos;s setting first.
          </p>
        )}
        {isClientUser && !ceilingKnown ? (
          clientQ.isError ? (
            <FormError error={clientQ.error} />
          ) : (
            <Skeleton height={80} />
          )
        ) : ceiling.length === 0 ? (
          <Banner tone="info">
            {isClientUser
              ? `No file-transfer apps are switched on for ${user.client?.name ?? 'this client'}. Turn one on in the client's settings first.`
              : 'No file-transfer apps are switched on for the whole portal. Turn one on in Settings first.'}
          </Banner>
        ) : (
          <fieldset style={{ border: 0, padding: 0, margin: 0 }}>
            <legend className="label">Allowed apps</legend>
            {OPTIONS.filter((o) => ceiling.includes(o.id)).map((o) => (
              <div key={o.id} style={{ padding: 'var(--space-1) 0' }}>
                <Checkbox
                  label={o.label}
                  checked={sel.has(o.id)}
                  onChange={(e) => {
                    const n = new Set(sel)
                    if (e.target.checked) n.add(o.id)
                    else n.delete(o.id)
                    setSel(n)
                  }}
                />
                <div className="help" style={{ marginLeft: 'var(--space-6)' }}>{o.help}</div>
              </div>
            ))}
          </fieldset>
        )}
        {save.isError && <FormError error={save.error} />}
      </div>
    </Dialog>
  )
}
