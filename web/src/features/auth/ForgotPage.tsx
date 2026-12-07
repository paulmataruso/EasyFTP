// SPDX-License-Identifier: AGPL-3.0-only

import { useQuery } from '@tanstack/react-query'
import { useState, type FormEvent } from 'react'
import { Link } from '@tanstack/react-router'
import { client, unwrap } from '../../api/client'
import { getMeta } from '../../api/endpoints'
import { Banner, Button, TextField } from '../../components/ui'
import { AuthLayout } from './AuthLayout'
import { errorMessage } from './format'

export function ForgotPage() {
  const meta = useQuery({ queryKey: ['meta'], queryFn: getMeta, staleTime: 60_000, retry: false })
  const [identifier, setIdentifier] = useState('')
  const [busy, setBusy] = useState(false)
  const [sent, setSent] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [fieldError, setFieldError] = useState<string | undefined>()

  async function submit(e: FormEvent) {
    e.preventDefault()
    if (busy) return
    setError(null)
    if (!identifier.trim()) {
      setFieldError('Enter your email or username.')
      return
    }
    setFieldError(undefined)
    setBusy(true)
    try {
      unwrap(await client.POST('/auth/password/forgot', { body: { identifier: identifier.trim() } }))
      setSent(true)
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }

  if (meta.data?.password_reset_available === false) {
    return (
      <AuthLayout>
        <div>
          <h1>Reset your password</h1>
          <p className="muted" style={{ marginTop: 4 }}>
            Forgot your password? Ask your administrator to reset it.
          </p>
        </div>
        <Link className="btn btn--block" to="/login">
          Back to sign in
        </Link>
      </AuthLayout>
    )
  }

  return (
    <AuthLayout>
      <div>
        <h1>Reset your password</h1>
        <p className="muted" style={{ marginTop: 4 }}>
          Enter your email or username and we'll send a link to reset your password.
        </p>
      </div>
      {sent ? (
        <>
          <Banner tone="success">If an account matches, a reset link is on its way. The link works once and expires soon.</Banner>
          <Link className="btn btn--block" to="/login">
            Back to sign in
          </Link>
        </>
      ) : (
        <form className="form-stack" style={{ maxWidth: 'none' }} onSubmit={submit} noValidate>
          {error && <Banner tone="danger">{error}</Banner>}
          <TextField
            label="Email or username"
            autoComplete="username"
            autoCapitalize="none"
            spellCheck={false}
            value={identifier}
            onChange={(e) => setIdentifier(e.target.value)}
            error={fieldError}
          />
          <Button variant="primary" size="lg" block type="submit" disabled={busy}>
            {busy ? 'Sending…' : 'Send reset link'}
          </Button>
          <div>
            <Link to="/login">Back to sign in</Link>
          </div>
        </form>
      )}
    </AuthLayout>
  )
}
