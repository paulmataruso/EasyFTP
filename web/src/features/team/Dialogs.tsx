// SPDX-License-Identifier: AGPL-3.0-only

import { useState, type FormEvent } from 'react'
import { useNavigate } from '@tanstack/react-router'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { ApiError, client, unwrap } from '../../api/client'
import { Banner, Button, ConfirmDialog, Dialog, PasswordField, TextField } from '../../components/ui'
import { sessionQuery, useSession } from '../../session'
import { errorMessage } from '../auth/format'
import { useToast } from '../../components/ui'
import { AccessEditor } from './AccessEditor'
import { accessFromMember, accessToWrite, emptyAccess, type AccessValue, type TeamMember } from './access'
import { useRefreshTeam, useTeamProjects } from './api'

interface DialogProps {
  open: boolean
  onClose: () => void
}

function useAccessState(initial: AccessValue) {
  const [value, setValue] = useState<AccessValue>(initial)
  const invalid = value.mode === 'selected' && Object.keys(value.picks).length === 0
  return { value, setValue, invalid }
}

export function InviteDialog({ open, onClose }: DialogProps) {
  const s = useSession()
  const notify = useToast()
  const refresh = useRefreshTeam()
  const projects = useTeamProjects(open)
  const [email, setEmail] = useState('')
  const [name, setName] = useState('')
  const [errors, setErrors] = useState<{ email?: string; name?: string }>({})
  const access = useAccessState(emptyAccess)
  const invite = useMutation({
    mutationFn: async () =>
      unwrap(await client.POST('/team/members', { body: { email: email.trim(), display_name: name.trim(), access: accessToWrite(access.value) } })),
    onSuccess: async () => {
      notify.show({ message: `Invitation sent to ${email.trim()}.` })
      await refresh()
      onClose()
    },
  })

  function submit(e: FormEvent) {
    e.preventDefault()
    if (invite.isPending) return
    const next: typeof errors = {}
    if (!/^\S+@\S+\.\S+$/.test(email.trim())) next.email = 'Enter a valid email address.'
    if (!name.trim()) next.name = 'Enter their full name.'
    setErrors(next)
    if (next.email || next.name || access.invalid) return
    invite.mutate()
  }

  return (
    <Dialog
      open={open}
      onClose={onClose}
      title="Invite member"
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button variant="primary" type="submit" form="invite-form" disabled={invite.isPending || access.invalid}>
            {invite.isPending ? 'Sending…' : 'Send invitation'}
          </Button>
        </>
      }
    >
      <form id="invite-form" className="form-stack" style={{ maxWidth: 'none' }} onSubmit={submit} noValidate>
        {invite.isError && <Banner tone="danger">{errorMessage(invite.error, "Couldn't send the invitation.")}</Banner>}
        <TextField label="Email" type="email" autoComplete="off" value={email} onChange={(e) => setEmail(e.target.value)} error={errors.email} />
        <TextField label="Full name" autoComplete="off" value={name} onChange={(e) => setName(e.target.value)} error={errors.name} />
        <AccessEditor
          value={access.value}
          onChange={access.setValue}
          projects={projects.data}
          loading={projects.isPending}
          error={projects.isError ? "Couldn't load the projects." : null}
          clientName={s.user.client?.name ?? 'your organisation'}
        />
        {access.invalid && <p className="help">Choose at least one project.</p>}
        <p className="help" style={{ margin: 0 }}>
          Members can't be given more access than {s.user.client?.name ?? 'your organisation'} has on a project.
        </p>
      </form>
    </Dialog>
  )
}

export function AccessDialog({ open, onClose, member }: DialogProps & { member: TeamMember }) {
  const s = useSession()
  const notify = useToast()
  const refresh = useRefreshTeam()
  const projects = useTeamProjects(open)
  const access = useAccessState(accessFromMember(member))
  const save = useMutation({
    mutationFn: async () => unwrap(await client.PUT('/team/members/{user_id}/access', { params: { path: { user_id: member.id } }, body: accessToWrite(access.value) })),
    onSuccess: async () => {
      notify.show({ message: `Access updated for ${member.display_name}.` })
      await refresh()
      onClose()
    },
  })
  return (
    <Dialog
      open={open}
      onClose={onClose}
      title={`Project access for ${member.display_name}`}
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button variant="primary" disabled={save.isPending || access.invalid} onClick={() => !save.isPending && save.mutate()}>
            {save.isPending ? 'Saving…' : 'Save access'}
          </Button>
        </>
      }
    >
      <div className="form-stack" style={{ maxWidth: 'none' }}>
        {save.isError && <Banner tone="danger">{errorMessage(save.error, "Couldn't save access.")}</Banner>}
        <AccessEditor
          value={access.value}
          onChange={access.setValue}
          projects={projects.data}
          loading={projects.isPending}
          error={projects.isError ? "Couldn't load the projects." : null}
          clientName={s.user.client?.name ?? 'your organisation'}
        />
        {access.invalid && <p className="help">Choose at least one project.</p>}
      </div>
    </Dialog>
  )
}

