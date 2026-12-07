// SPDX-License-Identifier: AGPL-3.0-only

import { BrandLogo } from '../../components/BrandLogo'
import { useEffect, useRef, useState, type FormEvent } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { ApiError, client, unwrap } from '../../api/client'
import type { components } from '../../api/schema'
import { useBranding } from '../../branding'
import { Icon } from '../../components/Icon'
import { Banner, Button, EmptyState, FieldError, PasswordField, Progress, Skeleton, TextField } from '../../components/ui'
import { formatBytes, formatDate } from './format'
import { startShareUpload, type ShareUploadHandle } from './shareUpload'

type PublicShare = components['schemas']['PublicShare']
type PublicNode = components['schemas']['PublicNode']

const apiUrl = (token: string, rest: string) => `/api/v1/public/shares/${encodeURIComponent(token)}${rest}`

function Frame({ company, children }: { company?: string; children: React.ReactNode }) {
  const b = useBranding()
  const name = company || b.companyName
  return (
    <div className="public">
      <header className="public__head">
        <BrandLogo alt={name} />
      </header>
      <main className="public__main">{children}</main>
      <footer className="public__foot">
        <span>Shared by {name}</span>
        <Link to="/about">About and source code</Link>
      </footer>
    </div>
  )
}

/** Expired, revoked and unknown links all look the same on purpose. */
export function ShareUnavailable() {
  return (
    <Frame>
      <section className="public__card panel">
        <div className="panel__body">
          <EmptyState icon="link-2-off" title="This link is no longer available">
            It may have expired or been turned off. Ask the person who sent it to share it again.
          </EmptyState>
        </div>
      </section>
    </Frame>
  )
}

export function PublicSharePage({ token }: { token: string }) {
  const qc = useQueryClient()
  const share = useQuery({
    queryKey: ['public-share', token],
    queryFn: async () => unwrap(await client.GET('/public/shares/{token}', { params: { path: { token } } })),
    retry: false,
  })

  if (share.isPending) {
    return (
      <Frame>
        <section className="public__card" aria-busy="true" aria-label="Loading link">
          <Skeleton height={28} width="60%" />
        </section>
      </Frame>
    )
  }
  if (share.isError) {
    const e = share.error
    if (e instanceof ApiError && e.status === 429) {
      return (
        <Frame>
          <Banner tone="warning">Too many requests. Wait a minute and try again.</Banner>
        </Frame>
      )
    }
    if (e instanceof ApiError && e.status !== 404) {
      return (
        <Frame>
          <Banner tone="danger" actions={<Button size="sm" onClick={() => void share.refetch()}>Try again</Button>}>
            The link could not be opened.
          </Banner>
        </Frame>
      )
    }
    return <ShareUnavailable />
  }

  const s = share.data
  const onUnlocked = (next: PublicShare) => qc.setQueryData(['public-share', token], next)
  const needsGate = (s.requires_password || s.requires_email_otp) && !s.unlocked

  return (
    <Frame company={s.company_name}>
      <section className="public__card" aria-labelledby="share-title">
        {needsGate ? (
          <Gate token={token} share={s} onUnlocked={onUnlocked} />
        ) : s.kind === 'upload_request' ? (
          <UploadRequest token={token} share={s} />
        ) : (
          <Download token={token} share={s} />
        )}
      </section>
    </Frame>
  )
}

function Header({ share, children }: { share: PublicShare; children?: React.ReactNode }) {
  const isDir = share.node_kind === 'dir'
  const what = share.kind === 'upload_request' ? 'asked you for files' : isDir ? 'shared a folder with you' : 'shared a file with you'
  return (
    <>
      <p className="muted" style={{ margin: 0 }}>
        {share.shared_by ? `${share.shared_by} ${what}` : `Someone ${what}`}
      </p>
      <div className="public__title">
        <span className="public__icon">
          <Icon name={isDir ? 'folder' : 'file'} size="lg" className={isDir ? 'icon--xl icon--folder' : 'icon--xl'} />
        </span>
        <div>
          <h1 id="share-title">{share.name}</h1>
          <p className="meta" style={{ marginTop: 4 }}>
            {share.file_count != null && (
              <>
                <span className="num">{share.file_count}</span> {share.file_count === 1 ? 'file' : 'files'} ·{' '}
              </>
            )}
            {share.total_bytes != null && <>{formatBytes(share.total_bytes)} · </>}
            {share.expires_at ? `Link expires ${formatDate(share.expires_at)}` : 'Link does not expire'}
          </p>
        </div>
        {children}
      </div>
    </>
  )
}

