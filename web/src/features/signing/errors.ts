// SPDX-License-Identifier: AGPL-3.0-only

import { ApiError } from '../../api/client'

/** Server validation messages by field name. */
export function fieldMessages(e: unknown): Record<string, string> {
  if (!(e instanceof ApiError)) return {}
  return Object.fromEntries((e.problem?.errors ?? []).map((x) => [x.field, x.message]))
}

export function createErrorMessage(e: unknown): string {
  if (!(e instanceof ApiError)) return 'The request could not be sent. Check your connection and try again.'
  switch (e.code) {
    case 'email_not_configured':
      return 'Email is not set up, so the signing link cannot be sent. Ask an administrator to set it up under Settings.'
    case 'sharing_disabled':
      return 'Sharing outside the company is turned off, so this document cannot be sent for signature.'
    case 'share_withheld':
      return 'You are not allowed to send files from this folder outside the company.'
    case 'scan_pending':
      return 'The file is still being checked for viruses. Try again in a moment.'
    case 'signature_limit':
      return 'You have too many signature requests waiting. Cancel some first.'
    case 'version_conflict':
      return 'The file changed while you were placing the box. Close this, check the document and place the box again.'
    case 'pdf_required':
      return 'Only PDF files can be sent for signing.'
    case 'pdf_unsupported':
      return 'This PDF cannot be signed. It may be password-protected or damaged.'
    case 'pdf_too_large':
      return 'PDFs over 40 MB cannot be sent for signing.'
    case 'validation_failed':
      return e.problem?.errors?.[0]?.message ?? 'Check the details and try again.'
  }
  if (e.status === 429) return 'Too many requests. Wait a while and try again.'
  if (e.status === 503) return 'Temporarily unavailable. Try again in a moment.'
  return e.message || 'The request could not be sent. Try again.'
}

export function signErrorMessage(e: unknown): string {
  if (e instanceof ApiError) {
    if (e.status === 429) return 'Too many attempts. Wait a minute and try again.'
    if (e.status === 507) return 'The signed copy could not be saved because storage is full. Try again later or contact the sender.'
    if (e.status === 503) return 'Signing is temporarily unavailable. Try again in a moment.'
    if (e.code === 'validation_failed') return e.problem?.errors?.[0]?.message ?? 'Check the details and try again.'
  }
  return 'Something went wrong and nothing was signed. Try again.'
}
