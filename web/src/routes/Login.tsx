import { useId, useState, type FormEvent } from 'react'
import { Link, useNavigate } from '@tanstack/react-router'
import { login } from '../api/endpoints'
import { ApiError } from '../api/client'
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

  const uid = `${ids}-user`
  const pid = `${ids}-pw`
  const support = brand.supportLine

  return (
    <div className="auth">
      <div className="auth__panel">
        <main className="auth__form">
          <div className="auth__logo">
            <img className="logo" src={brand.logoUrl} alt={brand.companyName} />
          </div>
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
              <Link to="/forgot">Forgot password?</Link>
            </div>
            <button className="btn btn--primary btn--lg btn--block" type="submit" disabled={busy}>
              Sign in
            </button>
          </form>
        </main>
        <footer className="auth__foot" aria-label="Support">
          <span>
            {support ? (
              <>
                {support.text}
                {support.email && (
                  <>
                    {' '}
                    <a href={`mailto:${support.email}`}>{support.email}</a>
                  </>
                )}
                {support.phone && <> · {support.phone}</>}
              </>
            ) : (
              <>Need help? Contact your administrator.</>
            )}
          </span>
          <Link to="/about" style={{ marginLeft: 'auto' }}>
            About and source code
          </Link>
        </footer>
      </div>
    </div>
  )
}
