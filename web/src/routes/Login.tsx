// SPDX-License-Identifier: AGPL-3.0-only

import { BrandLogo } from '../components/BrandLogo'
import { useEffect, useId, useState, type FormEvent } from 'react'
import { Link, useNavigate } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import { getMeta, login } from '../api/endpoints'
import { ApiError } from '../api/client'
import { queryClient } from '../queryClient'
import { sessionQuery } from '../session'
import { useBranding } from '../branding'
import { Icon } from '../components/Icon'

export function loginErrorMessage(err: unknown): string {
  if (err instanceof ApiError) {
    if (err.status === 404 || err.status === 501) return "Sign-in isn't available yet."
    if (err.status === 401) return "That username or password didn't work."
    if (err.status === 429) return 'Too many attempts. Wait a few minutes before trying again.'
    return 'Something went wrong. Try again.'
  }
  return "Couldn't reach the server. Check your connection and try again."
}

export function LoginPage() {
  const brand = useBranding()
  const navigate = useNavigate()
  const ids = useId()
  const meta = useQuery({ queryKey: ['meta'], queryFn: getMeta, staleTime: 60_000, retry: false })
  const resetAvailable = meta.data?.password_reset_available !== false
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [show, setShow] = useState(false)
  const [errors, setErrors] = useState<{ username?: string; password?: string }>({})
  const [formError, setFormError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)

  async function onSubmit(e: FormEvent) {
    e.preventDefault()
    const next: typeof errors = {}
    if (!username.trim()) next.username = 'Enter your email or username.'
    if (!password) next.password = 'Enter your password.'
    setErrors(next)
    setFormError(null)
    if (next.username || next.password) return
    setBusy(true)
    try {
      const info = await login({ username: username.trim(), password })
      await navigate({ to: info.user?.must_change_password ? '/account/password-required' : '/' })
    } catch (err) {
      setFormError(loginErrorMessage(err))
    } finally {
      setBusy(false)
    }
  }

  // Someone who is already signed in has no use for the form. Ask the server (a cached session may be stale after sign-out), without blocking the page.
  useEffect(() => {
    let live = true
    queryClient
      .fetchQuery({ ...sessionQuery, staleTime: 0 })
      .then((info) => {
        if (live && info?.user) void navigate({ to: '/' })
      })
      .catch(() => {})
    return () => {
      live = false
    }
  }, [navigate])

  const uid = `${ids}-user`
  const pid = `${ids}-pw`

  return (
    <div className="auth">
      <div className="auth__panel">
        <main className="auth__form">
          <div className="auth__logo">
            <BrandLogo />
          </div>
          {brand.tagline && (
            <p className="muted" style={{ textAlign: 'center', marginTop: 'calc(-1 * var(--space-2))' }}>
              {brand.tagline}
            </p>
          )}
          <h1 className="visually-hidden">Sign in to {brand.companyName}</h1>
          <form className="form-stack" style={{ maxWidth: 'none' }} onSubmit={onSubmit} noValidate>
            {formError && (
              <div className="banner banner--danger" role="alert">
                <Icon name="triangle-alert" />
                <span>{formError}</span>
              </div>
            )}
            <div className="field">
              <label htmlFor={uid}>Email or username</label>
              <input
                className={`input${errors.username ? ' is-invalid' : ''}`}
                id={uid}
                type="text"
                autoComplete="username"
                autoCapitalize="none"
                spellCheck={false}
                value={username}
                onChange={(e) => setUsername(e.target.value)}
                aria-invalid={errors.username ? true : undefined}
                aria-describedby={errors.username ? `${uid}-err` : undefined}
              />
              {errors.username && (
                <span className="error-text" id={`${uid}-err`} role="alert">
                  {errors.username}
                </span>
              )}
            </div>
            <div className="field">
              <label htmlFor={pid}>Password</label>
              <div className="input-wrap">
                <input
                  className={`input${errors.password ? ' is-invalid' : ''}`}
                  id={pid}
                  type={show ? 'text' : 'password'}
                  autoComplete="current-password"
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                  aria-invalid={errors.password ? true : undefined}
                  aria-describedby={errors.password ? `${pid}-err` : undefined}
                />
                <button
                  className="icon-btn icon-btn--sm input-wrap__btn"
                  type="button"
                  aria-label={show ? 'Hide password' : 'Show password'}
                  aria-pressed={show}
                  onClick={() => setShow((s) => !s)}
                >
                  <Icon name={show ? 'eye-off' : 'eye'} />
                </button>
              </div>
              {errors.password && (
                <span className="error-text" id={`${pid}-err`} role="alert">
                  {errors.password}
                </span>
              )}
            </div>
            <div>
              {resetAvailable ? (
                <Link to="/forgot">Forgot password?</Link>
              ) : (
                <span className="muted">Forgot your password? Ask your administrator to reset it.</span>
              )}
            </div>
            <button className="btn btn--primary btn--lg btn--block" type="submit" disabled={busy}>
              Sign in
            </button>
          </form>
        </main>
        <footer className="auth__foot" aria-label="Support">
          <Link to="/about" style={{ marginLeft: 'auto' }}>
            About and source code
          </Link>
        </footer>
      </div>
    </div>
  )
}
