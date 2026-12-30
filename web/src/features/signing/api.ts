// SPDX-License-Identifier: AGPL-3.0-only

import { ApiError, client, unwrap, type Problem } from '../../api/client'
import type { components } from '../../api/schema'

export type SignatureRequest = components['schemas']['SignatureRequest']
export type SignatureStatus = components['schemas']['SignatureStatus']
export type SignatureField = components['schemas']['SignatureField']
export type SigningRequest = components['schemas']['SigningRequest']
export type SignBody = components['schemas']['SignRequest']
export type CreateBody = components['schemas']['CreateSignatureRequest']

export const isPdfName = (name: string) => /\.pdf$/i.test(name)
export const isOpenStatus = (s: SignatureStatus) => s === 'sent' || s === 'viewed'

export const signatureKeys = {
  forNode: (nodeId: string) => ['signature-requests', nodeId] as const,
  signing: (token: string) => ['signing', token] as const,
}

export const fetchSignatureRequests = async (nodeId: string) =>
  unwrap(await client.GET('/files/{node_id}/signature-requests', { params: { path: { node_id: nodeId } } }))

export const createSignatureRequest = async (nodeId: string, body: CreateBody) =>
  unwrap(await client.POST('/files/{node_id}/signature-requests', { params: { path: { node_id: nodeId } }, body }))

export const cancelSignatureRequest = async (requestId: string) =>
  unwrap(await client.POST('/signature-requests/{request_id}/cancel', { params: { path: { request_id: requestId } } }))

export const fetchSigningRequest = async (token: string) => unwrap(await client.GET('/sign/{token}', { params: { path: { token } } }))
export const signDocument = async (token: string, body: SignBody) => unwrap(await client.POST('/sign/{token}', { params: { path: { token } }, body }))
export const declineSigning = async (token: string, reason?: string) =>
  unwrap(await client.POST('/sign/{token}/decline', { params: { path: { token } }, body: { reason } }))

export const signingDocumentUrl = (token: string) => `/api/v1/sign/${encodeURIComponent(token)}/document`

/** The bytes of a PDF. Failures carry the problem code, so a closed signing link is recognised here too. */
export async function fetchPdfBytes(url: string, signal?: AbortSignal): Promise<ArrayBuffer> {
  const res = await fetch(new URL(url, window.location.origin).href, { credentials: 'include', signal })
  if (!res.ok) {
    const problem = (await res.json().catch(() => undefined)) as Problem | undefined
    throw new ApiError(res.status, problem?.detail ?? 'The document could not be loaded.', problem?.code, problem)
  }
  return res.arrayBuffer()
}
