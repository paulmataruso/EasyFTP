// SPDX-License-Identifier: AGPL-3.0-only

import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ApiError, client, unwrap } from '../../api/client'
import type { components } from '../../api/schema'
import { Icon } from '../../components/Icon'
import { Banner, Button, CopyField, Dialog, PasswordField, Select, Switch, TextField } from '../../components/ui'
import { useSession } from '../../session'
import { ReauthDialog } from '../audit/ReauthDialog'
import { formatBytes, formatDate, messageOf } from './format'

type ShareCreate = components['schemas']['ShareCreate']
type ShareCreated = components['schemas']['ShareCreated']

export interface CreateShareDialogProps {
  /** Project of the node. The API derives it from nodeId; kept for callers' bookkeeping. */
  projectId: string
  nodeId: string
  nodeName: string
  open: boolean
  onClose: () => void
}

const EXPIRY: { value: string; label: string; days: number | null }[] = [
  { value: '1', label: 'In 1 day', days: 1 },
  { value: '7', label: 'In 7 days', days: 7 },
  { value: '30', label: 'In 30 days', days: 30 },
  { value: 'never', label: 'Never', days: null },
]

function expiryIso(days: number | null): string | null {
  return days == null ? null : new Date(Date.now() + days * 86_400_000).toISOString()
}

