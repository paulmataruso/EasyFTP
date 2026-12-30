// SPDX-License-Identifier: AGPL-3.0-only

import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mockApi, node, P1, problem, renderAt } from '../../test/helpers'
import { fakeSession } from '../../test/session'
import { ToastProvider } from '../../components/ui'
import { queryClient } from '../../queryClient'
import { encryptedKeys } from './api'
import { EncryptedShares } from './EncryptedShares'

afterEach(() => vi.unstubAllGlobals())

const ID = 'n-Survey.bin'
const survey = node({
  name: 'Survey.bin',
  path: '/Survey.bin',
  preview_kind: 'none',
  mime_type: 'application/octet-stream',
  permissions: ['list', 'download', 'share'],
  breadcrumbs: [],
  project: { id: P1, name: 'Riverside' },
})

const share = (over = {}) => ({
  id: 's1',
  node_id: ID,
  project_id: P1,
  recipient_email: 'pat@client.test',
  status: 'sent',
  email_sent: true,
  expires_at: '2036-12-15T10:00:00Z',
  max_opens: 5,
  open_count: 0,
  size_bytes: 10,
  created_at: '2026-12-01T10:00:00Z',
  can_revoke: true,
  ...over,
})

const created = (over = {}) => ({
  id: 's1',
  link: `https://files.example.test/enc/s1#k=${'A'.repeat(43)}`,
  code: 'ABCD-EFGH',
  email_sent: true,
  code_emailed: false,
  share: share(),
  ...over,
})

function preview(extra: Parameters<typeof mockApi>[1] = {}) {
  const calls = mockApi(fakeSession(), {
    [`GET /projects/${P1}/nodes/by-path`]: { body: survey },
    [`GET /files/${ID}/versions`]: { body: { items: [] } },
    [`GET /files/${ID}/encrypted-shares`]: { body: { items: [] } },
    ...extra,
  })
  renderAt(`/p/${P1}/preview/Survey.bin`)
  return calls
}

async function openDialog(user: ReturnType<typeof userEvent.setup>) {
  await user.click(await screen.findByRole('button', { name: 'Email Encrypted' }))
  return within(screen.getByRole('dialog', { name: 'Email Encrypted' }))
}

// react-query re-renders on a timer after a query settles.
const settle = () => act(() => new Promise<void>((r) => setTimeout(r, 30)))

