// SPDX-License-Identifier: AGPL-3.0-only

import { ApiError, client, unwrap } from '../../api/client'
import type { components } from '../../api/schema'
import { allows, canDownload, type Node } from '../files/format'

export type EncryptedShare = components['schemas']['EncryptedShare']
export type EncryptedShareStatus = components['schemas']['EncryptedShareStatus']
export type EncryptedShareCreate = components['schemas']['EncryptedShareCreate']
export type EncryptedShareCreated = components['schemas']['EncryptedShareCreated']
export type PublicEncryptedShare = components['schemas']['PublicEncryptedShare']

/** Sending a file out needs download and share together, and sharing switched on (the server checks the same). */
export const canSendEncrypted = (n: Node, sharingEnabled: boolean) => n.kind === 'file' && sharingEnabled && canDownload(n) && allows(n, 'share')

/** Still openable, so worth polling and revoking. */
export const isLive = (s: EncryptedShare) => (s.status === 'sent' || s.status === 'opened') && s.open_count < s.max_opens

export const encryptedKeys = {
  forNode: (nodeId: string) => ['encrypted-shares', nodeId] as const,
  public: (id: string) => ['encrypted-public', id] as const,
}

export const fetchEncryptedShares = async (nodeId: string) =>
  unwrap(await client.GET('/files/{node_id}/encrypted-shares', { params: { path: { node_id: nodeId } } }))

export const createEncryptedShare = async (nodeId: string, body: EncryptedShareCreate) =>
  unwrap(await client.POST('/files/{node_id}/encrypted-shares', { params: { path: { node_id: nodeId } }, body }))

export const revokeEncryptedShare = async (shareId: string) =>
  unwrap(await client.POST('/encrypted-shares/{share_id}/revoke', { params: { path: { share_id: shareId } } }))

export const fetchPublicShare = async (id: string) => unwrap(await client.GET('/enc/{share_id}', { params: { path: { share_id: id } } }))

/** Spends one open. The body is ciphertext: the decryption key is never part of any request. */
export const unlockShare = async (id: string, code: string): Promise<Blob> =>
  unwrap(await client.POST('/enc/{share_id}/unlock', { params: { path: { share_id: id } }, body: { code }, parseAs: 'blob' })) as unknown as Blob

export function createErrorMessage(e: unknown): string {
  if (!(e instanceof ApiError))
    return 'No answer from the server. It may still have sent the file, so check the encrypted sends of this file before trying again.'
  switch (e.code) {
    case 'email_not_configured':
      return 'Email is not set up, so the link cannot be sent. Ask an administrator to set it up under Settings.'
    case 'sharing_disabled':
      return 'Sharing outside the company is turned off, so this file cannot be sent.'
    case 'share_withheld':
      return 'You are not allowed to send files from this folder outside the company.'
    case 'scan_pending':
      return 'The file is still being checked for viruses. Try again in a moment.'
    case 'encrypted_share_limit':
      return 'You have too many encrypted files waiting. Revoke some first.'
    case 'encrypted_storage_limit':
      return 'Your encrypted files would take more storage than one person may use. Revoke some first.'
    case 'version_conflict':
      return 'The file changed while it was being encrypted. Try again.'
    case 'file_too_large':
      return 'Encrypted sending is limited to files of 2 GiB.'
    case 'encryption_busy':
      return 'The server is encrypting other files. Try again shortly.'
    case 'audit_unavailable':
      return 'Sending is paused because activity cannot be recorded right now. Try again later.'
    case 'insufficient_storage':
      return 'There is not enough free storage on the server to encrypt this file.'
    case 'validation_failed':
      return e.problem?.errors?.[0]?.message ?? 'Check the details and try again.'
  }
  if (e.code?.startsWith('scan_')) return 'This file did not pass the virus check, so it cannot be sent.'
  if (e.status === 403 && e.code?.startsWith('csrf')) return 'Your session could not be verified. Reload the page and try again.'
  if (e.status === 429) return 'Too many requests. Wait a while and try again.'
  if (e.status === 503) return 'Temporarily unavailable. Try again in a moment.'
  return e.message || 'The file could not be sent. Try again.'
}