function Gate({ token, share, onUnlocked }: { token: string; share: PublicShare; onUnlocked: (s: PublicShare) => void }) {
  const [passwordDone, setPasswordDone] = useState(false)
  const needPassword = share.requires_password && !passwordDone
  return (
    <section className="gate" aria-labelledby="share-title">
      <h1 id="share-title" style={{ fontSize: 'var(--text-lg)' }}>
        {needPassword ? 'Password-protected link' : 'Check your email'}
      </h1>
      {share.locked_out ? (
        <Banner tone="warning">Too many wrong passwords. Try again later.</Banner>
      ) : needPassword ? (
        <PasswordGate
          token={token}
          shared_by={share.shared_by}
          onDone={(s) => {
            setPasswordDone(true)
            onUnlocked(s)
          }}
        />
      ) : (
        <OtpGate token={token} onDone={onUnlocked} />
      )}
    </section>
  )
}

function useGateError(e: unknown, wrong: string): string | null {
  if (!e) return null
  if (e instanceof ApiError && e.status === 429) return 'Too many attempts. Try again later.'
  return wrong
}

function PasswordGate({ token, shared_by, onDone }: { token: string; shared_by?: string; onDone: (s: PublicShare) => void }) {
  const [password, setPassword] = useState('')
  const m = useMutation({
    mutationFn: async () => unwrap(await client.POST('/public/shares/{token}/unlock', { params: { path: { token } }, body: { password } })),
    onSuccess: onDone,
  })
  const err = useGateError(m.error, `That password didn't work. Check it with ${shared_by ?? 'the sender'} and try again.`)
  function submit(e: FormEvent) {
    e.preventDefault()
    if (password && !m.isPending) m.mutate()
  }
  return (
    <>
      <p className="muted" style={{ margin: 0 }}>
        This link is protected. Enter the password {shared_by ? `${shared_by} gave you` : 'you were given'}.
      </p>
      <form className="gate__form" onSubmit={submit}>
        <div style={{ flex: 1 }}>
          <PasswordField label="Password" value={password} error={err} autoComplete="off" onChange={(e) => setPassword(e.target.value)} />
        </div>
        <Button variant="primary" type="submit" disabled={!password || m.isPending}>
          {m.isPending ? 'Checking' : 'Continue'}
        </Button>
      </form>
    </>
  )
}

function OtpGate({ token, onDone }: { token: string; onDone: (s: PublicShare) => void }) {
  const [email, setEmail] = useState('')
  const [code, setCode] = useState('')
  const send = useMutation({
    mutationFn: async () => unwrap(await client.POST('/public/shares/{token}/otp', { params: { path: { token } }, body: { email } })),
  })
  const verify = useMutation({
    mutationFn: async () => unwrap(await client.POST('/public/shares/{token}/otp/verify', { params: { path: { token } }, body: { email, code } })),
    onSuccess: onDone,
  })
  const sent = send.isSuccess
  const verifyErr = useGateError(verify.error, "That code didn't work. Check it and try again, or ask for a new one.")
  return sent ? (
    <form
      className="gate__form"
      onSubmit={(e) => {
        e.preventDefault()
        if (code && !verify.isPending) verify.mutate()
      }}
    >
      <div style={{ flex: 1 }}>
        <TextField
          label="Code from your email"
          help={`If ${email} can open this link, a code is on its way.`}
          value={code}
          error={verifyErr}
          inputMode="numeric"
          autoComplete="one-time-code"
          onChange={(e) => setCode(e.target.value)}
        />
      </div>
      <Button variant="primary" type="submit" disabled={!code || verify.isPending}>
        {verify.isPending ? 'Checking' : 'Continue'}
      </Button>
    </form>
  ) : (
    <form
      className="gate__form"
      onSubmit={(e) => {
        e.preventDefault()
        if (email && !send.isPending) send.mutate()
      }}
    >
      <div style={{ flex: 1 }}>
        <TextField
          label="Your email address"
          type="email"
          help="We email you a one-time code to open this link."
          value={email}
          error={send.isError ? 'The code could not be sent. Check the address and try again.' : null}
          autoComplete="email"
          onChange={(e) => setEmail(e.target.value)}
        />
      </div>
      <Button variant="primary" type="submit" disabled={!email || send.isPending}>
        {send.isPending ? 'Sending' : 'Send code'}
      </Button>
    </form>
  )
}

