// SPDX-License-Identifier: AGPL-3.0-only

import { useState, type FormEvent } from 'react'
import { Link, useParams } from '@tanstack/react-router'
import { ApiError, client, unwrap } from '../../api/client'
import { Banner, Button, PasswordField } from '../../components/ui'
import { AuthLayout, SupportLine } from './AuthLayout'
import { errorMessage } from './format'
import { PasswordChecklist, passwordAcceptable, usePasswordCheck } from './PasswordChecklist'

export function ResetPage() {
  const { token } = useParams({ strict: false }) as { token: string }
  const [password, setPassword] = useState('')
  const [confirm, setConfirm] = useState('')
  const [busy, setBusy] = useState(false)
  const [done, setDone] = useState(false)
  const [invalid, setInvalid] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const result = usePasswordCheck(password)
  const ok = passwordAcceptable(result, password, confirm)

  async function submit(e: FormEvent) {
    e.preventDefault()
    if (busy || !ok) return
    setBusy(true)
    setError(null)
    try {
      unwrap(await client.POST('/auth/password/reset', { body: { token, new_password: password } }))
      setDone(true)
    } catch (err) {
      // 404 means the token is invalid, expired or used; 400 means the password was rejected.
      if (err instanceof ApiError && err.status === 404) setInvalid(true)
      else setError(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }

  let body
  if (done) {
    body = (
      <>
        <div>
          <h1>Password changed</h1>
          <p className="muted" style={{ marginTop: 4 }}>
            You can now sign in with your new password. Any other sessions were signed out.
          </p>
        </div>
        <Link className="btn btn--primary btn--lg btn--block" to="/login">
          Sign in
        </Link>
      </>
    )
  } else if (invalid) {
    body = (
      <>
        <div>
          <h1>This link can't be used</h1>
          <p className="muted" style={{ marginTop: 4 }}>
            The link has expired or has already been used.
          </p>
        </div>
        <Link className="btn btn--primary btn--block" to="/forgot">
          Send a new link
        </Link>
        <p className="help auth__note">
          <SupportLine lead="Still stuck?" />
        </p>
      </>
    )
  } else {
    body = (
      <>
        <div>
          <h1>Choose a new password</h1>
          <p className="muted" style={{ marginTop: 4 }}>
            You'll use it in the browser and in apps such as WinSCP or Windows File Explorer.
          </p>
        </div>
        <form className="form-stack" style={{ maxWidth: 'none' }} onSubmit={submit} noValidate>
          {error && <Banner tone="danger">{error}</Banner>}
          <PasswordField label="New password" autoComplete="new-password" value={password} onChange={(e) => setPassword(e.target.value)} />
          <PasswordField label="Confirm new password" autoComplete="new-password" value={confirm} onChange={(e) => setConfirm(e.target.value)} />
          <PasswordChecklist password={password} confirm={confirm} result={result} />
          <Button variant="primary" size="lg" block type="submit" disabled={busy || !ok}>
            {busy ? 'Saving…' : 'Set new password'}
          </Button>
        </form>
      </>
    )
  }
  return <AuthLayout>{body}</AuthLayout>
}
