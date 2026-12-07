// SPDX-License-Identifier: AGPL-3.0-only

import { useRef, useState } from 'react'
import { useMutation } from '@tanstack/react-query'
import { client, unwrap } from '../../api/client'
import { Avatar, Badge, Banner, Button, DataTable, DropdownMenu, EmptyState, IconButton, Skeleton, type Column, type MenuEntry } from '../../components/ui'
import { NotFoundPage } from '../../routes/NotFound'
import { canTeam, useSession } from '../../session'
import { errorMessage, formatDateTime } from '../auth/format'
import { useToast } from '../../components/ui'
import { accessSummary, type TeamMember } from './access'
import { useMembers, useRefreshTeam } from './api'
import { useBranding } from '../../branding'
import { AccessDialog, InviteDialog, RemoveDialog, SuspendDialog, TransferDialog } from './Dialogs'

type DialogState = { kind: 'invite' | 'access' | 'suspend' | 'remove' | 'transfer'; member?: TeamMember; n: number; open: boolean }

export function StatusBadge({ m }: { m: TeamMember }) {
  if (m.status === 'invited') {
    return m.invitation?.expired ? (
      <Badge variant="warning" icon="mail">
        Invitation expired
      </Badge>
    ) : (
      <Badge variant="info" icon="mail">
        Invitation sent
      </Badge>
    )
  }
  if (m.status === 'active')
    return (
      <Badge variant="success" icon="circle-check">
        Active
      </Badge>
    )
  if (m.status === 'suspended')
    return (
      <Badge variant="danger" icon="ban">
        Suspended
      </Badge>
    )
  return <Badge>Deactivated</Badge>
}

export function TeamPage() {
  const s = useSession()
  if (s.user.kind !== 'client' || !(canTeam(s, 'team.manage') || canTeam(s, 'team.invite') || canTeam(s, 'team.access'))) return <NotFoundPage />
  return <Team />
}

