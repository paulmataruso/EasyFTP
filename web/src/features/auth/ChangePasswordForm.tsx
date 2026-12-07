// SPDX-License-Identifier: AGPL-3.0-only

import { useState, type FormEvent, type ReactNode } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { client, unwrap } from '../../api/client'
import { Banner, Button, PasswordField } from '../../components/ui'
import { sessionQuery } from '../../session'
import { errorMessage } from './format'
import { PasswordChecklist, passwordAcceptable, usePasswordCheck } from './PasswordChecklist'
import { useToast } from '../../components/ui'
import { ApiError } from '../../api/client'

/** Current password, new password, confirmation and the live checklist. Used by Profile and the forced-change page. */
export function ChangePasswordForm({
  username,
  notice,
  submitLabel = 'Change password',
  onChanged,
}: {
  username?: string
  notice?: ReactNode
  submitLabel?: string
  onChanged?: () => void | Promise<void>
}) {
  const qc = useQueryClient()
  const notify = useToast()
  const [current, setCurrent] = useState('')
  const [next, setNext] = useState('')
  const [confirm, setConfirm] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [currentError, setCurrentError] = useState<string | undefined>()
  const result = usePasswordCheck(next, username)
  const ok = passwordAcceptable(result, next, confirm)

  async function submit(e: FormEvent) {
    e.preventDefault()
    if (busy) return
    setError(null)
    setCurrentError(undefined)
    if (!current) {
      setCurrentError('Enter your current password.')
      return
    }
    if (!ok) return
    setBusy(true)
    try {
      unwrap(await client.POST('/auth/password/change', { body: { current_password: current, new_password: next } }))
      setCurrent('')
      setNext('')
      setConfirm('')
      notify.show({ message: 'Password changed.' })
      await qc.invalidateQueries({ queryKey: sessionQuery.queryKey })
      await onChanged?.()
    } catch (err) {
      if (err instanceof ApiError && (err.status === 401 || err.status === 403 || err.problem?.errors?.some((f) => f.field === 'current_password'))) setCurrentError("That isn't your current password.")
      else setError(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <form className="form-stack" onSubmit={submit} noValidate>
      {error && <Banner tone="danger">{error}</Banner>}
      <PasswordField label="Current password" autoComplete="current-password" value={current} onChange={(e) => setCurrent(e.target.value)} error={currentError} />
      <PasswordField label="New password" autoComplete="new-password" value={next} onChange={(e) => setNext(e.target.value)} />
      <PasswordField label="Confirm new password" autoComplete="new-password" value={confirm} onChange={(e) => setConfirm(e.target.value)} />
      <PasswordChecklist password={next} confirm={confirm} result={result} />
      {notice}
      <div>
        <Button variant="primary" type="submit" disabled={busy || !ok}>
          {busy ? 'Changing…' : submitLabel}
        </Button>
      </div>
    </form>
  )
}
