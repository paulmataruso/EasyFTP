// SPDX-License-Identifier: AGPL-3.0-only

import { useQuery } from '@tanstack/react-query'
import { useRouterState } from '@tanstack/react-router'
import { useRef, useState, type FormEvent } from 'react'
import { ApiError } from '../../api/client'
import { PublicFrame, PublicNotice } from '../../components/PublicFrame'
import { Banner, Button, EmptyState, Skeleton, TextField } from '../../components/ui'
import { formatBytes, formatDateTime } from '../files/format'
import { encryptedKeys, fetchPublicShare, unlockShare, type PublicEncryptedShare } from './api'
import { decryptContainer, parseKey, safeFileName } from './decrypt'

const CLOSED: Record<string, { icon: string; title: string; text: string }> = {
  enc_expired: { icon: 'clock', title: 'This link has expired', text: 'Ask the person who sent it to send the file again.' },
  enc_revoked: { icon: 'ban', title: 'The sender revoked this link', text: 'The file is no longer offered. Contact the sender if you still need it.' },
  enc_used_up: { icon: 'ban', title: 'This link has been used up', text: 'The file has been opened the maximum number of times. Ask the sender to send it again.' },
  enc_unavailable: { icon: 'link-2-off', title: 'This file is no longer available', text: 'It can no longer be opened. Contact the sender.' },
  not_found: { icon: 'link-2-off', title: 'This link isn’t valid', text: 'Check that you opened the whole link from the email, or ask the sender for a new one.' },
}

function closedCode(e: unknown): string | null {
  if (!(e instanceof ApiError)) return null
  if (e.status === 410) return e.code && CLOSED[e.code] ? e.code : 'enc_unavailable'
  return e.status === 404 ? 'not_found' : null
}

function wait(seconds: number | undefined): string {
  if (!seconds) return 'a while'
  if (seconds < 90) return 'a minute'
  return `${Math.ceil(seconds / 60)} minutes`
}

function unlockErrorMessage(e: unknown): string {
  if (!(e instanceof ApiError)) return 'The download didn’t finish. Check your connection and try again. Trying again may use another open.'
  if (e.code === 'enc_wrong_code') {
    const left = e.problem?.metadata?.attempts_left
    return typeof left === 'number' ? `That code is not correct. ${left} ${left === 1 ? 'attempt' : 'attempts'} left.` : 'That code is not correct.'
  }
  if (e.code === 'validation_failed') return 'That is not a complete code. It has 8 letters and digits, like XXXX-XXXX.'
  if (e.code === 'enc_locked') return `Too many wrong codes. Wait ${wait(e.problem?.retry_after_seconds ?? 15 * 60)} and try again.`
  if (e.status === 429) return `Too many requests. Wait ${wait(e.problem?.retry_after_seconds)} and try again.`
  if (e.status === 503) return 'Temporarily unavailable. Try again in a moment.'
  return 'Something went wrong and the file was not downloaded. Try again.'
}

/** Hands a decrypted file to the browser's downloads. It is never shown or rendered in this page. */
function save(file: Blob, name: string) {
  const url = URL.createObjectURL(file)
  const a = document.createElement('a')
  a.href = url
  a.download = name
  document.body.appendChild(a)
  a.click()
  a.remove()
  setTimeout(() => URL.revokeObjectURL(url), 60_000)
}

type Phase =
  | { at: 'code'; error?: string }
  | { at: 'downloading' }
  | { at: 'decrypting'; done: number }
  | { at: 'failed' }
  | { at: 'done'; file: Blob; name: string }
  | { at: 'closed'; code: string }

