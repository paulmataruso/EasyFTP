// SPDX-License-Identifier: AGPL-3.0-only

import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { useState } from 'react'
import { client, unwrap } from '../../api/client'
import { Banner, Button, Dialog, PasswordField, Radio, Switch, TextField, useToast } from '../../components/ui'
import { can, useSession } from '../../session'
import { FormError, fieldErrors, useReauth } from './lib'

export const MIN_PASSWORD = 12

const ALPHABET = 'ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789'

/** A strong random password from an alphabet without look-alike characters (no 0/O, 1/l/I). */
export function generatePassword(length = 20): string {
  const limit = 256 - (256 % ALPHABET.length) // reject the biased tail
  const pick = () => {
    const buf = new Uint8Array(1)
    do crypto.getRandomValues(buf)
    while (buf[0] >= limit)
    return ALPHABET[buf[0] % ALPHABET.length]
  }
  for (;;) {
    const pw = Array.from({ length }, pick).join('')
    if (/[a-z]/.test(pw) && /[A-Z]/.test(pw) && /[2-9]/.test(pw)) return pw
  }
}

export type SignInMode = 'invite' | 'password'
export interface SignInState {
  mode: SignInMode
  email: string
  username: string
  password: string
  mustChange: boolean
}

/** Form state for "how will they sign in". Defaults to a password when the server cannot send email. */
export function useSignInState() {
  const s = useSession()
  const emailOff = s.features.email_configured === false
  const [v, setV] = useState<SignInState>({ mode: emailOff ? 'password' : 'invite', email: '', username: '', password: '', mustChange: true })
  const patch = (p: Partial<SignInState>) => setV((x) => ({ ...x, ...p }))
  return { value: v, patch, emailOff }
}

/** Whether the sign-in part of the form is complete enough to submit. */
export function signInReady(v: SignInState): boolean {
  if (v.mode === 'invite') return !!v.email.trim()
  return v.password.length >= MIN_PASSWORD && (!!v.email.trim() || !!v.username.trim())
}

/** The request fields: email omitted when empty, initial_password only in password mode. */
export function signInBody(v: SignInState) {
  const email = v.email.trim()
  const username = v.username.trim()
  if (v.mode === 'invite') return { email }
  return {
    ...(email ? { email } : {}),
    ...(username ? { username } : {}),
    initial_password: { password: v.password, must_change_password: v.mustChange },
  }
}

/** Server field errors for the sign-in inputs; `prefix` is e.g. `master.` or `new_master.`. */
export function signInErrors(error: unknown, prefix = '') {
  const fe = fieldErrors(error)
  return { email: fe[`${prefix}email`], username: fe[`${prefix}username`], password: fe[`${prefix}initial_password.password`] }
}

/** Toast text after a create. */
export function createdMessage(v: SignInState, name: string): string {
  if (v.mode === 'invite') return `Invitation sent to ${v.email.trim()}.`
  const who = v.username.trim() || v.email.trim()
  return `${name} is set up. Give them the username ${who} and the password in person or by phone, not by email or chat.`
}

function EmailSettingsNote() {
  const s = useSession()
  return (
    <span>
      Email is not set up, so invitations cannot be sent.
      {can(s, 'settings.manage') && (
        <>
          {' '}
          <Link to="/admin/settings/$section" params={{ section: 'email' }}>Set up email</Link>
        </>
      )}
    </span>
  )
}

/** Password input with Generate and Copy, and the "ask for a new password" switch. */
export function NewPasswordFields({
  password,
  mustChange,
  onPassword,
  onMustChange,
  error,
  label = 'Password',
}: {
  password: string
  mustChange: boolean
  onPassword: (v: string) => void
  onMustChange: (v: boolean) => void
  error?: string
  label?: string
}) {
  const toast = useToast()
  async function copy() {
    try {
      await navigator.clipboard.writeText(password)
      toast.show({ message: 'Password copied.' })
    } catch {
      toast.show({ message: 'Could not copy. Select the password and copy it yourself.', icon: 'triangle-alert' })
    }
  }
  return (
    <>
      <PasswordField
        label={label}
        autoComplete="new-password"
        value={password}
        onChange={(e) => onPassword(e.target.value)}
        error={error}
        help={`At least ${MIN_PASSWORD} characters.`}
      />
      <div style={{ display: 'flex', gap: 'var(--space-2)' }}>
        <Button size="sm" icon="refresh-cw" onClick={() => onPassword(generatePassword())}>Generate</Button>
        <Button size="sm" icon="copy" disabled={!password} onClick={() => void copy()}>Copy</Button>
      </div>
      <div>
        <Switch label="Ask for a new password at their first web sign-in" checked={mustChange} onChange={(e) => onMustChange(e.target.checked)} />
        <p className="help">SFTP, FTPS and WebDAV sign-in are not affected.</p>
      </div>
    </>
  )
}

