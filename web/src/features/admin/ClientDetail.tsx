// SPDX-License-Identifier: AGPL-3.0-only

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useParams } from '@tanstack/react-router'
import { useState } from 'react'
import { client, unwrap } from '../../api/client'
import type { components } from '../../api/schema'
import { Avatar, Badge, Banner, Button, ConfirmDialog, Dialog, DropdownMenu, EmptyState, IconButton, Radio, Select, Skeleton, Switch, TabPanel, Tabs, TextField, useToast, type MenuEntry } from '../../components/ui'
import { NotFoundPage } from '../../routes/NotFound'
import { can, useSession } from '../../session'
import { UserProtocolsDialog } from './ProtocolAccess'
import { runUserAction, USER_ACTION_DONE, type ClientDetail, type UserAction, type UserSummary } from './clientsApi'
import { SetPasswordDialog, SignInSetup, canSetPassword, createdMessage, signInBody, signInErrors, signInReady, useSignInState } from './SignInSetup'
import { AdminPage, FormError, PROFILE_LABEL, StatusBadge, errorMessage, fieldErrors, formatDate, formatWhen, isStatus, useReauth } from './lib'

type Protocol = components['schemas']['Protocol']

export function ClientDetailPage() {
  return (
    <AdminPage caps={['clients.view']}>
      <ClientDetailView />
    </AdminPage>
  )
}

const detailKey = (id: string) => ['admin', 'client', id]
const peopleKey = (id: string) => ['admin', 'client', id, 'people']

function ClientDetailView() {
  const { clientId } = useParams({ strict: false }) as { clientId: string }
  const s = useSession()
  const q = useQuery({
    queryKey: detailKey(clientId),
    queryFn: async () => unwrap(await client.GET('/admin/clients/{client_id}', { params: { path: { client_id: clientId } } })),
    retry: false,
  })
  if (q.isPending)
    return (
      <main className="page" aria-busy="true" aria-label="Client">
        <Skeleton height={28} width={260} />
        <div style={{ marginTop: 'var(--space-4)', display: 'grid', gap: 'var(--space-3)' }}>
          <Skeleton height={120} />
          <Skeleton height={200} />
        </div>
      </main>
    )
  if (q.isError) {
    if (isStatus(q.error, 404)) return <NotFoundPage />
    return (
      <main className="page">
        <Banner tone="danger" actions={<Button size="sm" onClick={() => void q.refetch()}>Try again</Button>}>
          {errorMessage(q.error)}
        </Banner>
      </main>
    )
  }
  return <ClientBody c={q.data} manage={can(s, 'clients.manage')} />
}