function Download({ token, share }: { token: string; share: PublicShare }) {
  const [parent, setParent] = useState<string | undefined>(undefined)
  const [zipError, setZipError] = useState<string | null>(null)
  const [zipBusy, setZipBusy] = useState(false)
  const list = useQuery({
    queryKey: ['public-share-nodes', token, parent ?? 'root'],
    queryFn: async () =>
      unwrap(await client.GET('/public/shares/{token}/nodes', { params: { path: { token }, query: { parent_id: parent, limit: 200 } } })),
    retry: false,
  })

  async function downloadZip() {
    setZipBusy(true)
    setZipError(null)
    try {
      // TODO: a streamed save (File System Access API) would avoid holding large zips in memory.
      const res = await fetch(apiUrl(token, '/downloads'), {
        method: 'POST',
        credentials: 'include',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({}),
      })
      if (!res.ok) throw new Error('zip failed')
      const blob = await res.blob()
      const a = document.createElement('a')
      a.href = URL.createObjectURL(blob)
      a.download = `${share.name}.zip`
      a.click()
      URL.revokeObjectURL(a.href)
    } catch {
      setZipError('The download could not be started. Try again.')
    } finally {
      setZipBusy(false)
    }
  }

  const isDir = share.node_kind === 'dir'
  return (
    <>
      <Header share={share}>
        {isDir && (
          <Button variant="primary" style={{ marginLeft: 'auto' }} icon="download" disabled={zipBusy} onClick={() => void downloadZip()}>
            {zipBusy ? 'Preparing' : 'Download all (.zip)'}
          </Button>
        )}
      </Header>
      {zipError && <FieldError>{zipError}</FieldError>}
      <div className="panel" style={{ marginTop: 'var(--space-5)' }}>
        {list.isPending ? (
          <div className="panel__body" aria-busy="true">
            <Skeleton height={20} />
          </div>
        ) : list.isError ? (
          <div className="panel__body">
            <Banner tone="danger" actions={<Button size="sm" onClick={() => void list.refetch()}>Try again</Button>}>
              The files could not be loaded.
            </Banner>
          </div>
        ) : (
          <div className="table-wrap" style={{ padding: 0 }}>
            {list.data.breadcrumbs.length > 1 && (
              <nav aria-label="Folder path" style={{ padding: 'var(--space-2) var(--space-3)' }}>
                {list.data.breadcrumbs.map((c, i, all) => (
                  <span key={c.id}>
                    {i > 0 && ' / '}
                    {i < all.length - 1 ? (
                      <button type="button" className="link" onClick={() => setParent(i === 0 ? undefined : c.id)}>
                        {c.name}
                      </button>
                    ) : (
                      <span aria-current="page">{c.name}</span>
                    )}
                  </span>
                ))}
              </nav>
            )}
            {list.data.items.length === 0 ? (
              <EmptyState icon="folder" title="This folder is empty">
                There is nothing to download here yet.
              </EmptyState>
            ) : (
              <table className="table" aria-label={`Files in ${share.name}`}>
                <thead>
                  <tr>
                    <th>Name</th>
                    <th className="num" style={{ width: 100, textAlign: 'right' }}>
                      Size
                    </th>
                    <th style={{ width: 130 }}>Modified</th>
                    <th className="col-actions" style={{ width: 130 }}>
                      <span className="visually-hidden">Download</span>
                    </th>
                  </tr>
                </thead>
                <tbody>
                  {list.data.items.map((n) => (
                    <NodeRow key={n.id} node={n} token={token} onOpen={() => setParent(n.id)} />
                  ))}
                </tbody>
              </table>
            )}
          </div>
        )}
      </div>
    </>
  )
}

function NodeRow({ node, token, onOpen }: { node: PublicNode; token: string; onOpen: () => void }) {
  const dir = node.kind === 'dir'
  return (
    <tr>
      <td>
        <span className="cell-name">
          <Icon name={dir ? 'folder' : 'file'} className={dir ? 'icon--folder' : undefined} />
          {dir ? (
            <button type="button" className="link name" onClick={onOpen}>
              {node.name}
            </button>
          ) : (
            <span className="name">{node.name}</span>
          )}
        </span>
      </td>
      <td className="num" style={{ textAlign: 'right' }}>
        {dir ? '' : formatBytes(node.size_bytes)}
      </td>
      <td>{formatDate(node.modified_at)}</td>
      <td className="col-actions">
        {dir ? null : node.download_blocked_reason ? (
          <span className="muted">Not available yet</span>
        ) : (
          <a className="btn btn--sm" href={apiUrl(token, `/files/${node.id}/content`)} download aria-label={`Download ${node.name}`}>
            <Icon name="download" />
            Download
          </a>
        )}
      </td>
    </tr>
  )
}