describe('Email Encrypted', () => {
  it('posts the form and shows the link and the code once', async () => {
    const calls = preview({ [`POST /files/${ID}/encrypted-shares`]: { status: 201, body: created() } })
    const user = userEvent.setup()
    const d = await openDialog(user)
    expect(d.getByLabelText('Expires after (days)')).toHaveValue(7)
    expect(d.getByLabelText('Maximum opens')).toHaveValue(5)
    expect(d.getByRole('button', { name: 'Encrypt and send' })).toBeDisabled()
    await user.type(d.getByLabelText('Recipient email'), ' pat@client.test ')
    await user.type(d.getByLabelText('Message (not encrypted — sent in the email)'), 'Here it is')
    await user.click(d.getByRole('button', { name: 'Encrypt and send' }))

    const result = within(await screen.findByRole('dialog', { name: 'Link and code' }))
    expect(calls.find((c) => c.method === 'POST')!.body).toEqual({
      recipient_email: 'pat@client.test',
      message: 'Here it is',
      expires_in_days: 7,
      max_opens: 5,
      email_code: false,
    })
    expect(result.getByText(created().link)).toBeInTheDocument()
    expect(result.getByText('ABCD-EFGH')).toBeInTheDocument()
    expect(result.getByRole('button', { name: 'Copy link' })).toBeInTheDocument()
    expect(result.getByRole('button', { name: 'Copy code' })).toBeInTheDocument()
    expect(result.getByText(/shown only once/)).toBeInTheDocument()
    expect(result.getByText(/Send the code to pat@client.test separately/)).toBeInTheDocument()
  })

  it('warns about emailing the code, checks the limits, and says when the email failed', async () => {
    const calls = preview({ [`POST /files/${ID}/encrypted-shares`]: { status: 201, body: created({ email_sent: false }) } })
    const user = userEvent.setup()
    const d = await openDialog(user)
    await user.type(d.getByLabelText('Recipient email'), 'pat@client.test')
    const days = d.getByLabelText('Expires after (days)')
    await user.clear(days)
    await user.type(days, '31')
    expect(d.getByText('Choose from 1 to 30 days')).toBeInTheDocument()
    expect(d.getByRole('button', { name: 'Encrypt and send' })).toBeDisabled()
    await user.clear(days)
    await user.type(days, '30')
    await user.click(d.getByRole('checkbox', { name: 'Also email the code' }))
    expect(d.getByText(/same mailbox/)).toBeInTheDocument()
    await user.click(d.getByRole('button', { name: 'Encrypt and send' }))
    expect(await screen.findByText(/The email could not be sent. Send pat@client.test the link yourself/)).toBeInTheDocument()
    expect(calls.find((c) => c.method === 'POST')!.body).toMatchObject({ expires_in_days: 30, email_code: true })
  })

  it.each([
    [409, 'email_not_configured', /Email is not set up/],
    [409, 'sharing_disabled', /turned off/],
    [409, 'scan_pending', /checked for viruses/],
    [409, 'encrypted_share_limit', /Revoke some first/],
    [409, 'encrypted_storage_limit', /more storage/],
    [409, 'version_conflict', /file changed/],
    [413, 'file_too_large', /2 GiB/],
    [429, 'rate_limited', /Too many requests/],
    [503, 'encryption_busy', /encrypting other files/],
    [503, 'audit_unavailable', /cannot be recorded/],
    [507, 'insufficient_storage', /free storage/],
    [403, 'csrf_invalid', /Reload the page/],
  ])('explains %i %s', async (status, code, text) => {
    preview({ [`POST /files/${ID}/encrypted-shares`]: problem(status, code) })
    const user = userEvent.setup()
    const d = await openDialog(user)
    await user.type(d.getByLabelText('Recipient email'), 'pat@client.test')
    await user.click(d.getByRole('button', { name: 'Encrypt and send' }))
    expect(await d.findByText(text)).toBeInTheDocument()
  })

  it('keeps the link and code on screen when reloading the list fails', async () => {
    let fail = false
    mockApi(fakeSession(), {
      [`GET /files/${ID}/encrypted-shares`]: () => (fail ? problem(429, 'rate_limited') : { body: { items: [] } }),
      [`POST /files/${ID}/encrypted-shares`]: () => {
        fail = true // the reload that follows the send fails
        return { status: 201, body: created() }
      },
    })
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    render(
      <QueryClientProvider client={qc}>
        <ToastProvider>
          <EncryptedShares nodeId={ID} sendable={{ id: ID, name: 'Survey.bin' }} />
        </ToastProvider>
      </QueryClientProvider>,
    )
    const user = userEvent.setup()
    const d = await openDialog(user)
    await user.type(d.getByLabelText('Recipient email'), 'pat@client.test')
    await user.click(d.getByRole('button', { name: 'Encrypt and send' }))
    await screen.findByRole('dialog', { name: 'Link and code' })
    await waitFor(() => expect(qc.getQueryState(encryptedKeys.forNode(ID))?.status).toBe('error'))
    await settle()
    const result = within(screen.getByRole('dialog', { name: 'Link and code' }))
    expect(result.getByText(created().link)).toBeInTheDocument()
    expect(result.getByText('ABCD-EFGH')).toBeInTheDocument()
  })

  it('keeps the link and code on screen when reloading the file fails', async () => {
    let fail = false
    preview({
      [`GET /projects/${P1}/nodes/by-path`]: () => (fail ? problem(429, 'rate_limited') : { body: survey }),
      [`POST /files/${ID}/encrypted-shares`]: { status: 201, body: created() },
    })
    const user = userEvent.setup()
    const d = await openDialog(user)
    await user.type(d.getByLabelText('Recipient email'), 'pat@client.test')
    await user.click(d.getByRole('button', { name: 'Encrypt and send' }))
    await screen.findByRole('dialog', { name: 'Link and code' })
    fail = true
    await act(() => queryClient.refetchQueries({ queryKey: ['file-node'] }))
    await settle()
    expect(queryClient.getQueryCache().find({ queryKey: ['file-node'], exact: false })?.state.status).toBe('error')
    expect(within(screen.getByRole('dialog', { name: 'Link and code' })).getByText('ABCD-EFGH')).toBeInTheDocument()
  })

  it.each([
    [false, 1],
    [true, 0],
  ])('warns when the app is not on HTTPS (secure context %s) and still sends', async (secure, warnings) => {
    vi.stubGlobal('isSecureContext', secure)
    preview({ [`POST /files/${ID}/encrypted-shares`]: { status: 201, body: created() } })
    const user = userEvent.setup()
    const d = await openDialog(user)
    expect(d.queryAllByText(/Encrypted send requires HTTPS/)).toHaveLength(warnings)
    await user.type(d.getByLabelText('Recipient email'), 'pat@client.test')
    await user.click(d.getByRole('button', { name: 'Encrypt and send' }))
    expect(await screen.findByRole('dialog', { name: 'Link and code' })).toBeInTheDocument()
  })

  it('lists the sends of a file and revokes one', async () => {
    let revoked = false
    const calls = preview({
      [`GET /files/${ID}/encrypted-shares`]: () => ({
        body: {
          items: [
            share(revoked ? { status: 'revoked', can_revoke: false } : { status: 'opened', open_count: 2 }),
            share({ id: 's2', recipient_email: 'lee@client.test', status: 'expired', email_sent: false, can_revoke: false }),
          ],
        },
      }),
      'POST /encrypted-shares/s1/revoke': () => {
        revoked = true
        return { body: share({ status: 'revoked', can_revoke: false }) }
      },
    })
    const user = userEvent.setup()
    const list = within(await screen.findByRole('list', { name: 'Encrypted sends' }))
    expect(list.getByText('Opened 2 of 5 times')).toBeInTheDocument()
    expect(list.getByText('Expired')).toBeInTheDocument()
    expect(list.getByText(/The email was not sent/)).toBeInTheDocument()
    expect(list.queryByRole('button', { name: 'Revoke send to lee@client.test' })).not.toBeInTheDocument()
    await user.click(list.getByRole('button', { name: 'Revoke send to pat@client.test' }))
    await user.click(within(screen.getByRole('dialog', { name: 'Revoke this encrypted send?' })).getByRole('button', { name: 'Revoke' }))
    expect(await list.findByText('Revoked')).toBeInTheDocument()
    expect(calls.some((c) => c.path === '/encrypted-shares/s1/revoke' && c.method === 'POST')).toBe(true)
  })
})
