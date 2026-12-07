// SPDX-License-Identifier: AGPL-3.0-only

import { useMemo, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { client, unwrap } from '../../api/client'
import { fetchAllClients } from './clientsApi'
import type { components } from '../../api/schema'
import { Icon } from '../../components/Icon'
import {
  Avatar,
  Badge,
  Banner,
  Button,
  Checkbox,
  ConfirmDialog,
  Dialog,
  DropdownMenu,
  EmptyState,
  IconButton,
  Pager,
  Select,
  Skeleton,
  Tabs,
  TabPanel,
  TextField,
  useToast,
  type MenuEntry,
} from '../../components/ui'
import { can, useSession } from '../../session'
import { UserProtocolsDialog, protocolSummary } from './ProtocolAccess'
import { SetPasswordDialog, SignInSetup, canSetPassword, createdMessage, signInBody, signInErrors, signInReady, useSignInState } from './SignInSetup'
import { AdminPage, FormError, StatusBadge, errorMessage, formatWhen, plural, useCursorPager, useDebounced, useReauth } from './lib'

type User = components['schemas']['UserSummary']
type Role = components['schemas']['StaffRole']

const PROTOCOL_ON = (u: User) => (u.allowed_protocols.length > 0 ? protocolSummary(u.allowed_protocols) : 'Off')

function PersonCell({ u }: { u: User }) {
  return (
    <div className="person">
      <Avatar name={u.display_name} neutral={u.kind !== 'admin'} />
      <span>
        <span className="person__name">{u.display_name}</span>
        <span className="person__sub">{u.email ?? u.username}</span>
      </span>
    </div>
  )
}

function isLocked(u: User): boolean {
  const l = (u as { locked_until?: string | null }).locked_until
  return !!l && new Date(l) > new Date()
}

type Action = 'suspend' | 'reactivate' | 'reset' | 'unlock' | 'invite' | 'role' | 'setpw' | 'protocols'

function useUserActions() {
  const qc = useQueryClient()
  const toast = useToast()
  const reauth = useReauth()
  return useMutation({
    mutationFn: async (a: { action: Exclude<Action, 'setpw' | 'protocols'>; user: User; reason?: string; roleId?: string }) => {
      const path = { user_id: a.user.id }
      switch (a.action) {
        case 'suspend':
          unwrap(await client.POST('/admin/users/{user_id}/suspend', { params: { path }, body: a.reason ? { reason: a.reason } : {} }))
          return `${a.user.display_name} is suspended.`
        case 'reactivate':
          unwrap(await client.POST('/admin/users/{user_id}/reactivate', { params: { path } }))
          return `${a.user.display_name} can sign in again.`
        case 'reset':
          unwrap(await client.POST('/admin/users/{user_id}/password-reset', { params: { path } }))
          return `Password reset email sent to ${a.user.email ?? a.user.display_name}.`
        case 'unlock':
          unwrap(await client.POST('/admin/users/{user_id}/unlock', { params: { path } }))
          return `${a.user.display_name} is unlocked.`
        case 'invite':
          unwrap(await client.POST('/admin/users/{user_id}/invitation', { params: { path } }))
          return `Invitation sent to ${a.user.email ?? a.user.display_name}.`
        case 'role':
          await reauth(async () => unwrap(await client.PUT('/admin/users/{user_id}/staff-role', { params: { path }, body: { staff_role_id: a.roleId! } })))
          return `${a.user.display_name}'s role is changed.`
      }
    },
    onSuccess: (msg) => {
      toast.show({ message: msg })
      void qc.invalidateQueries({ queryKey: ['admin', 'users'] })
      void qc.invalidateQueries({ queryKey: ['admin', 'staff-roles'] })
    },
  })
}

function rowMenu(u: User, allowed: boolean, ask: (a: Action) => void, staff: boolean, emailOff: boolean, selfId: string, canProtocols = false): MenuEntry[] {
  const proto: MenuEntry[] = canProtocols && u.status !== 'deactivated' ? [{ id: 'protocols', label: 'File-transfer access', icon: 'hard-drive', onSelect: () => ask('protocols') }] : []
  if (u.kind === 'admin') return proto
  if (!allowed) return proto
  const noMail = emailOff ? { disabled: true, hint: 'Email not set up' } : {}
  const items: MenuEntry[] = [...proto]
  if (staff) items.push({ id: 'role', label: 'Change role', icon: 'shield', onSelect: () => ask('role') })
  if (u.status === 'invited') items.push({ id: 'invite', label: 'Resend invitation', icon: 'mail', ...noMail, onSelect: () => ask('invite') })
  // The server refuses a reset unless the person is active and has an email address.
  if (u.status === 'active' && u.email) items.push({ id: 'reset', label: 'Send password reset email', icon: 'key-round', ...noMail, onSelect: () => ask('reset') })
  if (canSetPassword(u, selfId)) items.push({ id: 'setpw', label: 'Set password', icon: 'key-round', onSelect: () => ask('setpw') })
  if (isLocked(u)) items.push({ id: 'unlock', label: 'Unlock sign-in', icon: 'lock-open', onSelect: () => ask('unlock') })
  if (u.status === 'suspended') items.push({ id: 'reactivate', label: 'Reactivate', icon: 'circle-check', onSelect: () => ask('reactivate') })
  else if (u.status !== 'deactivated') items.push({ type: 'separator' }, { id: 'suspend', label: 'Suspend', icon: 'ban', danger: true, onSelect: () => ask('suspend') })
  return items
}

function UserActionsDialogs({ pending, roles, close }: { pending: { action: Action; user: User } | null; roles: Role[]; close: () => void }) {
  const m = useUserActions()
  const [reason, setReason] = useState('')
  const [roleId, setRoleId] = useState('')
  const open = pending?.action
  function done() {
    m.reset()
    setReason('')
    close()
  }
  async function run(extra: { reason?: string; roleId?: string } = {}) {
    if (!pending) return
    try {
      if (pending.action === 'setpw' || pending.action === 'protocols') return
      await m.mutateAsync({ action: pending.action, user: pending.user, ...extra })
      done()
    } catch {
      /* shown inline */
    }
  }
  const name = pending?.user.display_name ?? ''
  return (
    <>
      <Dialog
        open={open === 'suspend'}
        onClose={done}
        title={`Suspend ${name}`}
        footer={
          <>
            <Button onClick={done}>Cancel</Button>
            <Button variant="danger" disabled={m.isPending} onClick={() => run({ reason: reason.trim() || undefined })}>
              {m.isPending ? 'Suspending' : 'Suspend'}
            </Button>
          </>
        }
      >
        <div className="admin-dialog-grid">
          <p className="help">{name} is signed out and cannot sign in until you reactivate the account.</p>
          <TextField label="Reason (optional)" value={reason} onChange={(e) => setReason(e.target.value)} />
          {m.isError && <FormError error={m.error} />}
        </div>
      </Dialog>
      <Dialog
        open={open === 'role'}
        onClose={done}
        title={`Change role for ${name}`}
        footer={
          <>
            <Button onClick={done}>Cancel</Button>
            <Button variant="primary" disabled={m.isPending || !(roleId || pending?.user.staff_role?.id)} onClick={() => run({ roleId: roleId || pending?.user.staff_role?.id })}>
              {m.isPending ? 'Saving' : 'Save role'}
            </Button>
          </>
        }
      >
        <div className="admin-dialog-grid">
          <Select label="Role" value={roleId || pending?.user.staff_role?.id || ''} onChange={(e) => setRoleId(e.target.value)}>
            {roles.map((r) => (
              <option key={r.id} value={r.id}>
                {r.name}
              </option>
            ))}
          </Select>
          {m.isError && <FormError error={m.error} />}
        </div>
      </Dialog>
      {open === 'setpw' && pending && <SetPasswordDialog user={pending.user} onClose={done} />}
      {open === 'protocols' && pending && <UserProtocolsDialog key={pending.user.id} user={pending.user} onClose={done} />}
      <ConfirmDialog
        open={open === 'reset'}
        onClose={done}
        onConfirm={() => run()}
        title="Send a password reset email?"
        confirmLabel={m.isPending ? 'Sending' : 'Send email'}
      >
        <p>{name} gets an email with a link to choose a new password. Their current password keeps working until they use it.</p>
        {m.isError && <FormError error={m.error} />}
      </ConfirmDialog>
      <ConfirmDialog open={open === 'reactivate'} onClose={done} onConfirm={() => run()} title={`Reactivate ${name}?`} confirmLabel={m.isPending ? 'Reactivating' : 'Reactivate'}>
        <p>{name} can sign in again with their current password.</p>
        {m.isError && <FormError error={m.error} />}
      </ConfirmDialog>
      <ConfirmDialog open={open === 'unlock'} onClose={done} onConfirm={() => run()} title={`Unlock ${name}?`} confirmLabel={m.isPending ? 'Unlocking' : 'Unlock'}>
        <p>Sign-in was paused after too many failed attempts. Unlocking lets {name} try again now.</p>
        {m.isError && <FormError error={m.error} />}
      </ConfirmDialog>
      <ConfirmDialog open={open === 'invite'} onClose={done} onConfirm={() => run()} title="Resend the invitation?" confirmLabel={m.isPending ? 'Sending' : 'Resend'}>
        <p>{name} gets a new invitation email. The earlier link stops working.</p>
        {m.isError && <FormError error={m.error} />}
      </ConfirmDialog>
    </>
  )
}

function LoadError({ error, retry }: { error: unknown; retry: () => void }) {
  return (
    <Banner tone="danger" actions={<Button size="sm" onClick={retry}>Try again</Button>}>
      {errorMessage(error)}
    </Banner>
  )
}

function TableSkeleton() {
  return (
    <div className="panel__body" aria-busy="true" aria-label="Loading">
      {[0, 1, 2].map((i) => (
        <div key={i} style={{ padding: 'var(--space-2) 0' }}>
          <Skeleton width="100%" height={32} />
        </div>
      ))}
    </div>
  )
}

// ---- Company staff ---------------------------------------------------------------------------

function StaffTab({ roles }: { roles: Role[] }) {
  const s = useSession()
  const emailOff = s.features.email_configured === false
  const [pending, setPending] = useState<{ action: Action; user: User } | null>(null)
  const q = useQuery({
    queryKey: ['admin', 'users', 'company'],
    queryFn: async () => {
      const [a, s] = await Promise.all([
        client.GET('/admin/users', { params: { query: { kind: 'admin', limit: 100 } } }).then(unwrap),
        client.GET('/admin/users', { params: { query: { kind: 'staff', limit: 100 } } }).then(unwrap),
      ])
      return [...a.items, ...s.items]
    },
  })
  return (
    <section className="panel" aria-label="Company staff">
      <div className="panel__body panel__body--flush">
        {q.isPending ? (
          <TableSkeleton />
        ) : q.isError ? (
          <div className="panel__body">
            <LoadError error={q.error} retry={() => void q.refetch()} />
          </div>
        ) : q.data.length === 0 ? (
          <EmptyState icon="users" title="No staff yet">Add a staff member to share the work of running the portal.</EmptyState>
        ) : (
          <table className="table table--plain" aria-label="Company staff">
            <thead>
              <tr>
                <th>Person</th>
                <th style={{ width: 190 }}>Role</th>
                <th style={{ width: 150 }}>File access</th>
                <th style={{ width: 140 }}>Protocol access</th>
                <th style={{ width: 140 }}>Last active</th>
                <th style={{ width: 140 }}>Status</th>
                <th className="col-actions"><span className="visually-hidden">Actions</span></th>
              </tr>
            </thead>
            <tbody>
              {q.data.map((u) => {
                const items = rowMenu(u, true, (action) => setPending({ action, user: u }), true, emailOff, s.user.id, can(s, 'protocols.manage'))
                return (
                  <tr key={u.id}>
                    <td><PersonCell u={u} /></td>
                    <td>{u.kind === 'admin' ? <Badge variant="accent">Portal admin</Badge> : (u.staff_role?.name ?? 'No role')}</td>
                    <td>{u.kind === 'admin' || u.file_access === 'all_projects' ? 'All projects' : 'Granted projects'}</td>
                    <td>{PROTOCOL_ON(u)}</td>
                    <td>{formatWhen(u.last_login_at)}</td>
                    <td><StatusBadge status={u.status} /></td>
                    <td className="col-actions">
                      {items.length > 0 && (
                        <span className="row-actions">
                          <DropdownMenu
                            align="end"
                            items={items}
                            label={`Actions for ${u.display_name}`}
                            trigger={(p) => <IconButton {...p} icon="ellipsis" size="sm" aria-label={`More actions for ${u.display_name}`} />}
                          />
                        </span>
                      )}
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        )}
      </div>
      <UserActionsDialogs pending={pending} roles={roles} close={() => setPending(null)} />
    </section>
  )
}

// ---- Client users ----------------------------------------------------------------------------

function ClientUsersTab({ canManage, canClients }: { canManage: boolean; canClients: boolean }) {
  const s = useSession()
  const emailOff = s.features.email_configured === false
  const [search, setSearch] = useState('')
  const [status, setStatus] = useState('')
  const [clientId, setClientId] = useState('')
  const q = useDebounced(search.trim())
  const pager = useCursorPager()
  const [pending, setPending] = useState<{ action: Action; user: User } | null>(null)
  const clients = useQuery({
    queryKey: ['admin', 'clients', 'options'],
    enabled: canClients,
    queryFn: () => fetchAllClients(),
  })
  const users = useQuery({
    queryKey: ['admin', 'users', 'client', q, status, clientId, pager.cursor],
    queryFn: async () =>
      unwrap(
        await client.GET('/admin/users', {
          params: {
            query: {
              kind: 'client',
              limit: 25,
              q: q || undefined,
              status: (status || undefined) as User['status'] | undefined,
              client_id: clientId || undefined,
              cursor: pager.cursor,
            },
          },
        }),
      ),
  })
  const rows = users.data?.items ?? []
  return (
    <section className="panel" aria-label="Client users">
      <div className="panel-filters">
        <div className="search-inline">
          <Icon name="search" />
          <label className="visually-hidden" htmlFor="people-search">Search client users</label>
          <input id="people-search" className="input input--sm" type="search" placeholder="Search by name or email" value={search} onChange={(e) => { setSearch(e.target.value); pager.reset() }} />
        </div>
        <label className="visually-hidden" htmlFor="people-status">Status</label>
        <select id="people-status" className="select select--sm" value={status} onChange={(e) => { setStatus(e.target.value); pager.reset() }}>
          <option value="">All statuses</option>
          <option value="active">Active</option>
          <option value="invited">Invitation pending</option>
          <option value="suspended">Suspended</option>
          <option value="deactivated">Deactivated</option>
        </select>
        {canClients && (
          <>
            <label className="visually-hidden" htmlFor="people-client">Client</label>
            <select id="people-client" className="select select--sm" value={clientId} onChange={(e) => { setClientId(e.target.value); pager.reset() }}>
              <option value="">All clients</option>
              {(clients.data ?? []).map((c) => (
                <option key={c.id} value={c.id}>{c.name}</option>
              ))}
            </select>
          </>
        )}
      </div>
      <div className="panel__body panel__body--flush" style={{ overflow: 'auto' }}>
        {users.isPending ? (
          <TableSkeleton />
        ) : users.isError ? (
          <div className="panel__body">
            <LoadError error={users.error} retry={() => void users.refetch()} />
          </div>
        ) : rows.length === 0 ? (
          <EmptyState icon="users" title="No client users found">{q || status || clientId ? 'Try a different search or filter.' : 'People invited by a client master or by you appear here.'}</EmptyState>
        ) : (
          <table className="table table--plain" aria-label="Client users">
            <thead>
              <tr>
                <th>Person</th>
                <th style={{ width: 200 }}>Client</th>
                <th style={{ width: 130 }}>Role</th>
                <th style={{ width: 160 }}>Last active</th>
                <th style={{ width: 160 }}>Status</th>
                <th className="col-actions"><span className="visually-hidden">Actions</span></th>
              </tr>
            </thead>
            <tbody>
              {rows.map((u) => {
                const items = rowMenu(u, canManage, (action) => setPending({ action, user: u }), false, emailOff, s.user.id, canManage)
                return (
                  <tr key={u.id}>
                    <td><PersonCell u={u} /></td>
                    <td>{u.client?.name ?? ''}</td>
                    <td>{u.client_role === 'master' ? 'Client master' : 'Member'}</td>
                    <td>{formatWhen(u.last_login_at)}</td>
                    <td>
                      <StatusBadge status={u.status} />
                      {isLocked(u) && <Badge variant="warning" icon="lock">Locked</Badge>}
                    </td>
                    <td className="col-actions">
                      {items.length > 0 && (
                        <span className="row-actions">
                          <DropdownMenu
                            align="end"
                            items={items}
                            label={`Actions for ${u.display_name}`}
                            trigger={(p) => <IconButton {...p} icon="ellipsis" size="sm" aria-label={`More actions for ${u.display_name}`} />}
                          />
                        </span>
                      )}
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        )}
      </div>
      {users.data && (rows.length > 0 || pager.hasPrevious) && (
        <Pager
          summary={`Page ${pager.page}, ${plural(rows.length, 'person', 'people')}`}
          previousLabel="Previous"
          nextLabel="Next"
          hasPrevious={pager.hasPrevious}
          hasNext={!!users.data.next_cursor}
          onPrevious={pager.previous}
          onNext={() => users.data?.next_cursor && pager.next(users.data.next_cursor)}
        />
      )}
      <UserActionsDialogs pending={pending} roles={[]} close={() => setPending(null)} />
    </section>
  )
}

// ---- Roles -----------------------------------------------------------------------------------

function RoleDialog({ role, caps, open, onClose }: { role: Role | null; caps: components['schemas']['CapabilityInfo'][]; open: boolean; onClose: () => void }) {
  const qc = useQueryClient()
  const toast = useToast()
  const reauth = useReauth()
  const [name, setName] = useState(role?.name ?? '')
  const [sel, setSel] = useState<Set<string>>(new Set(role?.capabilities ?? []))
  const m = useMutation({
    mutationFn: async () => {
      const body = { name: name.trim(), capabilities: [...sel] as Role['capabilities'] }
      return reauth(async () =>
        role
          ? unwrap(await client.PATCH('/admin/staff-roles/{role_id}', { params: { path: { role_id: role.id } }, body }))
          : unwrap(await client.POST('/admin/staff-roles', { body })),
      )
    },
    onSuccess: () => {
      toast.show({ message: role ? 'Role saved.' : 'Role created.' })
      void qc.invalidateQueries({ queryKey: ['admin', 'staff-roles'] })
      onClose()
    },
  })
  return (
    <Dialog
      open={open}
      onClose={onClose}
      wide
      title={role ? `Edit ${role.name}` : 'New role'}
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button variant="primary" disabled={m.isPending || !name.trim()} onClick={() => m.mutate()}>
            {m.isPending ? 'Saving' : 'Save role'}
          </Button>
        </>
      }
    >
      <div className="admin-dialog-grid">
        <TextField label="Role name" value={name} onChange={(e) => setName(e.target.value)} />
        <fieldset style={{ border: 0, padding: 0, margin: 0 }}>
          <legend className="label">Capabilities</legend>
          {caps.filter((c) => c.delegable).map((c) => (
            <div key={c.key} style={{ padding: 'var(--space-1) 0' }}>
              <Checkbox
                label={c.label}
                checked={sel.has(c.key)}
                onChange={(e) => {
                  const n = new Set(sel)
                  if (e.target.checked) n.add(c.key)
                  else n.delete(c.key)
                  setSel(n)
                }}
              />
            </div>
          ))}
        </fieldset>
        {m.isError && <FormError error={m.error} />}
      </div>
    </Dialog>
  )
}

function RolesTab({ roles, caps, editing, setEditing }: { roles: Role[]; caps: components['schemas']['CapabilityInfo'][]; editing: { role: Role | null } | null; setEditing: (e: { role: Role | null } | null) => void }) {
  const delegable = caps.filter((c) => c.delegable)
  const locked = caps.filter((c) => !c.delegable)
  const cols = roles.length
  return (
    <section className="panel" aria-labelledby="roles-h">
      <div className="panel__head">
        <h2 id="roles-h">Roles</h2>
        <Button size="sm" icon="plus" onClick={() => setEditing({ role: null })}>New role</Button>
      </div>
      <div className="panel__body panel__body--flush">
        {roles.length === 0 ? (
          <EmptyState icon="shield" title="No roles yet">Create a role to decide what staff can do.</EmptyState>
        ) : (
          <table className="table table--plain matrix" aria-label="What each staff role can do">
            <thead>
              <tr>
                <th>Capability</th>
                {roles.map((r) => (
                  <th key={r.id} style={{ width: 150 }}>
                    {r.built_in ? r.name : <button className="btn btn--sm btn--ghost" onClick={() => setEditing({ role: r })}>{r.name}</button>}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              <tr className="matrix__group"><td colSpan={cols + 1}>Can be given to staff roles</td></tr>
              {delegable.map((c) => (
                <tr key={c.key}>
                  <td className="cap">{c.label}<small>{c.key}</small></td>
                  {roles.map((r) => {
                    const yes = r.capabilities.includes(c.key)
                    return (
                      <td key={r.id}>
                        {yes ? <span className="yes"><Icon name="check" /></span> : <span className="no" aria-hidden="true">&ndash;</span>}
                        <span className="visually-hidden">{r.name}: {yes ? 'allowed' : 'not allowed'}</span>
                      </td>
                    )
                  })}
                </tr>
              ))}
              {locked.length > 0 && (
                <tr className="matrix__group">
                  <td colSpan={cols + 1}><Icon name="lock" /> Non-delegable<span className="meta">Only the portal admin holds these. They can't be turned on for a role.</span></td>
                </tr>
              )}
              {locked.map((c) => (
                <tr key={c.key} className="locked">
                  <td className="cap">{c.label}<small>{c.key}</small></td>
                  <td className="locked-cell" colSpan={cols}>
                    <span className="locked-tag"><Icon name="lock" />Portal admin only<span className="visually-hidden">: not available to any staff role</span></span>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </div>
      {editing && <RoleDialog key={editing.role?.id ?? 'new'} open role={editing.role} caps={caps} onClose={() => setEditing(null)} />}
    </section>
  )
}

// ---- Add staff -------------------------------------------------------------------------------

function AddStaffDialog({ roles, rolesLoaded, open, onClose, onCreateRole }: { roles: Role[]; rolesLoaded: boolean; open: boolean; onClose: () => void; onCreateRole: () => void }) {
  const qc = useQueryClient()
  const toast = useToast()
  const si = useSignInState()
  const [name, setName] = useState('')
  const [roleId, setRoleId] = useState('')
  const role = roleId || roles[0]?.id || ''
  const m = useMutation({
    mutationFn: async () => unwrap(await client.POST('/admin/users/staff', { body: { ...signInBody(si.value), display_name: name.trim(), staff_role_id: role } })),
    onSuccess: () => {
      toast.show({ message: createdMessage(si.value, name.trim()), duration: si.value.mode === 'invite' ? undefined : 0 })
      void qc.invalidateQueries({ queryKey: ['admin', 'users'] })
      si.patch({ email: '', username: '', password: '' })
      setName('')
      setRoleId('')
      onClose()
    },
  })
  return (
    <Dialog
      open={open}
      onClose={onClose}
      title="Add staff member"
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button variant="primary" disabled={m.isPending || !signInReady(si.value) || !name.trim() || !role} onClick={() => m.mutate()}>
            {m.isPending ? (si.value.mode === 'invite' ? 'Sending' : 'Creating') : si.value.mode === 'invite' ? 'Send invitation' : 'Create staff member'}
          </Button>
        </>
      }
    >
      <form className="admin-dialog-grid" onSubmit={(e) => { e.preventDefault(); if (!m.isPending && signInReady(si.value) && name && role) m.mutate() }}>
        <TextField label="Full name" value={name} onChange={(e) => setName(e.target.value)} autoComplete="off" />
        <SignInSetup state={si} emailLabel="Email address" errors={signInErrors(m.error)} invitationHelp="They get an email to set a password." />
        {rolesLoaded && roles.length === 0 ? (
          <Banner tone="warning" actions={<Button size="sm" onClick={onCreateRole}>Create a role</Button>}>
            A role decides what a staff member can do, and you need one before you can add staff. There are no roles yet.
          </Banner>
        ) : (
          <Select label="Role" value={role} onChange={(e) => setRoleId(e.target.value)}>
            {roles.map((r) => (
              <option key={r.id} value={r.id}>{r.name}</option>
            ))}
          </Select>
        )}
        {m.isError && <FormError error={m.error} />}
      </form>
    </Dialog>
  )
}

// ---- Page ------------------------------------------------------------------------------------

function PeopleContent() {
  const s = useSession()
  const staff = can(s, 'staff.manage')
  const clientsTab = can(s, 'users.manage') || can(s, 'clients.view')
  const tabIds = [staff && 'staff', clientsTab && 'clients', staff && 'roles'].filter(Boolean) as string[]
  const [tab, setTab] = useState(tabIds[0] ?? 'clients')
  const [adding, setAdding] = useState(false)
  const [editingRole, setEditingRole] = useState<{ role: Role | null } | null>(null)
  const rolesQ = useQuery({
    queryKey: ['admin', 'staff-roles'],
    enabled: staff,
    queryFn: async () => unwrap(await client.GET('/admin/staff-roles')).items,
  })
  const capsQ = useQuery({
    queryKey: ['admin', 'capabilities'],
    enabled: staff,
    queryFn: async () => unwrap(await client.GET('/admin/capabilities')).items,
  })
  const roles = useMemo(() => rolesQ.data ?? [], [rolesQ.data])
  const prefix = 'people'
  const tabs = [
    ...(staff ? [{ id: 'staff', label: 'Company staff' }] : []),
    ...(clientsTab ? [{ id: 'clients', label: 'Client users' }] : []),
    ...(staff ? [{ id: 'roles', label: 'Roles', count: rolesQ.data?.length }] : []),
  ]
  return (
    <main className="page" aria-label="People">
      <div className="page-title">
        <div>
          <h1>People</h1>
          <p>Company staff, client users and the roles that decide what staff can do.</p>
        </div>
        {staff && (
          <div className="page-title__actions">
            <Button variant="primary" icon="user-plus" onClick={() => setAdding(true)}>Add staff member</Button>
          </div>
        )}
      </div>
      <Tabs tabs={tabs} value={tab} onChange={setTab} label="People" idPrefix={prefix} variant="page" />
      {staff && (
        <TabPanel idPrefix={prefix} tabId="staff" value={tab}>
          <StaffTab roles={roles} />
        </TabPanel>
      )}
      {clientsTab && (
        <TabPanel idPrefix={prefix} tabId="clients" value={tab}>
          <ClientUsersTab canManage={can(s, 'users.manage')} canClients={can(s, 'clients.view')} />
        </TabPanel>
      )}
      {staff && (
        <TabPanel idPrefix={prefix} tabId="roles" value={tab}>
          {rolesQ.isPending || capsQ.isPending ? (
            <TableSkeleton />
          ) : rolesQ.isError || capsQ.isError ? (
            <LoadError error={rolesQ.error ?? capsQ.error} retry={() => { void rolesQ.refetch(); void capsQ.refetch() }} />
          ) : (
            <RolesTab roles={roles} caps={capsQ.data} editing={editingRole} setEditing={setEditingRole} />
          )}
        </TabPanel>
      )}
      {staff && (
        <AddStaffDialog
          roles={roles}
          rolesLoaded={rolesQ.isSuccess}
          open={adding}
          onClose={() => setAdding(false)}
          onCreateRole={() => {
            setAdding(false)
            setTab('roles')
            setEditingRole({ role: null })
          }}
        />
      )}
    </main>
  )
}

export function PeoplePage() {
  return (
    <AdminPage caps={['staff.manage', 'users.manage', 'clients.view']}>
      <PeopleContent />
    </AdminPage>
  )
}