interface UploadItem {
  id: number
  name: string
  size: number
  progress: number
  state: 'uploading' | 'done' | 'failed'
  message?: string
}

function UploadRequest({ token, share }: { token: string; share: PublicShare }) {
  const [name, setName] = useState('')
  const [email, setEmail] = useState('')
  const [items, setItems] = useState<UploadItem[]>([])
  const handles = useRef(new Map<number, ShareUploadHandle>())
  const nextId = useRef(1)
  const input = useRef<HTMLInputElement>(null)
  const max = share.max_upload_bytes ?? null

  useEffect(() => {
    const map = handles.current
    return () => map.forEach((h) => h.abort())
  }, [])

  function patch(id: number, p: Partial<UploadItem>) {
    setItems((list) => list.map((i) => (i.id === id ? { ...i, ...p } : i)))
  }

  function add(files: FileList | null) {
    if (!files) return
    for (const file of Array.from(files)) {
      const id = nextId.current++
      if (max != null && file.size > max) {
        setItems((l) => [...l, { id, name: file.name, size: file.size, progress: 0, state: 'failed', message: `Larger than the ${formatBytes(max)} this link allows.` }])
        continue
      }
      setItems((l) => [...l, { id, name: file.name, size: file.size, progress: 0, state: 'uploading' }])
      handles.current.set(
        id,
        startShareUpload({
          file,
          token,
          uploaderName: name.trim() || undefined,
          uploaderEmail: email.trim() || undefined,
          onProgress: (sent, total) => patch(id, { progress: total ? Math.round((sent / total) * 100) : 0 }),
          onSuccess: () => {
            handles.current.delete(id)
            patch(id, { progress: 100, state: 'done' })
          },
          onError: (message) => {
            handles.current.delete(id)
            patch(id, { state: 'failed', message })
          },
        }),
      )
    }
    if (input.current) input.current.value = ''
  }

  return (
    <>
      <Header share={share} />
      <div className="panel" style={{ marginTop: 'var(--space-5)' }}>
        <div className="panel__body" style={{ display: 'flex', flexDirection: 'column', gap: 'var(--space-4)' }}>
          <div className="two" style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 'var(--space-4)' }}>
            <TextField label="Your name (optional)" value={name} onChange={(e) => setName(e.target.value)} />
            <TextField label="Your email (optional)" type="email" value={email} onChange={(e) => setEmail(e.target.value)} />
          </div>
          <div>
            <input ref={input} id="share-files" type="file" multiple className="visually-hidden" onChange={(e) => add(e.target.files)} />
            <Button variant="primary" icon="upload" onClick={() => input.current?.click()}>
              Choose files
            </Button>
            <p className="help" style={{ marginTop: 'var(--space-2)' }}>
              Files go straight to the folder {share.shared_by ? `${share.shared_by} set up` : 'that was set up'}. You will not see what is already there.
              {max != null && ` Up to ${formatBytes(max)} per file.`}
            </p>
          </div>
          {items.length > 0 && (
            <ul style={{ listStyle: 'none', margin: 0, padding: 0, display: 'flex', flexDirection: 'column', gap: 'var(--space-3)' }} aria-label="Uploads">
              {items.map((i) => (
                <li key={i.id}>
                  <div className="cell-name">
                    <Icon name={i.state === 'done' ? 'circle-check' : i.state === 'failed' ? 'circle-alert' : 'file'} />
                    <span className="name">{i.name}</span>
                    <span className="muted" style={{ marginLeft: 'auto' }}>
                      {i.state === 'done' ? 'Uploaded' : i.state === 'failed' ? 'Failed' : `${i.progress}%`}
                    </span>
                  </div>
                  {i.state === 'uploading' && <Progress value={i.progress} line label={`Uploading ${i.name}`} />}
                  {i.state === 'failed' && i.message && <FieldError>{i.message}</FieldError>}
                </li>
              ))}
            </ul>
          )}
        </div>
      </div>
    </>
  )
}