export function PublicEncryptedPage({ id }: { id: string }) {
  // The fragment holds the key. It is read here and never sent, stored or logged.
  const hash = useRouterState({ select: (s) => s.location.hash })
  const hasKey = !!parseKey(hash)
  const [phase, setPhase] = useState<Phase>({ at: 'code' })
  const [code, setCode] = useState('')
  // Kept after a failed decryption, so that trying again does not spend another open.
  const downloaded = useRef<Blob | null>(null)
  const secure = !!window.isSecureContext && !!globalThis.crypto?.subtle
  // Without the key an open would be wasted, so nothing starts.
  const untouched = phase.at === 'code'
  const q = useQuery({
    queryKey: encryptedKeys.public(id),
    queryFn: () => fetchPublicShare(id),
    enabled: hasKey || !untouched,
    retry: false,
    staleTime: Infinity,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  })

  if (!hasKey && untouched)
    return (
      <PublicNotice icon="link-2-off" title="This link is incomplete">
        The part that unlocks the file is missing or cut off. Make sure you copied the whole link from the email, including everything after the # sign.
      </PublicNotice>
    )
  if (q.isPending)
    return (
      <PublicFrame>
        <section className="public__card" aria-busy="true" aria-label="Loading">
          <Skeleton height={28} width="60%" />
        </section>
      </PublicFrame>
    )
  if (q.isError) {
    const closed = closedCode(q.error)
    if (closed) return <PublicNotice {...CLOSED[closed]!}>{CLOSED[closed]!.text}</PublicNotice>
    const limited = q.error instanceof ApiError && q.error.status === 429
    return (
      <PublicFrame>
        <Banner tone={limited ? 'warning' : 'danger'} actions={<Button size="sm" onClick={() => void q.refetch()}>Try again</Button>}>
          {limited ? 'Too many requests. Wait a minute and try again.' : 'The link could not be opened.'}
        </Banner>
      </PublicFrame>
    )
  }

  const s = q.data
  const brand = { company: s.company_name, logo: s.logo_url }
  if (phase.at === 'closed')
    return (
      <PublicNotice {...CLOSED[phase.code]!} {...brand}>
        {CLOSED[phase.code]!.text}
      </PublicNotice>
    )

  async function decrypt() {
    const blob = downloaded.current
    const key = parseKey(hash)
    if (!blob || !key) return setPhase({ at: 'failed' })
    setPhase({ at: 'decrypting', done: 0 })
    try {
      const out = await decryptContainer(blob, key, (done) => setPhase({ at: 'decrypting', done }))
      const name = safeFileName(out.name)
      // Always a plain byte stream: the sender's type must not make the browser run or render it.
      const file = new Blob(out.parts, { type: 'application/octet-stream' })
      downloaded.current = null
      save(file, name)
      setPhase({ at: 'done', file, name })
    } catch {
      setPhase({ at: 'failed' })
    }
  }

  async function unlock(e: FormEvent) {
    e.preventDefault()
    if (!code.trim() || !secure || !parseKey(hash)) return
    setPhase({ at: 'downloading' })
    try {
      downloaded.current = await unlockShare(id, code.trim())
    } catch (err) {
      const closed = closedCode(err)
      return setPhase(closed ? { at: 'closed', code: closed } : { at: 'code', error: unlockErrorMessage(err) })
    }
    await decrypt()
  }

  return (
    <PublicFrame {...brand}>
      <section className="public__card panel">
        <div className="panel__body encopen">
          {phase.at === 'done' ? (
            <EmptyState
              icon="circle-check"
              title="Your file is decrypted"
              actions={
                <Button variant="primary" icon="download" onClick={() => save(phase.file, phase.name)}>
                  Save again
                </Button>
              }
            >
              <span className="encopen__name">{phase.name}</span> ({formatBytes(phase.file.size)}) was saved to your downloads. Only open it if you were
              expecting it.
            </EmptyState>
          ) : (
            <>
              <Details share={s} />
              {!secure ? (
                <Banner tone="danger">
                  This page was opened over an insecure connection, so your browser cannot decrypt the file. Opening it requires HTTPS: use a link that starts
                  with https://, or ask the sender for one.
                </Banner>
              ) : phase.at === 'failed' ? (
                <>
                  <Banner tone="danger">Couldn’t decrypt — wrong link/key or corrupted.</Banner>
                  <p className="help">
                    Check that the address bar holds the whole link from the email, then try again. The downloaded data is still here, so this does not use
                    another open.
                  </p>
                  <div>
                    <Button variant="primary" onClick={() => void decrypt()}>
                      Try decrypting again
                    </Button>
                  </div>
                </>
              ) : phase.at === 'code' ? (
                <form className="encopen__form" onSubmit={(e) => void unlock(e)}>
                  <TextField
                    label="Code"
                    help="8 letters and digits. The sender gives it to you separately."
                    placeholder="XXXX-XXXX"
                    autoComplete="one-time-code"
                    autoCapitalize="characters"
                    spellCheck={false}
                    maxLength={32}
                    value={code}
                    onChange={(e) => setCode(e.target.value)}
                  />
                  {phase.error && <Banner tone="danger">{phase.error}</Banner>}
                  <Button variant="primary" type="submit" disabled={!code.trim()}>
                    Open file
                  </Button>
                </form>
              ) : (
                <p role="status" aria-busy="true">
                  {phase.at === 'downloading' ? 'Downloading the encrypted file…' : `Decrypting in your browser… ${Math.round(phase.done * 100)}%`}
                </p>
              )}
            </>
          )}
        </div>
      </section>
    </PublicFrame>
  )
}

function Details({ share: s }: { share: PublicEncryptedShare }) {
  return (
    <>
      <h1>{s.sender_name} sent you an encrypted file</h1>
      {s.message && <blockquote className="encopen__message">{s.message}</blockquote>}
      <p className="muted">
        {formatBytes(s.size)} · Available until {formatDateTime(s.expires_at)} · {s.opens_left} {s.opens_left === 1 ? 'open' : 'opens'} left
      </p>
      <p className="muted">The file name is encrypted too. You will see it after the file is decrypted here, in your browser.</p>
    </>
  )
}
