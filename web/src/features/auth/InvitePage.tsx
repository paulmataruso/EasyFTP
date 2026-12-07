// SPDX-License-Identifier: AGPL-3.0-only

import { useState, type FormEvent } from 'react'
import { useNavigate, useParams } from '@tanstack/react-router'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { ApiError, client, setCsrfToken, unwrap } from '../../api/client'
import { Banner, Button, PasswordField, Skeleton, TextField } from '../../components/ui'
import { sessionQuery } from '../../session'
import { AuthLayout, SupportLine } from './AuthLayout'
import { errorMessage } from './format'
import { PasswordChecklist, passwordAcceptable, usePasswordCheck } from './PasswordChecklist'

export function InvitationUnavailable() {
  return (
    <>
      <div>
        <h1>This invitation can't be used</h1>
        <p className="muted" style={{ marginTop: 4 }}>
          The link has expired or has already been used. Ask the person who invited you to send a new invitation.
        </p>
      </div>
      <p className="help auth__note">
        <SupportLine lead="Still stuck?" />
      </p>
    </>
  )
}

export function InvitePage() {
  const { token } = useParams({ strict: false }) as { token: string }
  const navigate = useNavigate()
  const qc = useQueryClient()
  const invite = useQuery({
    queryKey: ['invitation', token],
    queryFn: async () => unwrap(await client.GET('/auth/invitations/{token}', { params: { path: { token } } })),
    retry: false,
  })
  const [name, setName] = useState<string | null>(null)
  const [password, setPassword] = useState('')
  const [confirm, setConfirm] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [gone, setGone] = useState(false)
  const data = invite.data
  const result = usePasswordCheck(password, data?.username)
  const ok = passwordAcceptable(result, password, confirm)

  async function submit(e: FormEvent) {
    e.preventDefault()
    if (busy || !data || !ok) return
    const display = (name ?? data.display_name).trim()
    if (!display) {
      setError('Enter your full name.')
      return
    }
    setBusy(true)
    setError(null)
    try {
      const info = unwrap(await client.POST('/auth/invitations/{token}/accept', { params: { path: { token } }, body: { display_name: display, password } }))
      setCsrfToken(info.csrf_token)
      qc.setQueryData(sessionQuery.queryKey, info)
      await navigate({ to: '/' })
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) setGone(true)
      else setError(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }

  let body
  if (invite.isPending) {
    body = (
      <div className="form-stack" style={{ maxWidth: 'none' }} role="status" aria-label="Loading invitation">
        <Skeleton height={28} width="70%" />
        <Skeleton height={36} />
        <Skeleton height={36} />
        <Skeleton height={36} />
      </div>
    )
  } else if (gone || (invite.error instanceof ApiError && invite.error.status === 404)) {
    body = <InvitationUnavailable />
  } else if (invite.isError || !data) {
    body = (
      <Banner tone="danger" actions={<Button size="sm" onClick={() => void invite.refetch()}>Try again</Button>}>
        {errorMessage(invite.error, "Couldn't load this invitation.")}
      </Banner>
    )
  } else {
    const org = data.client?.name
    body = (
      <>
        <div>
          <h1>Create your account</h1>
          <p className="muted" style={{ marginTop: 4 }}>
            {data.invited_by ? `${data.invited_by.display_name} invited you` : "You've been invited"}
            {org ? ` to work with ${org} on ${data.company_name}'s file portal.` : ` to ${data.company_name}'s file portal.`}
          </p>
        </div>
        <form className="form-stack" style={{ maxWidth: 'none' }} onSubmit={submit} noValidate>
          {error && <Banner tone="danger">{error}</Banner>}
          <TextField label="Email" type="email" value={data.email} readOnly />
          <TextField label="Full name" autoComplete="name" value={name ?? data.display_name} onChange={(e) => setName(e.target.value)} />
          <PasswordField label="Password" autoComplete="new-password" value={password} onChange={(e) => setPassword(e.target.value)} />
          <PasswordField label="Confirm password" autoComplete="new-password" value={confirm} onChange={(e) => setConfirm(e.target.value)} />
          <PasswordChecklist password={password} confirm={confirm} result={result} />
          <Button variant="primary" size="lg" block type="submit" disabled={busy || !ok}>
            {busy ? 'Creating account…' : 'Create account'}
          </Button>
          <p className="help" style={{ margin: 0 }}>
            You'll use this password in the browser and in apps such as WinSCP or Windows File Explorer.
          </p>
        </form>
        {org && (
          <p className="help auth__note">
            Your access follows what {org} has shared with you. If an invitation looks wrong, ask {data.invited_by?.display_name ?? 'the person who invited you'} or contact support before continuing.
          </p>
        )}
      </>
    )
  }
  return <AuthLayout>{body}</AuthLayout>
}