function Team() {
  const s = useSession()
  const notify = useToast()
  const refresh = useRefreshTeam()
  const members = useMembers()
  const [dlg, setDlg] = useState<DialogState | null>(null)
  const counter = useRef(0)
  const brand = useBranding()
  const emailOff = s.features.email_configured === false
  // Without email an invitation cannot be delivered, and client masters cannot set passwords.
  const canInvite = canTeam(s, 'team.invite') && !emailOff
  const canManage = canTeam(s, 'team.manage')
  const canAccess = canTeam(s, 'team.access')
  const canTransfer = canTeam(s, 'team.transfer_master')

  const openDialog = (kind: DialogState['kind'], member?: TeamMember) => {
    counter.current += 1
    setDlg({ kind, member, n: counter.current, open: true })
  }
  const closeDialog = () => setDlg((d) => (d ? { ...d, open: false } : d))

  const direct = useMutation({
    mutationFn: async (a: { run: () => Promise<unknown>; message: string }) => {
      await a.run()
      return a.message
    },
    onSuccess: async (message) => {
      notify.show({ message })
      await refresh()
    },
    onError: (e) => notify.show({ message: errorMessage(e), icon: 'triangle-alert' }),
  })
  const path = (m: TeamMember) => ({ params: { path: { user_id: m.id } } })

  function menu(m: TeamMember): MenuEntry[] {
    if (m.id === s.user.id || m.client_role === 'master') return []
    const items: MenuEntry[] = []
    if (canAccess) items.push({ id: 'access', label: 'Edit project access', icon: 'folder-key', onSelect: () => openDialog('access', m) })
    if (canInvite && m.status === 'invited')
      items.push({
        id: 'resend',
        label: 'Resend invitation',
        icon: 'mail',
        onSelect: () => direct.mutate({ run: async () => unwrap(await client.POST('/team/members/{user_id}/invitation', path(m))), message: `Invitation resent to ${m.email ?? m.display_name}.` }),
      })
    if (canManage && m.status === 'active' && m.email && !emailOff)
      items.push({
        id: 'reset',
        label: 'Send password reset email',
        icon: 'key-round',
        ...(s.features.email_configured === false ? { disabled: true, hint: 'Email not set up' } : {}),
        onSelect: () => direct.mutate({ run: async () => unwrap(await client.POST('/team/members/{user_id}/password-reset', path(m))), message: `Password reset email sent to ${m.email ?? m.display_name}.` }),
      })
    if (canManage && m.status === 'suspended')
      items.push({
        id: 'reactivate',
        label: 'Reactivate',
        icon: 'circle-check',
        onSelect: () => direct.mutate({ run: async () => unwrap(await client.POST('/team/members/{user_id}/reactivate', path(m))), message: `${m.display_name} reactivated.` }),
      })
    if (canManage && m.status === 'active') items.push({ id: 'suspend', label: 'Suspend', icon: 'ban', onSelect: () => openDialog('suspend', m) })
    if (canTransfer && m.status === 'active') items.push({ id: 'transfer', label: 'Make client master', icon: 'crown', onSelect: () => openDialog('transfer', m) })
    if (canManage) {
      if (items.length > 0) items.push({ type: 'separator' })
      items.push({ id: 'remove', label: 'Remove from team', icon: 'user-minus', danger: true, onSelect: () => openDialog('remove', m) })
    }
    return items
  }

  const rows = members.data?.pages.flatMap((p) => p.items) ?? []
  const columns: Column<TeamMember>[] = [
    {
      id: 'person',
      header: 'Person',
      cell: (m) => (
        <span className="person">
          <Avatar name={m.display_name} neutral={m.status !== 'active'} />
          <span>
            <span className="person__name">{m.display_name}</span>
            <span className="person__sub">{m.email ?? m.username}</span>
          </span>
        </span>
      ),
    },
    { id: 'role', header: 'Role', width: '130px', cell: (m) => (m.client_role === 'master' ? <Badge variant="accent">Client master</Badge> : <Badge variant="outline">Member</Badge>) },
    { id: 'access', header: 'Project access', cell: (m) => accessSummary(m) },
    { id: 'last', header: 'Last active', width: '150px', cell: (m) => (m.last_login_at ? formatDateTime(m.last_login_at) : 'Never') },
    { id: 'status', header: 'Status', width: '170px', cell: (m) => <StatusBadge m={m} /> },
  ]

  const org = s.user.client?.name ?? 'your organisation'
  return (
    <div className="page">
      {emailOff && canTeam(s, 'team.invite') && (
        <Banner tone="info">Email isn&apos;t set up, so you can&apos;t invite people yourself. Ask {brand.companyName} to add them for you.</Banner>
      )}
      <div className="page-title">
        <div>
          <h1>Team</h1>
          <p>People at {org} who can use your projects</p>
        </div>
        {canInvite && (
          <div className="page-title__actions">
            <Button variant="primary" icon="user-plus" onClick={() => openDialog('invite')}>
              Invite member
            </Button>
          </div>
        )}
      </div>

      {members.isPending ? (
        <div className="stack" role="status" aria-label="Loading team">
          <Skeleton height={56} />
          <Skeleton height={56} />
          <Skeleton height={56} />
        </div>
      ) : members.isError ? (
        <Banner tone="danger" actions={<Button size="sm" onClick={() => void members.refetch()}>Try again</Button>}>
          {errorMessage(members.error, "Couldn't load your team.")}
        </Banner>
      ) : rows.length === 0 ? (
        <section className="panel">
          <div className="panel__body">
            <EmptyState
              icon="users"
              title="No team members yet"
              actions={canInvite ? <Button variant="primary" icon="user-plus" onClick={() => openDialog('invite')}>Invite member</Button> : undefined}
            >
              Invite colleagues so they can use your projects.
            </EmptyState>
          </div>
        </section>
      ) : (
        <section className="panel" aria-label="Team members">
          <DataTable
            label="Team members"
            plain
            selectable={false}
            columns={columns}
            rows={rows}
            getRowId={(m) => m.id}
            rowActions={(m) => {
              const items = menu(m)
              return items.length === 0 ? null : (
                <DropdownMenu
                  label={`Actions for ${m.display_name}`}
                  align="end"
                  items={items}
                  trigger={(p) => <IconButton {...p} icon="ellipsis" size="sm" aria-label={`More actions for ${m.display_name}`} />}
                />
              )
            }}
            footer={
              members.hasNextPage ? (
                <Button size="sm" disabled={members.isFetchingNextPage} onClick={() => void members.fetchNextPage()}>
                  {members.isFetchingNextPage ? 'Loading…' : 'Load more'}
                </Button>
              ) : undefined
            }
          />
        </section>
      )}

      {dlg?.kind === 'invite' && <InviteDialog key={dlg.n} open={dlg.open} onClose={closeDialog} />}
      {dlg?.kind === 'access' && dlg.member && <AccessDialog key={dlg.n} open={dlg.open} onClose={closeDialog} member={dlg.member} />}
      {dlg?.kind === 'suspend' && dlg.member && <SuspendDialog key={dlg.n} open={dlg.open} onClose={closeDialog} member={dlg.member} />}
      {dlg?.kind === 'remove' && dlg.member && <RemoveDialog key={dlg.n} open={dlg.open} onClose={closeDialog} member={dlg.member} />}
      {dlg?.kind === 'transfer' && dlg.member && <TransferDialog key={dlg.n} open={dlg.open} onClose={closeDialog} member={dlg.member} />}
    </div>
  )
}
