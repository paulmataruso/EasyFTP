// SPDX-License-Identifier: AGPL-3.0-only

import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useId, useState, type FormEvent } from 'react'
import { ApiError } from '../../api/client'
import { Banner, Button, Dialog, Skeleton, TextField } from '../../components/ui'
import { previewUrl, type Node } from '../files/format'
import { createSignatureRequest, signatureKeys, type CreateBody } from './api'
import { BoxOverlay } from './BoxOverlay'
import { createErrorMessage, fieldMessages } from './errors'
import { DEFAULT_BOX, type Box } from './field'
import { PdfPage, usePdf } from './PdfPages'

/** Pick a page, draw where the signature goes, then say who should sign. */
export function SignatureSetup({ node, onClose }: { node: Node; onClose: () => void }) {
  const { doc, error, retry } = usePdf(previewUrl(node.id, node.modified_at))
  const [page, setPage] = useState(1)
  const [placed, setPlaced] = useState<{ page: number; box: Box } | null>(null)
  const [asking, setAsking] = useState(false)
  const [sentTo, setSentTo] = useState<string | null>(null)

  if (sentTo) {
    return (
      <main className="sigsetup sigsetup--done" aria-label="Signature request">
        <Banner tone="success">
          Signing link emailed to <b>{sentTo}</b>. You can follow its progress under Signatures.
        </Banner>
        <Button variant="primary" onClick={onClose}>
          Back to the document
        </Button>
      </main>
    )
  }

  const count = doc?.pages.length ?? 0
  return (
    <main className="sigsetup" aria-label="Place the signature">
      <div className="sigsetup__bar" role="toolbar" aria-label="Signature box tools">
        <p className="sigsetup__hint">Drag on the page to draw a box where the signature goes.</p>
        {count > 1 && (
          <div className="sigsetup__pages">
            <Button size="sm" icon="chevron-left" disabled={page <= 1} onClick={() => setPage((p) => p - 1)}>
              Previous page
            </Button>
            <span aria-live="polite">
              Page {page} of {count}
            </span>
            <Button size="sm" disabled={page >= count} onClick={() => setPage((p) => p + 1)}>
              Next page
            </Button>
          </div>
        )}
        <Button size="sm" disabled={!doc} onClick={() => setPlaced({ page, box: DEFAULT_BOX })}>
          Add box
        </Button>
        <Button size="sm" disabled={!placed} onClick={() => setPlaced(null)}>
          Clear box
        </Button>
        <Button size="sm" variant="ghost" onClick={onClose}>
          Cancel
        </Button>
        <Button size="sm" variant="primary" disabled={!placed} onClick={() => setAsking(true)}>
          Continue
        </Button>
      </div>
      <div className="sigsetup__stage">
        {error ? (
          <Banner tone="danger" actions={<Button size="sm" onClick={retry}>Try again</Button>}>
            The document could not be opened for signing.
          </Banner>
        ) : !doc ? (
          <div aria-busy="true" aria-label="Loading document">
            <Skeleton height={320} width={480} />
          </div>
        ) : (
          <>
            {placed && placed.page !== page && (
              <Banner tone="info" actions={<Button size="sm" onClick={() => setPage(placed.page)}>Show it</Button>}>
                The signature box is on page {placed.page}. Drawing here moves it to this page.
              </Banner>
            )}
            <PdfPage key={page} doc={doc} page={page}>
              <BoxOverlay page={page} box={placed?.page === page ? placed.box : null} onChange={(box) => setPlaced(box ? { page, box } : null)} />
            </PdfPage>
          </>
        )}
      </div>
      {placed && (
        <SendDialog
          open={asking}
          node={node}
          field={{ page: placed.page, ...placed.box }}
          onClose={() => setAsking(false)}
          onSent={(email) => {
            setAsking(false)
            setSentTo(email)
          }}
        />
      )}
    </main>
  )
}

function SendDialog({ open, node, field, onClose, onSent }: { open: boolean; node: Node; field: CreateBody['field']; onClose: () => void; onSent: (email: string) => void }) {
  const qc = useQueryClient()
  const formId = useId()
  const messageId = useId()
  const [email, setEmail] = useState('')
  const [message, setMessage] = useState('')
  const [days, setDays] = useState('')
  const send = useMutation({
    mutationFn: (body: CreateBody) => createSignatureRequest(node.id, body),
    onSuccess: (r) => {
      void qc.invalidateQueries({ queryKey: signatureKeys.forNode(node.id) })
      onSent(r.recipient_email)
    },
  })

  function submit(e?: FormEvent) {
    e?.preventDefault()
    if (!email.trim() || send.isPending) return
    send.mutate({ recipient_email: email.trim(), field, message: message.trim() || undefined, expires_in_days: days ? Number(days) : undefined })
  }

  const errors = fieldMessages(send.error)
  const inline = errors.recipient_email || errors.message || errors.expires_in_days
  const retryable = send.error instanceof ApiError && send.error.code === 'scan_pending'
  return (
    <Dialog
      open={open}
      onClose={() => {
        send.reset()
        onClose()
      }}
      title="Send for signature"
      footer={
        <>
          <Button onClick={onClose}>Back</Button>
          <Button variant="primary" type="submit" form={formId} disabled={!email.trim() || send.isPending}>
            {send.isPending ? 'Sending' : 'Send for signature'}
          </Button>
        </>
      }
    >
      <form id={formId} onSubmit={submit} className="sigform" noValidate>
        {send.error && !inline && (
          <Banner tone="danger" actions={retryable ? <Button size="sm" onClick={() => submit()}>Try again</Button> : undefined}>
            {createErrorMessage(send.error)}
          </Banner>
        )}
        <TextField label="Signer's email address" type="email" autoComplete="off" value={email} error={errors.recipient_email} onChange={(e) => setEmail(e.target.value)} />
        <div className="field">
          <label htmlFor={messageId}>Message (optional)</label>
          <textarea id={messageId} className="textarea" maxLength={1000} value={message} aria-invalid={errors.message ? true : undefined} onChange={(e) => setMessage(e.target.value)} />
          {errors.message && <span className="error-text">{errors.message}</span>}
        </div>
        <TextField label="Link expires after, in days (optional)" type="number" min={1} max={90} placeholder="14" value={days} error={errors.expires_in_days} onChange={(e) => setDays(e.target.value)} />
      </form>
    </Dialog>
  )
}
