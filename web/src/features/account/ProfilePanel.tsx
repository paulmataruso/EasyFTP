// SPDX-License-Identifier: AGPL-3.0-only

import { useState, type FormEvent } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { client, unwrap } from '../../api/client'
import { Banner, Button, TextField } from '../../components/ui'
import { sessionQuery, useSession, type SessionInfo } from '../../session'
import { errorMessage } from '../auth/format'
import { useToast } from '../../components/ui'

export function useUpdateProfile() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (body: { display_name?: string; preferences?: { theme: 'light' | 'dark' | 'system' } }) =>
      unwrap(await client.PATCH('/account/profile', { body })),
    onSuccess: (user) => {
      qc.setQueryData(sessionQuery.queryKey, (old: SessionInfo | undefined) => (old ? { ...old, user } : old))
    },
  })
}

export function ProfilePanel() {
  const s = useSession()
  const notify = useToast()
  const update = useUpdateProfile()
  const [name, setName] = useState<string | null>(null)
  const value = name ?? s.user.display_name
  const [nameError, setNameError] = useState<string | undefined>()

  function submit(e: FormEvent) {
    e.preventDefault()
    if (update.isPending) return
    if (!value.trim()) {
      setNameError('Enter your full name.')
      return
    }
    setNameError(undefined)
    update.mutate(
      { display_name: value.trim() },
      {
        onSuccess: () => {
          setName(null)
          notify.show({ message: 'Profile saved.' })
        },
      },
    )
  }

  const org = s.user.client?.name ?? 'Your company'
  return (
    <section className="panel" aria-labelledby="a1">
      <div className="panel__head">
        <h2 id="a1">Profile</h2>
      </div>
      <div className="panel__body">
        <form className="form-stack" onSubmit={submit} noValidate>
          {update.isError && <Banner tone="danger">{errorMessage(update.error, "Couldn't save your profile.")}</Banner>}
          <TextField label="Full name" autoComplete="name" value={value} onChange={(e) => setName(e.target.value)} error={nameError} />
          <TextField label="Email" value={s.user.email ?? ''} readOnly help="Ask your administrator to change your email." />
          {s.user.kind === 'client' && <TextField label="Organisation" value={org} readOnly />}
          <div>
            <Button variant="primary" type="submit" disabled={update.isPending || value.trim() === s.user.display_name}>
              {update.isPending ? 'Saving…' : 'Save changes'}
            </Button>
          </div>
        </form>
      </div>
    </section>
  )
}
