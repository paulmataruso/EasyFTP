// SPDX-License-Identifier: AGPL-3.0-only

import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useId, useState, type FormEvent } from 'react'
import { ApiError } from '../../api/client'
import { Banner, Button, Checkbox, CopyField, Dialog, FieldError, TextField } from '../../components/ui'
import { formatDate } from '../files/format'
import { createEncryptedShare, createErrorMessage, encryptedKeys, type EncryptedShareCreated } from './api'

const wholeIn = (v: string, min: number, max: number) => /^\d+$/.test(v) && Number(v) >= min && Number(v) <= max

/** "Email Encrypted": mounted while open, so the link and code are forgotten when it closes. */
export function EncryptedSendDialog({ node, onClose }: { node: { id: string; name: string }; onClose: () => void }) {
  const qc = useQueryClient()
  const formId = useId()
  const messageId = useId()
  const [email, setEmail] = useState('')
  const [message, setMessage] = useState('')
  const [days, setDays] = useState('7')
  const [opens, setOpens] = useState('5')
  const [emailCode, setEmailCode] = useState(false)

  const create = useMutation({
    mutationFn: () =>
      createEncryptedShare(node.id, {
        recipient_email: email.trim(),
        message: message.trim() || undefined,
        expires_in_days: Number(days),
        max_opens: Number(opens),
        email_code: emailCode,
      }),
    // The result holds the key and the code: do not keep it in the cache after the dialog is gone.
    gcTime: 0,
    // Not awaited: the link and code must show without waiting for the list to reload.
    onSettled: () => void qc.invalidateQueries({ queryKey: encryptedKeys.forNode(node.id) }),
  })

  const errors = create.error instanceof ApiError ? Object.fromEntries((create.error.problem?.errors ?? []).map((x) => [x.field, x.message])) : {}
  const daysOk = wholeIn(days, 1, 30)
  const opensOk = wholeIn(opens, 1, 100)
  const ready = !!email.trim() && daysOk && opensOk && !create.isPending
  const created = create.data
  // Closing while the request runs would lose the only copy of the link and code.
  const close = () => {
    if (!create.isPending) onClose()
  }

  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (ready) create.mutate()
  }

  return (
    <Dialog
      open
      onClose={close}
      dismissOnBackdrop={false}
      title={created ? 'Link and code' : 'Email Encrypted'}
      footer={
        created ? (
          <Button variant="primary" onClick={onClose}>
            Done
          </Button>
        ) : (
          <>
            <Button disabled={create.isPending} onClick={close}>
              Cancel
            </Button>
            <Button variant="primary" type="submit" form={formId} disabled={!ready}>
              {create.isPending ? 'Encrypting and sending' : 'Encrypt and send'}
            </Button>
          </>
        )
      }
    >
      {/* Web Crypto, which the recipient's page needs, exists only on HTTPS (and localhost). */}
      {window.isSecureContext === false && (
        <Banner tone="warning">
          This server is not using HTTPS. Encrypted send requires HTTPS: the recipient will not be able to open the file from this server, and the link and code
          cross the network unprotected. Ask an administrator to set up HTTPS.
        </Banner>
      )}
      {created ? (
        <Result created={created} />
      ) : (
        <form id={formId} className="encsend" onSubmit={submit} noValidate>
          <p className="muted encsend__note">
            An encrypted copy of <b>{node.name}</b> is made and a link to it is emailed. The recipient also needs a one-time code to open it.
          </p>
          <TextField label="Recipient email" type="email" autoComplete="off" value={email} error={errors.recipient_email} onChange={(e) => setEmail(e.target.value)} />
          <div className="field">
            <label htmlFor={messageId}>Message (not encrypted — sent in the email)</label>
            <textarea id={messageId} className="textarea" maxLength={1000} value={message} aria-invalid={errors.message ? true : undefined} onChange={(e) => setMessage(e.target.value)} />
            {errors.message && <FieldError>{errors.message}</FieldError>}
          </div>
          <div className="encsend__row">
            <TextField
              label="Expires after (days)"
              type="number"
              min={1}
              max={30}
              value={days}
              error={errors.expires_in_days ?? (daysOk ? undefined : 'Choose from 1 to 30 days')}
              onChange={(e) => setDays(e.target.value)}
            />
            <TextField
              label="Maximum opens"
              type="number"
              min={1}
              max={100}
              value={opens}
              error={errors.max_opens ?? (opensOk ? undefined : 'Choose from 1 to 100')}
              onChange={(e) => setOpens(e.target.value)}
            />
          </div>
          <Checkbox label="Also email the code" checked={emailCode} onChange={(e) => setEmailCode(e.target.checked)} />
          <Banner tone={emailCode ? 'warning' : 'info'}>
            {emailCode
              ? 'Emailing the code puts the link and the code in the same mailbox: anyone who can read it can open the file. Delivering the code yourself is safer.'
              : 'Deliver the code yourself, by phone or text message. Emailing it would put the link and the code in one mailbox.'}
          </Banner>
          {create.isError && <Banner tone="danger">{createErrorMessage(create.error)}</Banner>}
        </form>
      )}
    </Dialog>
  )
}

function Result({ created }: { created: EncryptedShareCreated }) {
  const to = created.share.recipient_email
  return (
    <div className="encsend">
      {created.email_sent ? (
        <Banner tone="success">The link was emailed to {to}.</Banner>
      ) : (
        <Banner tone="danger">The email could not be sent. Send {to} the link yourself, and the code separately.</Banner>
      )}
      <Banner tone="warning">The link and the code are both shown only once. Copy them before you close this window.</Banner>
      <div className="field">
        <label>Link</label>
        <CopyField value={created.link} label="link" />
      </div>
      <div className="field">
        <label>Code</label>
        <CopyField value={created.code} label="code" />
      </div>
      <p className="encsend__note">
        {created.code_emailed
          ? `The code was emailed to ${to} in a second message.`
          : `Send the code to ${to} separately, for example by phone or text message.`}
      </p>
      <p className="muted encsend__note">
        Works until {formatDate(created.share.expires_at)}, for up to {created.share.max_opens} {created.share.max_opens === 1 ? 'open' : 'opens'}.
      </p>
    </div>
  )
}
