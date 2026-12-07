// SPDX-License-Identifier: AGPL-3.0-only

import { useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { client, unwrap } from '../../api/client'
import { sessionQuery } from '../../session'
import { Button, Dialog, FieldError, PasswordField } from '../../components/ui'
import { messageOf } from '../sharing/format'

/** Step-up prompt for operations that answer 403 `reauth_required`. Calls onDone after the window opens. */
export function ReauthDialog({ open, onClose, onDone }: { open: boolean; onClose: () => void; onDone: () => void }) {
  const qc = useQueryClient()
  const [password, setPassword] = useState('')
  const m = useMutation({
    mutationFn: async () => unwrap(await client.POST('/auth/reauth', { body: { password } })),
    onSuccess: (info) => {
      qc.setQueryData(sessionQuery.queryKey, info)
      setPassword('')
      onDone()
    },
  })
  const close = () => {
    setPassword('')
    m.reset()
    onClose()
  }
  return (
    <Dialog
      open={open}
      onClose={close}
      title="Confirm it is you"
      footer={
        <>
          <Button onClick={close}>Cancel</Button>
          <Button variant="primary" disabled={!password || m.isPending} onClick={() => m.mutate()}>
            {m.isPending ? 'Checking' : 'Continue'}
          </Button>
        </>
      }
    >
      <p className="muted" style={{ margin: 0 }}>
        Enter your password to continue. This keeps sensitive actions safe on a shared screen.
      </p>
      <PasswordField
        label="Password"
        value={password}
        autoComplete="current-password"
        onChange={(e) => setPassword(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === 'Enter' && password && !m.isPending) m.mutate()
        }}
      />
      {m.isError && <FieldError>{messageOf(m.error)}</FieldError>}
    </Dialog>
  )
}
