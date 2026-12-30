// SPDX-License-Identifier: AGPL-3.0-only

import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mockApi, renderAt } from '../../test/helpers'
import { fakeSession } from '../../test/session'
import { empty } from './fixtures'

const KEY = empty().key
const ID = '0190a000-0000-4000-8000-00000000e001'

const info = {
  status: 'sent',
  filename_known: false,
  size: 0,
  download_size: 320,
  sender_name: 'Jordan Price',
  company_name: 'Northwind',
  message: 'The drawing you asked for',
  expires_at: '2036-12-15T10:00:00Z',
  needs_code: true,
  opens_left: 3,
}

type Unlock = { status: number; body: Record<string, unknown> } | Uint8Array<ArrayBuffer>

/** The JSON mock, plus an unlock that can answer with bytes. */
function api(unlocks: Unlock[] = [], meta: { status?: number; body: unknown } = { body: info }) {
  const calls = mockApi(fakeSession(), { [`GET /enc/${ID}`]: meta })
  const json = globalThis.fetch
  const sent: { url: string; body: string }[] = []
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: Request, init?: RequestInit) => {
      sent.push({ url: input.url, body: await input.clone().text() })
      if (!input.url.endsWith('/unlock')) return json(input, init)
      const next = unlocks.shift()!
      if (next instanceof Uint8Array) return new Response(next, { headers: { 'Content-Type': 'application/octet-stream' } })
      return new Response(JSON.stringify(next.body), { status: next.status, headers: { 'Content-Type': 'application/problem+json' } })
    }),
  )
  return { calls, sent, unlocked: () => sent.filter((s) => s.url.endsWith('/unlock')).length }
}

const problem = (status: number, code: string, extra: Record<string, unknown> = {}) => ({ status, body: { type: 'about:blank', title: code, status, code, ...extra } })

let saved: { name: string }[]
beforeEach(() => {
  saved = []
  vi.stubGlobal('isSecureContext', true)
  URL.createObjectURL = vi.fn(() => 'blob:test')
  URL.revokeObjectURL = vi.fn()
  vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (this: HTMLAnchorElement) {
    if (this.download) saved.push({ name: this.download })
  })
})
afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

const open = (hash = `#k=${KEY}`) => renderAt(`/enc/${ID}${hash}`)

async function enterCode(user: ReturnType<typeof userEvent.setup>, code = 'abcd efgh') {
  const field = await screen.findByLabelText('Code')
  await user.clear(field)
  await user.type(field, code)
  await user.click(screen.getByRole('button', { name: 'Open file' }))
}

describe('public encrypted file page', () => {
  it('unlocks, decrypts in the browser and downloads, without ever sending the key', async () => {
    const server = api([empty().blob])
    const user = userEvent.setup()
    open()
    expect(await screen.findByRole('heading', { name: 'Jordan Price sent you an encrypted file' })).toBeInTheDocument()
    expect(screen.getByText('The drawing you asked for')).toBeInTheDocument()
    expect(screen.getByText(/The file name is encrypted/)).toBeInTheDocument()
    await enterCode(user)
    expect(await screen.findByText('Your file is decrypted')).toBeInTheDocument()
    expect(saved).toEqual([{ name: 'empty.txt' }])
    expect(server.sent.find((s) => s.url.endsWith('/unlock'))!.body).toBe('{"code":"abcd efgh"}')
    for (const s of server.sent) expect(s.url + s.body).not.toContain(KEY)
    await user.click(screen.getByRole('button', { name: 'Save again' }))
    expect(saved).toHaveLength(2)
    expect(server.unlocked()).toBe(1)
  })

  it('shows the attempts left, then the lock', async () => {
    const server = api([problem(400, 'enc_wrong_code', { metadata: { attempts_left: 4 } }), problem(429, 'enc_locked', { retry_after_seconds: 900 })])
    const user = userEvent.setup()
    open()
    await enterCode(user, 'zzzz-zzzz')
    expect(await screen.findByText('That code is not correct. 4 attempts left.')).toBeInTheDocument()
    await enterCode(user)
    expect(await screen.findByText('Too many wrong codes. Wait 15 minutes and try again.')).toBeInTheDocument()
    expect(server.unlocked()).toBe(2)
  })

  it('explains a malformed code', async () => {
    api([problem(400, 'validation_failed')])
    open()
    await enterCode(userEvent.setup(), 'abc')
    expect(await screen.findByText(/not a complete code/)).toBeInTheDocument()
  })

  it('retries a failed decryption from memory, without another open', async () => {
    const damaged = empty().blob
    damaged[damaged.length - 1]! ^= 1
    const server = api([damaged])
    const user = userEvent.setup()
    open()
    await enterCode(user)
    expect(await screen.findByText('Couldn’t decrypt — wrong link/key or corrupted.')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Try decrypting again' }))
    expect(await screen.findByRole('button', { name: 'Try decrypting again' })).toBeInTheDocument()
    expect(server.unlocked()).toBe(1)
    expect(saved).toEqual([])
  })

  it('uses a corrected link on the downloaded data', async () => {
    const server = api([empty().blob])
    const user = userEvent.setup()
    const { router } = open(`#k=${'A'.repeat(43)}`)
    await enterCode(user)
    await screen.findByRole('button', { name: 'Try decrypting again' })
    await router.navigate({ to: '/enc/$id', params: { id: ID }, hash: `k=${KEY}` })
    await user.click(screen.getByRole('button', { name: 'Try decrypting again' }))
    expect(await screen.findByText('Your file is decrypted')).toBeInTheDocument()
    expect(server.unlocked()).toBe(1)
  })

  it.each(['', '#k=', `#k=${KEY.slice(1)}`, `#key=${KEY}`])('refuses the incomplete link "%s" before anything is requested', async (hash) => {
    const server = api()
    open(hash)
    expect(await screen.findByText('This link is incomplete')).toBeInTheDocument()
    expect(screen.queryByLabelText('Code')).not.toBeInTheDocument()
    expect(server.sent.filter((s) => s.url.includes('/enc/'))).toEqual([])
  })

  it.each([
    ['an insecure context', () => vi.stubGlobal('isSecureContext', false)],
    ['no crypto.subtle', () => vi.stubGlobal('crypto', {})],
  ])('requires HTTPS with %s and offers no unlock', async (_, make) => {
    make()
    const server = api()
    open()
    expect(await screen.findByText(/Opening it requires HTTPS/)).toBeInTheDocument()
    expect(screen.queryByLabelText('Code')).not.toBeInTheDocument()
    expect(server.unlocked()).toBe(0)
  })

  it.each([
    [410, 'enc_expired', 'This link has expired'],
    [410, 'enc_revoked', 'The sender revoked this link'],
    [410, 'enc_used_up', 'This link has been used up'],
    [410, 'enc_unavailable', 'This file is no longer available'],
    [404, 'not_found', 'This link isn’t valid'],
  ])('explains %i %s', async (status, code, title) => {
    api([], problem(status, code))
    open()
    expect(await screen.findByText(title)).toBeInTheDocument()
  })

  it('shows a rate limit with a way to try again', async () => {
    api([], problem(429, 'rate_limited'))
    open()
    expect(await screen.findByText('Too many requests. Wait a minute and try again.')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Try again' })).toBeInTheDocument()
  })

  it('closes when the link stops working at unlock', async () => {
    api([problem(410, 'enc_revoked')])
    open()
    await enterCode(userEvent.setup())
    await waitFor(() => expect(screen.getByText('The sender revoked this link')).toBeInTheDocument())
  })
})
