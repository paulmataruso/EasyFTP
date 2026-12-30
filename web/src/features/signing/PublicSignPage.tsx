// SPDX-License-Identifier: AGPL-3.0-only

import { useMutation, useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { useEffect, useRef, useState, type FormEvent, type ReactNode } from 'react'
import { ApiError } from '../../api/client'
import { useBranding } from '../../branding'
import { BrandLogo } from '../../components/BrandLogo'
import { Banner, Button, Checkbox, Dialog, EmptyState, Radio, Skeleton, TextField } from '../../components/ui'
import { formatDate, formatDateTime } from '../files/format'
import { declineSigning, fetchSigningRequest, signatureKeys, signDocument, signingDocumentUrl, type SignBody, type SigningRequest } from './api'
import { fieldMessages, signErrorMessage } from './errors'
import { boxStyle } from './field'
import { PdfPage, usePdf } from './PdfPages'
import { SignaturePad } from './SignaturePad'

function Frame({ company, logo, children }: { company?: string; logo?: string; children: ReactNode }) {
  const b = useBranding()
  const name = company || b.companyName
  return (
    <div className="public public--sign">
      <header className="public__head">{logo ? <img className="logo" src={logo} alt={name} /> : <BrandLogo alt={name} />}</header>
      <main className="public__main">{children}</main>
      <footer className="public__foot">
        <span>Sent by {name}</span>
        <Link to="/about">About and source code</Link>
      </footer>
    </div>
  )
}

function Notice({ icon, title, children, company, logo }: { icon: string; title: string; children: ReactNode; company?: string; logo?: string }) {
  return (
    <Frame company={company} logo={logo}>
      <section className="public__card panel">
        <div className="panel__body">
          <EmptyState icon={icon} title={title}>
            {children}
          </EmptyState>
        </div>
      </section>
    </Frame>
  )
}

const CLOSED: Record<string, { icon: string; title: string; text: string }> = {
  signature_signed: { icon: 'circle-check', title: 'This document has already been signed', text: 'There is nothing more to do. Ask the sender if you need a copy.' },
  signature_expired: { icon: 'clock', title: 'This signing link has expired', text: 'Ask the person who sent it to send a new one.' },
  signature_canceled: { icon: 'ban', title: 'This signature request was canceled', text: 'The sender withdrew it. Contact them if you were expecting to sign.' },
  signature_declined: { icon: 'ban', title: 'This signature request was declined', text: 'Ask the sender for a new link if you still want to sign.' },
  signature_unavailable: { icon: 'link-2-off', title: 'This document is no longer available', text: 'It can no longer be signed. Contact the sender.' },
}

/** The closed-link code of an error, when it is one. */
function closedCode(e: unknown): string | null {
  if (!(e instanceof ApiError)) return null
  if (e.status === 410) return e.code && CLOSED[e.code] ? e.code : 'signature_unavailable'
  return e.status === 404 ? 'not_found' : null
}

function Closed({ code, company, logo }: { code: string; company?: string; logo?: string }) {
  const c = CLOSED[code] ?? { icon: 'link-2-off', title: 'This signing link isn’t valid', text: 'Check that you opened the whole link from the email, or ask the sender for a new one.' }
  return (
    <Notice icon={c.icon} title={c.title} company={company} logo={logo}>
      {c.text}
    </Notice>
  )
}

type Outcome = { kind: 'signed'; at?: string } | { kind: 'declined' } | { kind: 'closed'; code: string }

export function PublicSignPage({ token }: { token: string }) {
  const [outcome, setOutcome] = useState<Outcome | null>(null)
  const q = useQuery({
    queryKey: signatureKeys.signing(token),
    queryFn: () => fetchSigningRequest(token),
    retry: false,
    // After signing, the link answers 410; never refetch behind the signer's back.
    staleTime: Infinity,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  })

  if (q.isPending)
    return (
      <Frame>
        <section className="public__card" aria-busy="true" aria-label="Loading document">
          <Skeleton height={28} width="60%" />
        </section>
      </Frame>
    )
  if (q.isError) {
    const code = closedCode(q.error)
    if (code) return <Closed code={code} />
    return (
      <Frame>
        <Banner tone={q.error instanceof ApiError && q.error.status === 429 ? 'warning' : 'danger'} actions={<Button size="sm" onClick={() => void q.refetch()}>Try again</Button>}>
          {q.error instanceof ApiError && q.error.status === 429 ? 'Too many requests. Wait a minute and try again.' : 'The link could not be opened.'}
        </Banner>
      </Frame>
    )
  }

  const s = q.data
  const brand = { company: s.company_name, logo: s.logo_url }
  if (outcome?.kind === 'closed') return <Closed code={outcome.code} {...brand} />
  if (outcome?.kind === 'signed')
    return (
      <Notice icon="circle-check" title="Thank you, your signature is in" {...brand}>
        You signed {s.document_title}
        {outcome.at ? ` on ${formatDateTime(outcome.at)}` : ''}. {s.sender_name} now has the signed copy. You can close this page.
      </Notice>
    )
  if (outcome?.kind === 'declined')
    return (
      <Notice icon="ban" title="You declined to sign" {...brand}>
        {s.sender_name} can see that you declined. You can close this page.
      </Notice>
    )
  return <Signing token={token} request={s} onOutcome={setOutcome} />
}

function Signing({ token, request: s, onOutcome }: { token: string; request: SigningRequest; onOutcome: (o: Outcome) => void }) {
  const pdf = usePdf(signingDocumentUrl(token))
  const spot = useRef<HTMLDivElement>(null)
  const [mode, setMode] = useState<SignBody['signature_kind']>('typed')
  const [name, setName] = useState('')
  const [drawing, setDrawing] = useState<string | null>(null)
  const [consent, setConsent] = useState(false)
  const [mustDraw, setMustDraw] = useState(false)
  const [declining, setDeclining] = useState(false)

  const sign = useMutation({
    mutationFn: (body: SignBody) => signDocument(token, body),
    onSuccess: (r) => onOutcome({ kind: 'signed', at: r.signed_at }),
    onError: (e) => {
      const code = closedCode(e)
      if (code) return onOutcome({ kind: 'closed', code })
      if (e instanceof ApiError && e.problem?.errors?.some((x) => x.code === 'unsupported_characters')) {
        setMustDraw(true)
        setMode('drawn')
      }
    },
  })

  const showSpot = () => spot.current?.scrollIntoView?.({ block: 'center' })
  const loaded = !!pdf.doc
  useEffect(() => {
    if (loaded) showSpot()
  }, [loaded])

  const docClosed = closedCode(pdf.error)
  if (docClosed) return <Closed code={docClosed} company={s.company_name} logo={s.logo_url} />

  const ready = !!name.trim() && consent && (mode === 'typed' || !!drawing) && !sign.isPending
  function submit(e: FormEvent) {
    e.preventDefault()
    if (!ready) return
    sign.mutate({ signer_name: name.trim(), signature_kind: mode, signature_image: mode === 'drawn' ? drawing! : undefined, consent: true })
  }
  const unsupported = fieldMessages(sign.error).signer_name && mustDraw

  return (
    <Frame company={s.company_name} logo={s.logo_url}>
      <section className="public__card sign" aria-labelledby="sign-title">
        <p className="muted" style={{ margin: 0 }}>
          {s.sender_name} asked you to sign a document
        </p>
        <h1 id="sign-title">{s.document_title}</h1>
        <p className="meta">
          For {s.signer_email} {'·'} Link expires {formatDate(s.expires_at)}
        </p>
        {s.message && <blockquote className="sign__message">{s.message}</blockquote>}

        {pdf.error ? (
          <Banner tone="danger" actions={<Button size="sm" onClick={pdf.retry}>Try again</Button>}>
            The document could not be shown.
          </Banner>
        ) : !pdf.doc ? (
          <div aria-busy="true" aria-label="Loading document">
            <Skeleton height={360} width="100%" />
          </div>
        ) : (
          <>
            <Button size="sm" icon="arrow-down" onClick={showSpot}>
              Go to the signature spot (page {s.field.page})
            </Button>
            <div className="sign__pages">
              {pdf.doc.pages.map((_, i) => (
                <PdfPage key={i} doc={pdf.doc!} page={i + 1}>
                  {s.field.page === i + 1 && (
                    <div ref={spot} className="sigbox sigbox--spot" style={boxStyle(s.field)} role="img" aria-label="Your signature goes here">
                      {mode === 'drawn' && drawing ? <img src={drawing} alt="" /> : mode === 'typed' && name.trim() ? <span className="sigtype">{name}</span> : <span>Sign here</span>}
                    </div>
                  )}
                </PdfPage>
              ))}
            </div>
          </>
        )}

        <form className="panel sign__panel" aria-labelledby="sign-panel-title" onSubmit={submit}>
          <div className="panel__body sigform">
            <h2 id="sign-panel-title">Your signature</h2>
            <TextField label="Your full name" autoComplete="name" maxLength={120} value={name} onChange={(e) => setName(e.target.value)} />
            <fieldset className="sign__modes">
              <legend>How do you want to sign?</legend>
              <Radio label="Type" name="signature-kind" checked={mode === 'typed'} onChange={() => setMode('typed')} />
              <Radio label="Draw" name="signature-kind" checked={mode === 'drawn'} onChange={() => setMode('drawn')} />
            </fieldset>
            {unsupported && <Banner tone="warning">This name can{'’'}t be typeset as a signature. Draw your signature instead, then sign again.</Banner>}
            {mode === 'typed' ? (
              <div className="sigtype-preview" role="group" aria-label="Signature preview">
                {name.trim() ? <span className="sigtype">{name}</span> : <span className="muted">Type your name to see your signature</span>}
              </div>
            ) : (
              <SignaturePad onChange={setDrawing} />
            )}
            <Checkbox label="I agree that this is my signature and that signing this way is legally binding." checked={consent} onChange={(e) => setConsent(e.target.checked)} />
            {sign.error && !unsupported && <Banner tone="danger">{signErrorMessage(sign.error)}</Banner>}
            <div className="sign__actions">
              <Button onClick={() => setDeclining(true)}>Decline to sign</Button>
              <Button variant="primary" type="submit" disabled={!ready || !pdf.doc}>
                {sign.isPending ? 'Signing' : 'Sign document'}
              </Button>
            </div>
          </div>
        </form>
      </section>
      <DeclineDialog token={token} open={declining} onClose={() => setDeclining(false)} onOutcome={onOutcome} />
    </Frame>
  )
}

function DeclineDialog({ token, open, onClose, onOutcome }: { token: string; open: boolean; onClose: () => void; onOutcome: (o: Outcome) => void }) {
  const [reason, setReason] = useState('')
  const decline = useMutation({
    mutationFn: () => declineSigning(token, reason.trim() || undefined),
    onSuccess: () => onOutcome({ kind: 'declined' }),
    onError: (e) => {
      const code = closedCode(e)
      if (code) onOutcome({ kind: 'closed', code })
    },
  })
  return (
    <Dialog
      open={open}
      onClose={onClose}
      title="Decline to sign?"
      footer={
        <>
          <Button onClick={onClose}>Go back</Button>
          <Button variant="danger" disabled={decline.isPending} onClick={() => decline.mutate()}>
            Decline
          </Button>
        </>
      }
    >
      <div className="sigform">
        {decline.error && <Banner tone="danger">{signErrorMessage(decline.error)}</Banner>}
        <p>The link stops working and the sender is told.</p>
        <div className="field">
          <label htmlFor="decline-reason">Reason (optional)</label>
          <textarea id="decline-reason" className="textarea" maxLength={500} value={reason} onChange={(e) => setReason(e.target.value)} />
        </div>
      </div>
    </Dialog>
  )
}
