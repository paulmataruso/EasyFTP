// SPDX-License-Identifier: AGPL-3.0-only

import { useEffect, useState } from 'react'
import { client, unwrap } from '../../api/client'
import type { components } from '../../api/schema'
import { Icon } from '../../components/Icon'

export type PasswordCheckResult = components['schemas']['PasswordCheckResult']

/** Live server-side evaluation (POST /auth/password/check), debounced. Null until the first answer for the current text. */
export function usePasswordCheck(password: string, username?: string): PasswordCheckResult | null {
  const [state, setState] = useState<{ password: string; result: PasswordCheckResult } | null>(null)
  useEffect(() => {
    if (!password) return
    let stale = false
    const timer = window.setTimeout(async () => {
      try {
        const result = unwrap(await client.POST('/auth/password/check', { body: { password, ...(username ? { username } : {}) } }))
        if (!stale) setState({ password, result })
      } catch {
        /* the checklist stays pending; the server re-checks on submit */
      }
    }, 250)
    return () => {
      stale = true
      window.clearTimeout(timer)
    }
  }, [password, username])
  return state && state.password === password ? state.result : null
}

export function passwordAcceptable(result: PasswordCheckResult | null, password: string, confirm?: string): boolean {
  return !!password && !!result?.acceptable && (confirm === undefined || password === confirm)
}

interface Item {
  id: string
  label: string
  met: boolean
}

export function PasswordChecklist({
  password,
  confirm,
  result,
}: {
  password: string
  /** Pass the confirmation text to include the "Passwords match" row. */
  confirm?: string
  result: PasswordCheckResult | null
}) {
  const items: Item[] = [
    { id: 'len', label: 'At least 12 characters', met: result ? result.meets_length : password.length >= 12 },
    { id: 'common', label: 'Not a commonly used password', met: !!result && result.not_common },
  ]
  if (result && result.not_username !== undefined) items.push({ id: 'user', label: 'Different from your username', met: result.not_username })
  if (confirm !== undefined) items.push({ id: 'match', label: 'Passwords match', met: password !== '' && password === confirm })
  return (
    <ul className="reqs" aria-label="Password requirements">
      {items.map((i) => (
        <li key={i.id} className={`reqs__item ${i.met ? 'is-met' : 'is-pend'}`}>
          <Icon name={i.met ? 'circle-check' : 'circle-alert'} />
          <span>
            {i.label}
            <span className="visually-hidden"> ({i.met ? 'Met' : 'Not met yet'})</span>
          </span>
        </li>
      ))}
    </ul>
  )
}