export function SuspendDialog({ open, onClose, member }: DialogProps & { member: TeamMember }) {
  const notify = useToast()
  const refresh = useRefreshTeam()
  const suspend = useMutation({
    mutationFn: async () => unwrap(await client.POST('/team/members/{user_id}/suspend', { params: { path: { user_id: member.id } }, body: {} })),
    onSuccess: async () => {
      notify.show({ message: `${member.display_name} suspended.` })
      await refresh()
      onClose()
    },
  })
  return (
    <ConfirmDialog
      open={open}
      onClose={onClose}
      onConfirm={() => !suspend.isPending && suspend.mutate()}
      title={`Suspend ${member.display_name}?`}
      confirmLabel={suspend.isPending ? 'Suspending…' : 'Suspend'}
      destructive
    >
      <p>They are signed out now and can't sign in or connect an app until you reactivate them. Their files and shared links stay as they are.</p>
      {suspend.isError && <Banner tone="danger">{errorMessage(suspend.error, "Couldn't suspend this person.")}</Banner>}
    </ConfirmDialog>
  )
}

export function RemoveDialog({ open, onClose, member }: DialogProps & { member: TeamMember }) {
  const notify = useToast()
  const refresh = useRefreshTeam()
  const remove = useMutation({
    mutationFn: async () => unwrap(await client.DELETE('/team/members/{user_id}', { params: { path: { user_id: member.id } } })),
    onSuccess: async () => {
      notify.show({ message: `${member.display_name} removed from the team.` })
      await refresh()
      onClose()
    },
  })
  return (
    <ConfirmDialog
      open={open}
      onClose={onClose}
      onConfirm={() => !remove.isPending && remove.mutate()}
      title={`Remove ${member.display_name}?`}
      confirmLabel={remove.isPending ? 'Removing…' : 'Remove'}
      destructive
    >
      <p>They lose access to every project straight away. This can't be undone, but you can invite them again later.</p>
      {remove.isError && <Banner tone="danger">{errorMessage(remove.error, "Couldn't remove this person.")}</Banner>}
    </ConfirmDialog>
  )
}

export function TransferDialog({ open, onClose, member }: DialogProps & { member: TeamMember }) {
  const navigate = useNavigate()
  const qc = useQueryClient()
  const notify = useToast()
  const [password, setPassword] = useState('')
  const [passwordError, setPasswordError] = useState<string | undefined>()
  const transfer = useMutation({
    mutationFn: async () => unwrap(await client.POST('/team/transfer-master', { body: { target_user_id: member.id, password } })),
    onSuccess: async () => {
      notify.show({ message: `${member.display_name} is now the client master.` })
      onClose()
      await qc.invalidateQueries({ queryKey: sessionQuery.queryKey })
      await qc.invalidateQueries({ queryKey: ['team'] })
      await navigate({ to: '/' })
    },
    onError: (e) => {
      if (e instanceof ApiError && (e.status === 401 || e.status === 403)) setPasswordError("That password didn't work.")
    },
  })
  return (
    <ConfirmDialog
      open={open}
      onClose={onClose}
      onConfirm={() => {
        if (transfer.isPending) return
        if (!password) {
          setPasswordError('Enter your password to confirm.')
          return
        }
        setPasswordError(undefined)
        transfer.mutate()
      }}
      title={`Make ${member.display_name} the client master?`}
      confirmLabel={transfer.isPending ? 'Transferring…' : 'Transfer'}
      destructive
    >
      <div className="form-stack" style={{ maxWidth: 'none' }}>
        <p style={{ margin: 0 }}>
          {member.display_name} will be able to manage the team and its access. You become a regular member and lose these controls. Only they can give them back.
        </p>
        {transfer.isError && !passwordError && <Banner tone="danger">{errorMessage(transfer.error, "Couldn't transfer the role.")}</Banner>}
        <PasswordField label="Your password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} error={passwordError} />
      </div>
    </ConfirmDialog>
  )
}
