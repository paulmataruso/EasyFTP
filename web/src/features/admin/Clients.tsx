// SPDX-License-Identifier: AGPL-3.0-only

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate } from '@tanstack/react-router'
import { useState } from 'react'
import { client, unwrap } from '../../api/client'
import { Icon } from '../../components/Icon'
import { Avatar, Banner, Button, Checkbox, Dialog, EmptyState, Pager, Skeleton, TextField, useToast } from '../../components/ui'
import { can, useSession } from '../../session'
import { AdminPage, FormError, StatusBadge, fieldErrors, formatBytes, formatWhen, plural, useCursorPager, useDebounced, errorMessage } from './lib'
import { runUserAction, type ClientSummary } from './clientsApi'
import { SignInSetup, createdMessage, signInBody, signInErrors, signInReady, useSignInState } from './SignInSetup'

export function ClientsPage() {
  return (
    <AdminPage caps={['clients.view']}>
      <ClientsList />
    </AdminPage>
  )
}

function ClientsList() {
  const s = useSession()
  const qc = useQueryClient()
  const toast = useToast()
  const [q, setQ] = useState('')
  const [status, setStatus] = useState('')
  const [creating, setCreating] = useState(false)
  const pager = useCursorPager()
  const dq = useDebounced(q)
  const query = useQuery({
    queryKey: ['admin', 'clients', { q: dq, status, cursor: pager.cursor }],
    queryFn: async () =>
      unwrap(
        await client.GET('/admin/clients', {
          params: { query: { q: dq || undefined, status: (status || undefined) as ClientSummary['status'] | 'invited' | undefined, cursor: pager.cursor, limit: 25 } },
        }),
      ),
  })
  const resend = useMutation({
    mutationFn: (id: string) => runUserAction('invitation', id),
    onSuccess: () => toast.show({ message: 'Invitation sent' }),
  })
  const items = query.data?.items ?? []
  const pending = items.filter((c) => c.invitation_pending && c.master)

  return (
    <main className="page" aria-label="Clients">
      <div className="page-title">
        <div>
          <h1>Clients</h1>
          <p>Organisations you share projects with. Each has one client master who manages its team.</p>
        </div>
        {can(s, 'clients.manage') && (
          <div className="page-title__actions">
            <Button variant="primary" icon="plus" onClick={() => setCreating(true)}>
              New client
            </Button>
          </div>
        )}
      </div>
      {pending.slice(0, 1).map((c) => (
        <div key={c.id} style={{ marginBottom: 'var(--space-4)' }}>
        <Banner
          tone="warning"
          icon="mail"
         
          actions={
            can(s, 'users.manage') && (
              <Button size="sm" disabled={resend.isPending} onClick={() => resend.mutate(c.master!.id)}>
                Resend invitation
              </Button>
            )
          }
        >
          <b>{c.name} has not accepted its invitation.</b> {c.master!.display_name} was invited. Resend the email, or replace the client master if the address is wrong.
          {resend.isError && <> {errorMessage(resend.error)}</>}
        </Banner>
        </div>
      ))}
      <section className="panel" aria-label="Clients">
        <div className="panel-filters">
          <div className="search-inline">
            <Icon name="search" />
            <label className="visually-hidden" htmlFor="cs">
              Search clients
            </label>
            <input
              id="cs"
              className="input input--sm"
              type="search"
              placeholder="Search clients or people"
              value={q}
              onChange={(e) => {
                setQ(e.target.value)
                pager.reset()
              }}
            />
          </div>
          <label className="visually-hidden" htmlFor="cf">
            Status
          </label>
          <select
            id="cf"
            className="select select--sm"
            value={status}
            onChange={(e) => {
              setStatus(e.target.value)
              pager.reset()
            }}
          >
            <option value="">All statuses</option>
            <option value="active">Active</option>
            <option value="invited">Invitation pending</option>
            <option value="suspended">Suspended</option>
            <option value="archived">Archived</option>
          </select>
          <span className="meta" style={{ marginLeft: 'auto' }}>
            {query.data ? plural(items.length, 'client') : ''}
          </span>
        </div>
        <div className="panel__body panel__body--flush" style={{ overflow: 'auto' }}>
          {query.isPending ? (
            <div aria-busy="true" style={{ padding: 'var(--space-4)', display: 'grid', gap: 'var(--space-3)' }}>
              <Skeleton height={20} />
              <Skeleton height={20} />
              <Skeleton height={20} />
            </div>
          ) : query.isError ? (
            <div style={{ padding: 'var(--space-4)' }}>
              <Banner tone="danger" actions={<Button size="sm" onClick={() => void query.refetch()}>Try again</Button>}>
                {errorMessage(query.error)}
              </Banner>
            </div>
          ) : items.length === 0 ? (
            <EmptyState icon="building-2" title={dq || status ? 'No clients match' : 'No clients yet'}>
              {dq || status ? 'Try a different search or status.' : 'Create a client to start sharing projects with an organisation.'}
            </EmptyState>
          ) : (
            <table className="table table--tight">
              <thead>
                <tr>
                  <th scope="col">Client</th>
                  <th scope="col">Client master</th>
                  <th scope="col">People</th>
                  <th scope="col">Projects</th>
                  <th scope="col">Storage</th>
                  <th scope="col">Last activity</th>
                  <th scope="col">Status</th>
                </tr>
              </thead>
              <tbody>
                {items.map((c) => (
                  <tr key={c.id}>
                    <td>
                      <Link className="person" to="/admin/clients/$clientId" params={{ clientId: c.id }} style={{ color: 'inherit' }}>
                        <Avatar name={c.name} neutral />
                        <span className="person__name">{c.name}</span>
                      </Link>
                    </td>
                    <td>
                      {c.master ? (
                        <div className="person">
                          <Avatar name={c.master.display_name} neutral />
                          <div className="person__text">
                            <span className="person__name">{c.master.display_name}</span>
                            <span className="person__sub">{c.master.email}</span>
                          </div>
                        </div>
                      ) : (
                        <span className="muted">No master</span>
                      )}
                    </td>
                    <td className="num">{c.people_count}</td>
                    <td className="num">{c.project_count}</td>
                    <td className="num">{formatBytes(c.storage_bytes)}</td>
                    <td>{formatWhen(c.last_activity_at)}</td>
                    <td>
                      <StatusBadge status={c.invitation_pending && c.status === 'active' ? 'invited' : c.status} />
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </div>
        {(pager.hasPrevious || query.data?.next_cursor) && (
          <Pager
            summary={`Page ${pager.page}`}
            hasPrevious={pager.hasPrevious}
            hasNext={!!query.data?.next_cursor}
            onPrevious={pager.previous}
            onNext={() => query.data?.next_cursor && pager.next(query.data.next_cursor)}
            previousLabel="Previous"
            nextLabel="Next"
          />
        )}
      </section>
      {creating && <NewClientDialog onClose={() => setCreating(false)} onCreated={() => void qc.invalidateQueries({ queryKey: ['admin', 'clients'] })} />}
    </main>
  )
}

function NewClientDialog({ onClose, onCreated }: { onClose: () => void; onCreated: () => void }) {
  const toast = useToast()
  const navigate = useNavigate()
  const [f, setF] = useState({ name: '', code: '', contact_name: '', contact_email: '', master_name: '' })
  const si = useSignInState()
  const session = useSession()
  // Only the apps the portal has switched on globally can be offered. SFTP starts checked when it is on.
  // The system-wide set, not protocols_available: that is the admin's own access, which is off by default.
  const enabled: readonly string[] = session.features.protocols_enabled ?? session.features.protocols_available
  const available = (['sftp', 'ftps', 'webdav', 'ftp'] as const).filter((p) => enabled.includes(p))
  const [protocols, setProtocols] = useState<string[]>(() => (available.includes('sftp') ? ['sftp'] : []))
  const APP: Record<string, string> = { sftp: 'SFTP', ftps: 'FTPS', webdav: 'WebDAV', ftp: 'Plain FTP (not encrypted)' }
  const set = (k: keyof typeof f) => (e: React.ChangeEvent<HTMLInputElement>) => setF((p) => ({ ...p, [k]: e.target.value }))
  const m = useMutation({
    mutationFn: async () =>
      unwrap(
        await client.POST('/admin/clients', {
          body: {
            name: f.name.trim(),
            code: f.code.trim() || undefined,
            contact_name: f.contact_name.trim() || undefined,
            contact_email: f.contact_email.trim() || undefined,
            master: { display_name: f.master_name.trim(), ...signInBody(si.value) },
            allowed_protocols: protocols as ('sftp' | 'ftps' | 'webdav' | 'ftp')[],
          },
        }),
      ),
    onSuccess: (c) => {
      onCreated()
      toast.show({ message: si.value.mode === 'invite' ? `${c.name} created. An invitation was sent to ${si.value.email.trim()}.` : `${c.name} created. ${createdMessage(si.value, f.master_name.trim())}`, duration: si.value.mode === 'invite' ? undefined : 0 })
      onClose()
      void navigate({ to: '/admin/clients/$clientId', params: { clientId: c.id } })
    },
  })
  const fe = fieldErrors(m.error)
  const ready = f.name.trim() && f.master_name.trim() && signInReady(si.value)
  return (
    <Dialog
      open
      onClose={onClose}
      title="New client"
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button variant="primary" disabled={!ready || m.isPending} onClick={() => m.mutate()}>
            {m.isPending ? 'Creating' : 'Create client'}
          </Button>
        </>
      }
    >
      <form
        className="admin-dialog-grid"
        onSubmit={(e) => {
          e.preventDefault()
          if (ready && !m.isPending) m.mutate()
        }}
      >
        <TextField label="Client name" value={f.name} onChange={set('name')} error={fe['name']} required />
        <TextField label="Code (optional)" value={f.code} onChange={set('code')} error={fe['code']} help="A short identifier. Generated from the name if empty." />
        <TextField label="Contact name (optional)" value={f.contact_name} onChange={set('contact_name')} />
        <TextField label="Contact email (optional)" type="email" value={f.contact_email} onChange={set('contact_email')} error={fe['contact_email']} />
        <div className="label">Client master</div>
        <TextField label="Master name" value={f.master_name} onChange={set('master_name')} error={fe['master.display_name']} required />
        <SignInSetup state={si} emailLabel="Master email" errors={signInErrors(m.error, 'master.')} invitationHelp="They get an invitation and manage this client's team." />
        {available.length > 0 && (
          <fieldset className="field" style={{ border: 0, padding: 0, margin: 0 }}>
            <legend className="label">File transfer apps</legend>
            <span className="help">These let the client{'’'}s people connect with apps like FileZilla or WinSCP. People can always use the website.</span>
            {available.map((p) => (
              <Checkbox
                key={p}
                label={APP[p]}
                checked={protocols.includes(p)}
                onChange={(e) => setProtocols((l) => (e.target.checked ? [...l, p] : l.filter((x) => x !== p)))}
              />
            ))}
          </fieldset>
        )}
        <FormError error={m.error && Object.keys(fe).length === 0 ? m.error : null} />
      </form>
    </Dialog>
  )
}