/** Create a download link, or an upload request for a folder. Opened from the files context menu and from /shares?node=. */
export function CreateShareDialog({ nodeId, nodeName, open, onClose }: CreateShareDialogProps) {
  const qc = useQueryClient()
  const session = useSession()
  const [wasOpen, setWasOpen] = useState(false)
  const [kind, setKind] = useState<'download' | 'upload_request'>('download')
  const [expiry, setExpiry] = useState('7')
  const [usePassword, setUsePassword] = useState(false)
  const [password, setPassword] = useState('')
  const [useOtp, setUseOtp] = useState(false)
  const [domains, setDomains] = useState('')
  const [notify, setNotify] = useState(false)
  const [reauth, setReauth] = useState(false)
  const [created, setCreated] = useState<ShareCreated | null>(null)

  const node = useQuery({
    queryKey: ['node', nodeId],
    queryFn: async () => unwrap(await client.GET('/nodes/{node_id}', { params: { path: { node_id: nodeId } } })),
    enabled: open,
    retry: false,
  })

  const create = useMutation({
    mutationFn: async () => {
      const body: ShareCreate = {
        node_id: nodeId,
        kind,
        expires_at: expiryIso(EXPIRY.find((e) => e.value === expiry)?.days ?? 7),
        require_email_otp: useOtp,
        notify_on_download: kind === 'download' && notify,
      }
      if (usePassword && password) body.password = password
      if (useOtp) {
        const list = domains.split(/[\s,]+/).filter(Boolean)
        if (list.length) body.allowed_email_domains = list
      }
      return unwrap(await client.POST('/shares', { body }))
    },
    onSuccess: (res) => {
      setCreated(res)
      void qc.invalidateQueries({ queryKey: ['shares'] })
    },
    onError: (e) => {
      if (e instanceof ApiError && e.status === 403 && e.code === 'reauth_required') setReauth(true)
    },
  })

  // Start from a clean form each time the dialog opens.
  if (open !== wasOpen) {
    setWasOpen(open)
    if (open) {
      setKind('download')
      setExpiry('7')
      setUsePassword(false)
      setPassword('')
      setUseOtp(false)
      setDomains('')
      setNotify(false)
      setCreated(null)
      create.reset()
    }
  }

  const isFolder = node.data?.kind === 'dir'
  const canUploadRequest = isFolder && session.features.upload_requests_enabled
  const passwordMissing = usePassword && password.length === 0
  const reauthNeeded = create.error instanceof ApiError && create.error.code === 'reauth_required'
  const days = EXPIRY.find((e) => e.value === expiry)?.days ?? null
  const expiryNote = days == null ? 'with no end date.' : `until ${formatDate(expiryIso(days))}.`

  return (
    <>
      <Dialog
        open={open && !reauth}
        onClose={onClose}
        title={kind === 'upload_request' ? 'Create upload request' : 'Create share link'}
        footer={
          created ? (
            <Button variant="primary" onClick={onClose}>
              Done
            </Button>
          ) : (
            <>
              <Button onClick={onClose}>Cancel</Button>
              <Button variant="primary" disabled={create.isPending || passwordMissing} onClick={() => create.mutate()}>
                {create.isPending ? 'Creating' : 'Create link'}
              </Button>
            </>
          )
        }
      >
        <div className="cell-name" style={{ padding: 'var(--space-2) var(--space-3)', background: 'var(--bg-subtle)', borderRadius: 'var(--radius-sm)' }}>
          <Icon name={isFolder ? 'folder' : 'file'} className={isFolder ? 'icon--folder' : undefined} />
          <span className="name">{nodeName}</span>
          {node.data && node.data.kind === 'file' && (
            <span className="muted" style={{ marginLeft: 'auto', fontSize: 'var(--text-sm)' }}>
              {formatBytes(node.data.size_bytes)}
            </span>
          )}
        </div>
        {created ? (
          <>
            <Banner tone="success">The link is ready. It is shown only now, so copy it before you close this window.</Banner>
            <div className="field">
              <label>Link</label>
              <CopyField value={created.url} label="share link" />
            </div>
            <p className="muted" style={{ margin: 0, fontSize: 'var(--text-sm)' }}>
              {created.share.kind === 'upload_request' ? 'Anyone with this link can send files to this folder ' : 'Anyone with this link can view and download this item '}
              {created.share.expires_at ? `until ${formatDate(created.share.expires_at)}.` : 'with no end date.'}
            </p>
          </>
        ) : (
          <>
            {canUploadRequest && (
              <Select label="Link type" value={kind} onChange={(e) => setKind(e.target.value as typeof kind)}>
                <option value="download">Download link</option>
                <option value="upload_request">Upload request</option>
              </Select>
            )}
            <Select label="Expires" value={expiry} onChange={(e) => setExpiry(e.target.value)}>
              {EXPIRY.map((e) => (
                <option key={e.value} value={e.value}>
                  {e.label}
                </option>
              ))}
            </Select>
            <div className="switch-stack">
              <div className="switch-row">
                <div>
                  <label htmlFor="share-pw-switch">Require a password</label>
                  <p className="help">Recipients enter it before they can see the files.</p>
                </div>
                <Switch id="share-pw-switch" checked={usePassword} onChange={(e) => setUsePassword(e.target.checked)} />
              </div>
              {usePassword && (
                <PasswordField label="Password" value={password} autoComplete="new-password" onChange={(e) => setPassword(e.target.value)} />
              )}
              <div className="switch-row">
                <div>
                  <label htmlFor="share-otp-switch">Require an email code</label>
                  <p className="help">Recipients get a one-time code by email before they can open the link.</p>
                </div>
                <Switch id="share-otp-switch" checked={useOtp} onChange={(e) => setUseOtp(e.target.checked)} />
              </div>
              {useOtp && (
                <TextField
                  label="Allowed email domains"
                  help="Optional. Separate with commas, for example example.com, partner.test. Leave empty to allow any address."
                  value={domains}
                  onChange={(e) => setDomains(e.target.value)}
                />
              )}
              {kind === 'download' && (
                <div className="switch-row">
                  <div>
                    <label htmlFor="share-notify-switch">Notify me when someone downloads</label>
                    <p className="help">You will get an email the first time each person downloads.</p>
                  </div>
                  <Switch id="share-notify-switch" checked={notify} onChange={(e) => setNotify(e.target.checked)} />
                </div>
              )}
            </div>
            <p className="muted" style={{ margin: 0, fontSize: 'var(--text-sm)' }}>
              {kind === 'upload_request' ? 'Anyone with the link can send files to this folder ' : 'Anyone with the link can view and download this item '}
              {expiryNote}
            </p>
            {create.isError && !reauthNeeded && (
              <Banner tone="danger">
                {create.error instanceof ApiError && create.error.code === 'sharing_disabled'
                  ? 'Sharing is turned off for this project.'
                  : messageOf(create.error, 'The link could not be created. Try again.')}
              </Banner>
            )}
          </>
        )}
      </Dialog>
      <ReauthDialog
        open={open && reauth}
        onClose={() => setReauth(false)}
        onDone={() => {
          setReauth(false)
          create.mutate()
        }}
      />
    </>
  )
}
