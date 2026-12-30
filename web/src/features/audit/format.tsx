// SPDX-License-Identifier: AGPL-3.0-only

import { Fragment, type ReactNode } from 'react'

/** Inserts a word-break opportunity after "/" and "_" so long paths wrap inside narrow cells. */
export function breakable(text: string): ReactNode {
  const parts = text.split(/(?<=[/_])/)
  return parts.map((p, i) => (
    <Fragment key={i}>
      {i > 0 && <wbr />}
      {p}
    </Fragment>
  ))
}

const TIME = new Intl.DateTimeFormat('en-US', { hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false })
const DAY = new Intl.DateTimeFormat('en-US', { month: 'short', day: 'numeric' })
const FULL = new Intl.DateTimeFormat('en-US', { month: 'short', day: 'numeric', year: 'numeric', hour: 'numeric', minute: '2-digit', second: '2-digit', timeZoneName: 'short' })

export const timeOf = (iso: string) => TIME.format(new Date(iso))
export const dayOf = (iso: string) => DAY.format(new Date(iso))
export const fullLocal = (iso: string) => FULL.format(new Date(iso))

/** "2026-12-04 15:14:08.412" in UTC. */
export const utcStamp = (iso: string) => iso.replace('T', ' ').replace('Z', '').replace(/\+00:00$/, '')

export const shortHash = (h: string) => (h.length > 20 ? `${h.slice(0, 10)}…${h.slice(-8)}` : h)

export const CHANNEL_LABEL: Record<string, string> = {
  web: 'Web',
  sftp: 'SFTP',
  ftps: 'FTPS',
  ftp: 'FTP',
  webdav: 'WebDAV',
  share: 'Share link',
  system: 'System',
}

/** Wording for event types whose generated description reads badly. */
export const EVENT_LABEL: Record<string, string> = {
  'file.office.opened': 'File opened in the editor',
  'file.office.saved': 'File saved from the editor',
  'file.office.save_failed': 'Editor save failed',
  'file.conversion.requested': 'File conversion requested',
  'file.conversion.completed': 'File converted',
  'file.conversion.failed': 'File conversion failed',
  'file.signature.requested': 'Signature requested',
  'file.signature.viewed': 'Signing page opened',
  'file.signature.signed': 'Document signed',
  'file.signature.declined': 'Signature declined',
  'file.signature.canceled': 'Signature request canceled',
  'file.encrypted_share.requested': 'Encrypted file emailed',
  'file.encrypted_share.opened': 'Encrypted file opened',
  'file.encrypted_share.failed': 'Encrypted file code rejected',
  'file.encrypted_share.revoked': 'Encrypted send revoked',
}