/** "How will they sign in?": email, username, invitation or password. Used wherever an account is created. */
export function SignInSetup({
  state,
  emailLabel = 'Email',
  errors = {},
  invitationHelp,
}: {
  state: ReturnType<typeof useSignInState>
  emailLabel?: string
  errors?: { email?: string; username?: string; password?: string }
  invitationHelp?: string
}) {
  const { value: v, patch, emailOff } = state
  const pw = v.mode === 'password'
  return (
    <>
      <div role="radiogroup" aria-label="How will they sign in?" style={{ display: 'grid', gap: 'var(--space-2)' }}>
        <div className="label">How will they sign in?</div>
        <Radio name="signin-mode" label="Email them an invitation" checked={v.mode === 'invite'} disabled={emailOff} onChange={() => patch({ mode: 'invite' })} />
        {emailOff && <p className="help"><EmailSettingsNote /></p>}
        <Radio name="signin-mode" label="Set a password now" checked={pw} onChange={() => patch({ mode: 'password' })} />
        {!emailOff && !pw && invitationHelp && <p className="help">{invitationHelp}</p>}
      </div>
      <TextField
        label={pw ? `${emailLabel} (optional)` : emailLabel}
        type="email"
        autoComplete="off"
        value={v.email}
        onChange={(e) => patch({ email: e.target.value })}
        error={errors.email}
        required={!pw}
      />
      {pw && (
        <>
          <TextField
            label="Username"
            autoComplete="off"
            value={v.username}
            onChange={(e) => patch({ username: e.target.value })}
            error={errors.username}
            required={!v.email.trim()}
            help="What they type to sign in. Needed if there is no email address."
          />
          <NewPasswordFields password={v.password} mustChange={v.mustChange} onPassword={(x) => patch({ password: x })} onMustChange={(x) => patch({ mustChange: x })} error={errors.password} />
        </>
      )}
    </>
  )
}

/** Whether an admin can set this person's password from the web UI. */
export function canSetPassword(u: { id: string; kind: string; status: string }, currentUserId: string): boolean {
  return u.kind !== 'admin' && u.id !== currentUserId && (u.status === 'active' || u.status === 'invited')
}

export function SetPasswordDialog({ user, onClose }: { user: { id: string; display_name: string; status: string }; onClose: () => void }) {
  const qc = useQueryClient()
  const toast = useToast()
  const withReauth = useReauth()
  const [password, setPassword] = useState('')
  const [mustChange, setMustChange] = useState(true)
  const m = useMutation({
    mutationFn: async () =>
      withReauth(async () =>
        unwrap(
          await client.PUT('/admin/users/{user_id}/password', {
            params: { path: { user_id: user.id } },
            body: { password, must_change_password: mustChange },
          }),
        ),
      ),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['admin', 'users'] })
      void qc.invalidateQueries({ queryKey: ['admin', 'client'] })
      void qc.invalidateQueries({ queryKey: ['admin', 'clients'] })
      toast.show({ message: `Password set for ${user.display_name}. Give it to them securely, not by email or chat.` })
      onClose()
    },
  })
  const fe = fieldErrors(m.error)
  const pwError = Object.entries(fe).find(([k]) => k === 'password' || k.endsWith('.password'))?.[1]
  const ready = password.length >= MIN_PASSWORD
  return (
    <Dialog
      open
      onClose={onClose}
      title={`Set password for ${user.display_name}`}
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button variant="primary" disabled={!ready || m.isPending} onClick={() => m.mutate()}>
            {m.isPending ? 'Saving' : 'Set password'}
          </Button>
        </>
      }
    >
      <form className="admin-dialog-grid" onSubmit={(e) => { e.preventDefault(); if (ready && !m.isPending) m.mutate() }}>
        {user.status === 'invited' && (
          <Banner tone="info">{user.display_name} has not accepted their invitation yet. Setting a password activates the account, and the pending invitation stops working.</Banner>
        )}
        <NewPasswordFields password={password} mustChange={mustChange} onPassword={setPassword} onMustChange={setMustChange} error={pwError} />
        <FormError error={m.error && !pwError && Object.keys(fe).length === 0 ? m.error : null} />
      </form>
    </Dialog>
  )
}