function ClientBody({ c, manage }: { c: ClientDetail; manage: boolean }) {
  const s = useSession()
  const qc = useQueryClient()
  const toast = useToast()
  const [tab, setTab] = useState('overview')
  const [dialog, setDialog] = useState<null | 'edit' | 'suspend' | 'reactivate' | 'archive' | 'master' | 'invite'>(null)
  const [reason, setReason] = useState('')
  const people = useQuery({
    queryKey: peopleKey(c.id),
    queryFn: async () => unwrap(await client.GET('/admin/users', { params: { query: { client_id: c.id, limit: 100 } } })),
    enabled: can(s, 'clients.view'),
  })

  const lifecycle = useMutation({
    mutationFn: async (kind: 'suspend' | 'reactivate' | 'archive') => {
      const params = { params: { path: { client_id: c.id } } }
      if (kind === 'suspend') return unwrap(await client.POST('/admin/clients/{client_id}/suspend', { ...params, body: { reason: reason.trim() || undefined } }))
      if (kind === 'reactivate') return unwrap(await client.POST('/admin/clients/{client_id}/reactivate', params))
      return unwrap(await client.POST('/admin/clients/{client_id}/archive', params))
    },
    onSuccess: (data, kind) => {
      qc.setQueryData(detailKey(c.id), data)
      void qc.invalidateQueries({ queryKey: ['admin', 'clients'] })
      toast.show({ message: kind === 'suspend' ? `${c.name} suspended` : kind === 'reactivate' ? `${c.name} reactivated` : `${c.name} archived` })
      setDialog(null)
      setReason('')
    },
  })

  const members = people.data?.items ?? []
  const tabs = [
    { id: 'overview', label: 'Overview' },
    { id: 'people', label: 'People', count: people.data ? members.length : c.people_count },
    { id: 'projects', label: 'Projects', count: c.project_count },
    { id: 'protocols', label: 'Protocols' },
    { id: 'activity', label: 'Activity' },
  ]
  const close = () => {
    setDialog(null)
    lifecycle.reset()
  }

  return (
    <main className="page" aria-label={c.name}>
      <div className="detail-head">
        <nav className="crumb-trail" aria-label="Breadcrumb">
          <Link to="/admin/clients">Clients</Link> › <span aria-current="page">{c.name}</span>
        </nav>
        <h1>{c.name}</h1>
        <StatusBadge status={c.status} />
        {manage && (
          <div className="page-title__actions">
            <Button icon="pencil" onClick={() => setDialog('edit')}>
              Edit
            </Button>
            {c.status === 'active' && (
              <Button variant="danger-quiet" icon="ban" onClick={() => setDialog('suspend')}>
                Suspend client
              </Button>
            )}
            {c.status === 'suspended' && (
              <Button icon="rotate-ccw" onClick={() => setDialog('reactivate')}>
                Reactivate client
              </Button>
            )}
            {c.status !== 'archived' && (
              <Button onClick={() => setDialog('archive')} icon="archive">
                Archive
              </Button>
            )}
          </div>
        )}
      </div>
      <Tabs tabs={tabs} value={tab} onChange={setTab} label="Client sections" variant="page" idPrefix="client" />

      <TabPanel idPrefix="client" tabId="overview" value={tab}>
        <div className="stack">
          <MasterPanel c={c} manage={manage} onReplace={() => setDialog('master')} />
          <section className="panel" aria-label="Contact">
            <div className="panel__head">
              <h2>Contact</h2>
            </div>
            <div className="panel__body">
              <dl className="kv">
                <dt>Name</dt>
                <dd>{c.contact_name || 'Not set'}</dd>
                <dt>Email</dt>
                <dd>{c.contact_email || 'Not set'}</dd>
                <dt>Phone</dt>
                <dd>{c.contact_phone || 'Not set'}</dd>
                <dt>Created</dt>
                <dd>{formatDate(c.created_at)}</dd>
              </dl>
              {c.notes && <p className="help">{c.notes}</p>}
            </div>
          </section>
        </div>
      </TabPanel>

      <TabPanel idPrefix="client" tabId="people" value={tab}>
        <PeoplePanel c={c} q={people} onInvite={() => setDialog('invite')} />
      </TabPanel>
      <TabPanel idPrefix="client" tabId="projects" value={tab}>
        <ProjectsPanel clientId={c.id} />
      </TabPanel>
      <TabPanel idPrefix="client" tabId="protocols" value={tab}>
        <ProtocolsPanel c={c} manage={manage} />
      </TabPanel>
      <TabPanel idPrefix="client" tabId="activity" value={tab}>
        <section className="panel" aria-label="Activity">
          <div className="panel__head">
            <h2>Activity</h2>
          </div>
          <div className="panel__body">
            {can(s, 'audit.view') ? (
              <p>
                <a href={`/admin/audit?client_id=${c.id}`}>Open the audit log for {c.name}</a>
                <span className="help"> to see sign-ins, file activity and changes.</span>
              </p>
            ) : (
              <p className="help">Activity for this client is in the audit log, which your role cannot open.</p>
            )}
          </div>
        </section>
      </TabPanel>

      <ConfirmDialog
        open={dialog === 'suspend'}
        onClose={close}
        onConfirm={() => lifecycle.mutate('suspend')}
        title={`Suspend ${c.name}?`}
        confirmLabel={lifecycle.isPending ? 'Suspending' : 'Suspend client'}
        destructive
      >
        <p>Everyone at this client is signed out and cannot sign in until you reactivate it.</p>
        <TextField label="Reason (optional)" value={reason} onChange={(e) => setReason(e.target.value)} />
        <FormError error={lifecycle.error} />
      </ConfirmDialog>
      <ConfirmDialog open={dialog === 'reactivate'} onClose={close} onConfirm={() => lifecycle.mutate('reactivate')} title={`Reactivate ${c.name}?`} confirmLabel={lifecycle.isPending ? 'Reactivating' : 'Reactivate client'}>
        <p>People at this client can sign in again.</p>
        <FormError error={lifecycle.error} />
      </ConfirmDialog>
      <ConfirmDialog open={dialog === 'archive'} onClose={close} onConfirm={() => lifecycle.mutate('archive')} title={`Archive ${c.name}?`} confirmLabel={lifecycle.isPending ? 'Archiving' : 'Archive client'} destructive>
        <p>Archived clients cannot sign in and no longer appear in active lists. Their files are kept.</p>
        <FormError error={lifecycle.error} />
      </ConfirmDialog>
      {dialog === 'edit' && <EditDialog c={c} onClose={() => setDialog(null)} />}
      {dialog === 'master' && <ReplaceMasterDialog c={c} members={members} onClose={() => setDialog(null)} />}
      {dialog === 'invite' && <InviteDialog c={c} onClose={() => setDialog(null)} />}
    </main>
  )
}

function MasterPanel({ c, manage, onReplace }: { c: ClientDetail; manage: boolean; onReplace: () => void }) {
  const m = c.master
  return (
    <section className="panel" aria-label="Client master">
      <div className="panel__head">
        <h2>Client master</h2>
        {manage && (
          <Button size="sm" onClick={onReplace}>
            {m ? 'Replace master' : 'Set master'}
          </Button>
        )}
      </div>
      <div className="panel__body">
        {m ? (
          <div className="master">
            <Avatar name={m.display_name} size="lg" />
            <div className="person__text">
              <span className="person__name">{m.display_name}</span>
              <span className="person__sub">
                {m.email} · {c.invitation_pending ? 'invitation not accepted yet' : `last active ${formatWhen(m.last_login_at).toLowerCase()}`}
              </span>
            </div>
          </div>
        ) : (
          <p className="help">This client has no master yet.</p>
        )}
        <p className="help master__note">
          The client master invites and suspends this client&apos;s team members and chooses which of the client&apos;s projects each member can use. You decide which projects the client has.
        </p>
      </div>
    </section>
  )
}

function PeoplePanel({ c, q, onInvite }: { c: ClientDetail; q: ReturnType<typeof useQuery<{ items: UserSummary[] }>>; onInvite: () => void }) {
  const s = useSession()
  const qc = useQueryClient()
  const toast = useToast()
  const manage = can(s, 'users.manage')
  const [confirm, setConfirm] = useState<UserSummary | null>(null)
  const [setPw, setSetPw] = useState<UserSummary | null>(null)
  const [proto, setProto] = useState<UserSummary | null>(null)
  const emailOff = s.features.email_configured === false
  const noMail = emailOff ? { disabled: true, hint: 'Email not set up' } : {}
  const act = useMutation({
    mutationFn: ({ action, id }: { action: UserAction; id: string }) => runUserAction(action, id),
    onSuccess: (_d, v) => {
      toast.show({ message: USER_ACTION_DONE[v.action] })
      void qc.invalidateQueries({ queryKey: peopleKey(c.id) })
      void qc.invalidateQueries({ queryKey: ['admin', 'clients'] })
      setConfirm(null)
    },
  })
  const items = q.data?.items ?? []
  const menu = (u: UserSummary): MenuEntry[] => {
    const e: MenuEntry[] = []
    if (u.status !== 'deactivated') e.push({ id: 'protocols', label: 'File-transfer access', icon: 'hard-drive', onSelect: () => setProto(u) })
    if (u.status === 'invited') e.push({ id: 'invitation', label: 'Resend invitation', icon: 'mail', ...noMail, onSelect: () => act.mutate({ action: 'invitation', id: u.id }) })
    if (u.status === 'active' && u.client_role !== 'master') e.push({ id: 'suspend', label: 'Suspend', icon: 'ban', danger: true, onSelect: () => setConfirm(u) })
    if (u.status === 'suspended') e.push({ id: 'reactivate', label: 'Reactivate', icon: 'rotate-ccw', onSelect: () => act.mutate({ action: 'reactivate', id: u.id }) })
    // The server refuses a reset unless the person is active and has an email address.
    if (u.status === 'active' && u.email) e.push({ id: 'password-reset', label: 'Send password reset email', icon: 'key-round', ...noMail, onSelect: () => act.mutate({ action: 'password-reset', id: u.id }) })
    if (canSetPassword(u, s.user.id)) e.push({ id: 'set-password', label: 'Set password', icon: 'key-round', onSelect: () => setSetPw(u) })
    e.push({ id: 'unlock', label: 'Unlock account', icon: 'lock-open', onSelect: () => act.mutate({ action: 'unlock', id: u.id }) })
    return e
  }
  return (
    <section className="panel" aria-label="People">
      <div className="panel__head">
        <h2>People</h2>
        <span className="meta">{items.length} {items.length === 1 ? 'person' : 'people'}</span>
        {manage && c.status === 'active' && (
          <Button size="sm" icon="user-plus" onClick={onInvite}>
            Add team member
          </Button>
        )}
      </div>
      {act.isError && (
        <div style={{ padding: 'var(--space-3) var(--space-4)' }}>
          <FormError error={act.error} />
        </div>
      )}
      <div className="panel__body panel__body--flush" style={{ overflow: 'auto' }}>
        {q.isPending ? (
          <div aria-busy="true" style={{ padding: 'var(--space-4)' }}>
            <Skeleton height={20} />
          </div>
        ) : q.isError ? (
          <div style={{ padding: 'var(--space-4)' }}>
            <Banner tone="danger" actions={<Button size="sm" onClick={() => void q.refetch()}>Try again</Button>}>
              {errorMessage(q.error)}
            </Banner>
          </div>
        ) : items.length === 0 ? (
          <EmptyState icon="users" title="No people yet">Invite the client master or team members to get started.</EmptyState>
        ) : (
          <table className="table table--tight">
            <thead>
              <tr>
                <th scope="col">Person</th>
                <th scope="col">Role</th>
                <th scope="col">Project access</th>
                <th scope="col">Last active</th>
                <th scope="col">Status</th>
                <th scope="col">
                  <span className="visually-hidden">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {items.map((u) => (
                <tr key={u.id}>
                  <td>
                    <div className="person">
                      <Avatar name={u.display_name} neutral={u.client_role !== 'master'} />
                      <div className="person__text">
                        <span className="person__name">{u.display_name}</span>
                        <span className="person__sub">{u.email}</span>
                      </div>
                    </div>
                  </td>
                  <td>{u.client_role === 'master' ? 'Client master' : 'Member'}</td>
                  <td>{u.project_access_summary ?? 'None'}</td>
                  <td>{formatWhen(u.last_login_at)}</td>
                  <td>
                    <StatusBadge status={u.status} />
                  </td>
                  <td className="col-actions">
                    {manage && (
                      <DropdownMenu
                        align="end"
                        label={`Actions for ${u.display_name}`}
                        items={menu(u)}
                        trigger={(props) => <IconButton {...props} icon="ellipsis" size="sm" aria-label={`More actions for ${u.display_name}`} />}
                      />
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </div>
      <ConfirmDialog
        open={!!confirm}
        onClose={() => setConfirm(null)}
        onConfirm={() => confirm && act.mutate({ action: 'suspend', id: confirm.id })}
        title={`Suspend ${confirm?.display_name ?? ''}?`}
        confirmLabel={act.isPending ? 'Suspending' : 'Suspend'}
        destructive
      >
        <p>They are signed out and cannot sign in until reactivated.</p>
      </ConfirmDialog>
      {setPw && <SetPasswordDialog user={setPw} onClose={() => setSetPw(null)} />}
      {proto && <UserProtocolsDialog key={proto.id} user={proto} clientProtocols={c.allowed_protocols ?? []} onClose={() => setProto(null)} />}
    </section>
  )
}

function ProjectsPanel({ clientId }: { clientId: string }) {
  const s = useSession()
  const allowed = can(s, 'projects.view_all')
  const q = useQuery({
    queryKey: ['admin', 'client', clientId, 'grants'],
    queryFn: async () => unwrap(await client.GET('/admin/clients/{client_id}/grants', { params: { path: { client_id: clientId } } })),
    enabled: allowed,
  })
  return (
    <section className="panel" aria-label="Projects granted">
      <div className="panel__head">
        <h2>Projects granted</h2>
      </div>
      <div className="panel__body panel__body--flush" style={{ overflow: 'auto' }}>
        {!allowed ? (
          <p className="help" style={{ padding: 'var(--space-4)' }}>Your role cannot view projects.</p>
        ) : q.isPending ? (
          <div aria-busy="true" style={{ padding: 'var(--space-4)' }}>
            <Skeleton height={20} />
          </div>
        ) : q.isError ? (
          <div style={{ padding: 'var(--space-4)' }}>
            <Banner tone="danger" actions={<Button size="sm" onClick={() => void q.refetch()}>Try again</Button>}>
              {errorMessage(q.error)}
            </Banner>
          </div>
        ) : q.data.items.length === 0 ? (
          <EmptyState icon="folder-kanban" title="No projects granted">Grant this client access from a project&apos;s Access page.</EmptyState>
        ) : (
          <table className="table table--tight">
            <thead>
              <tr>
                <th scope="col">Project</th>
                <th scope="col">Access profile</th>
                <th scope="col">Expires</th>
                <th scope="col">Granted</th>
              </tr>
            </thead>
            <tbody>
              {q.data.items.map((g) => (
                <tr key={g.id}>
                  <td>
                    <Link className="person__name" to="/admin/projects/$projectId/access" params={{ projectId: g.project_id }}>
                      Open project access
                    </Link>
                  </td>
                  <td>
                    <Badge variant="accent">{PROFILE_LABEL[g.profile] ?? g.profile}</Badge>
                    {g.can_share && <span className="help"> Can share</span>}
                  </td>
                  <td>{g.expires_at ? formatDate(g.expires_at) : 'No expiry'}</td>
                  <td>
                    {g.created_by ? `${g.created_by.display_name} · ` : ''}
                    {formatDate(g.created_at)}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </div>
      <p className="panel__intro" style={{ paddingBottom: 'var(--space-3)' }}>
        A grant is the most any person at this client can have in the project. The client master can narrow it for each team member.
      </p>
    </section>
  )
}

const PROTOCOLS: { id: Protocol; label: string; help: string }[] = [
  { id: 'sftp', label: 'SFTP', help: 'For WinSCP, FileZilla and Cyberduck.' },
  { id: 'ftps', label: 'FTPS', help: 'FTP over TLS. Turn on only if the client needs it.' },
  { id: 'webdav', label: 'WebDAV', help: 'Map a project as a network drive.' },
]

function ProtocolsPanel({ c, manage }: { c: ClientDetail; manage: boolean }) {
  const qc = useQueryClient()
  const toast = useToast()
  const save = useMutation({
    mutationFn: async (body: { allowed_protocols?: Protocol[]; sharing?: { links_enabled?: boolean; upload_requests_enabled?: boolean } }) =>
      unwrap(await client.PATCH('/admin/clients/{client_id}', { params: { path: { client_id: c.id } }, body })),
    onSuccess: (data) => {
      qc.setQueryData(detailKey(c.id), data)
      void qc.invalidateQueries({ queryKey: ['admin', 'clients'] })
      toast.show({ message: 'Saved' })
    },
  })
  const allowed = c.allowed_protocols ?? []
  const toggle = (p: Protocol, on: boolean) => save.mutate({ allowed_protocols: on ? [...allowed, p] : allowed.filter((x) => x !== p) })
  const links = c.sharing?.links_enabled ?? false
  const uploads = c.sharing?.upload_requests_enabled ?? false
  return (
    <div className="split split--even">
      <section className="panel" aria-label="Protocols allowed">
        <div className="panel__head">
          <h2>Protocols allowed</h2>
        </div>
        <div className="panel__body panel__body--flush">
          <div className="setting">
            <div className="setting__text">
              <label className="label" htmlFor="pr-web">Web</label>
              <span className="help">Always on. Every user can sign in with a browser.</span>
            </div>
            <span className="setting__state">On</span>
            <Switch id="pr-web" checked disabled readOnly />
          </div>
          {PROTOCOLS.map((p) => {
            const on = allowed.includes(p.id)
            return (
              <div className="setting" key={p.id}>
                <div className="setting__text">
                  <label className="label" htmlFor={`pr-${p.id}`}>{p.label}</label>
                  <span className="help">{p.help}</span>
                </div>
                <span className="setting__state">{on ? 'On' : 'Off'}</span>
                <Switch id={`pr-${p.id}`} checked={on} disabled={!manage || save.isPending} onChange={(e) => toggle(p.id, e.target.checked)} />
              </div>
            )
          })}
        </div>
      </section>
      <section className="panel" aria-label="Sharing">
        <div className="panel__head">
          <h2>Sharing</h2>
        </div>
        <div className="panel__body panel__body--flush">
          <div className="setting">
            <div className="setting__text">
              <label className="label" htmlFor="sh-links">Share links</label>
              <span className="help">People here can send links to files and folders they can download.</span>
            </div>
            <span className="setting__state">{links ? 'On' : 'Off'}</span>
            <Switch id="sh-links" checked={links} disabled={!manage || save.isPending} onChange={(e) => save.mutate({ sharing: { links_enabled: e.target.checked, upload_requests_enabled: uploads } })} />
          </div>
          <div className="setting">
            <div className="setting__text">
              <label className="label" htmlFor="sh-up">Upload requests</label>
              <span className="help">Let people collect files from outsiders without a sign-in.</span>
            </div>
            <span className="setting__state">{uploads ? 'On' : 'Off'}</span>
            <Switch id="sh-up" checked={uploads} disabled={!manage || save.isPending} onChange={(e) => save.mutate({ sharing: { links_enabled: links, upload_requests_enabled: e.target.checked } })} />
          </div>
        </div>
        {save.isError && (
          <div style={{ padding: 'var(--space-3) var(--space-4)' }}>
            <FormError error={save.error} />
          </div>
        )}
      </section>
    </div>
  )
}

function EditDialog({ c, onClose }: { c: ClientDetail; onClose: () => void }) {
  const qc = useQueryClient()
  const toast = useToast()
  const [f, setF] = useState({ name: c.name, code: c.code, contact_name: c.contact_name ?? '', contact_email: c.contact_email ?? '', contact_phone: c.contact_phone ?? '', notes: c.notes ?? '' })
  const set = (k: keyof typeof f) => (e: React.ChangeEvent<HTMLInputElement>) => setF((p) => ({ ...p, [k]: e.target.value }))
  const m = useMutation({
    mutationFn: async () =>
      unwrap(
        await client.PATCH('/admin/clients/{client_id}', {
          params: { path: { client_id: c.id } },
          body: { name: f.name.trim(), code: f.code.trim(), contact_name: f.contact_name.trim(), contact_email: f.contact_email.trim(), contact_phone: f.contact_phone.trim(), notes: f.notes.trim() },
        }),
      ),
    onSuccess: (data) => {
      qc.setQueryData(detailKey(c.id), data)
      void qc.invalidateQueries({ queryKey: ['admin', 'clients'] })
      toast.show({ message: 'Client updated' })
      onClose()
    },
  })
  const fe = fieldErrors(m.error)
  return (
    <Dialog
      open
      onClose={onClose}
      title="Edit client"
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button variant="primary" disabled={!f.name.trim() || m.isPending} onClick={() => m.mutate()}>
            {m.isPending ? 'Saving' : 'Save'}
          </Button>
        </>
      }
    >
      <form className="admin-dialog-grid" onSubmit={(e) => { e.preventDefault(); if (f.name.trim() && !m.isPending) m.mutate() }}>
        <TextField label="Client name" value={f.name} onChange={set('name')} error={fe['name']} required />
        <TextField label="Code" value={f.code} onChange={set('code')} error={fe['code']} />
        <TextField label="Contact name" value={f.contact_name} onChange={set('contact_name')} />
        <TextField label="Contact email" type="email" value={f.contact_email} onChange={set('contact_email')} error={fe['contact_email']} />
        <TextField label="Contact phone" value={f.contact_phone} onChange={set('contact_phone')} />
        <TextField label="Notes" value={f.notes} onChange={set('notes')} />
        <FormError error={m.error && Object.keys(fe).length === 0 ? m.error : null} />
      </form>
    </Dialog>
  )
}

function InviteDialog({ c, onClose }: { c: ClientDetail; onClose: () => void }) {
  const qc = useQueryClient()
  const toast = useToast()
  const [name, setName] = useState('')
  const si = useSignInState()
  const m = useMutation({
    mutationFn: async () => unwrap(await client.POST('/admin/clients/{client_id}/users', { params: { path: { client_id: c.id } }, body: { display_name: name.trim(), ...signInBody(si.value) } })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: peopleKey(c.id) })
      void qc.invalidateQueries({ queryKey: detailKey(c.id) })
      toast.show({ message: createdMessage(si.value, name.trim()), duration: si.value.mode === 'invite' ? undefined : 0 })
      onClose()
    },
  })
  const fe = fieldErrors(m.error)
  const ready = name.trim() && signInReady(si.value)
  return (
    <Dialog
      open
      onClose={onClose}
      title="Add team member"
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button variant="primary" disabled={!ready || m.isPending} onClick={() => m.mutate()}>
            {m.isPending ? (si.value.mode === 'invite' ? 'Sending' : 'Creating') : si.value.mode === 'invite' ? 'Send invitation' : 'Create team member'}
          </Button>
        </>
      }
    >
      <form className="admin-dialog-grid" onSubmit={(e) => { e.preventDefault(); if (ready && !m.isPending) m.mutate() }}>
        <TextField label="Name" value={name} onChange={(e) => setName(e.target.value)} error={fe['display_name']} required />
        <SignInSetup state={si} errors={signInErrors(m.error)} invitationHelp="The client master chooses which projects they can use." />
        <FormError error={m.error && Object.keys(fe).length === 0 ? m.error : null} />
      </form>
    </Dialog>
  )
}

function ReplaceMasterDialog({ c, members, onClose }: { c: ClientDetail; members: UserSummary[]; onClose: () => void }) {
  const qc = useQueryClient()
  const toast = useToast()
  const withReauth = useReauth()
  const candidates = members.filter((u) => u.status === 'active' && u.client_role !== 'master')
  const [mode, setMode] = useState<'existing' | 'new'>(candidates.length ? 'existing' : 'new')
  const [existing, setExisting] = useState(candidates[0]?.id ?? '')
  const [name, setName] = useState('')
  const si = useSignInState()
  const [password, setPassword] = useState('')
  const m = useMutation({
    mutationFn: async () =>
      withReauth(async () =>
        unwrap(
          await client.PUT('/admin/clients/{client_id}/master', {
            params: { path: { client_id: c.id } },
            body: mode === 'existing' ? { existing_user_id: existing, password } : { new_master: { display_name: name.trim(), ...signInBody(si.value) }, password },
          }),
        ),
      ),
    onSuccess: (data) => {
      qc.setQueryData(detailKey(c.id), data)
      void qc.invalidateQueries({ queryKey: peopleKey(c.id) })
      void qc.invalidateQueries({ queryKey: ['admin', 'clients'] })
      toast.show({ message: mode === 'new' && si.value.mode === 'password' ? `Client master changed. ${createdMessage(si.value, name.trim())}` : 'Client master changed', duration: mode === 'new' && si.value.mode === 'password' ? 0 : undefined })
      onClose()
    },
  })
  const ready = password && (mode === 'existing' ? existing : name.trim() && signInReady(si.value))
  const fe = fieldErrors(m.error)
  return (
    <Dialog
      open
      onClose={onClose}
      title={c.master ? 'Replace client master' : 'Set client master'}
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button variant="primary" disabled={!ready || m.isPending} onClick={() => m.mutate()}>
            {m.isPending ? 'Saving' : 'Change master'}
          </Button>
        </>
      }
    >
      <form className="admin-dialog-grid" onSubmit={(e) => { e.preventDefault(); if (ready && !m.isPending) m.mutate() }}>
        <div role="radiogroup" aria-label="New master" style={{ display: 'grid', gap: 'var(--space-2)' }}>
          {candidates.length > 0 && <Radio name="mm" label="An existing team member" checked={mode === 'existing'} onChange={() => setMode('existing')} />}
          <Radio name="mm" label="Someone new" checked={mode === 'new'} onChange={() => setMode('new')} />
        </div>
        {mode === 'existing' ? (
          <Select label="Team member" value={existing} onChange={(e) => setExisting(e.target.value)}>
            {candidates.map((u) => (
              <option key={u.id} value={u.id}>
                {u.display_name} · {u.email}
              </option>
            ))}
          </Select>
        ) : (
          <>
            <TextField label="Name" value={name} onChange={(e) => setName(e.target.value)} error={fe['new_master.display_name']} />
            <SignInSetup state={si} errors={signInErrors(m.error, 'new_master.')} />
          </>
        )}
        <TextField label="Your password" type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} error={fe['password']} help="The current master loses master rights and becomes a member." />
        <FormError error={m.error && Object.keys(fe).length === 0 ? m.error : null} />
      </form>
    </Dialog>
  )
}
