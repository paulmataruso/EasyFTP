// SPDX-License-Identifier: AGPL-3.0-only

import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { fakeSession } from '../../test/session'
import { mockApi, problem, renderAt } from '../../test/helpers'

const startShareUpload = vi.hoisted(() => vi.fn<(o: { token: string }) => { abort: () => void }>(() => ({ abort: vi.fn() })))
vi.mock('./shareUpload', () => ({ startShareUpload }))

const pub = (over = {}) => ({
  kind: 'download',
  name: 'Structural Steel Shop Drawings',
  node_kind: 'dir',
  shared_by: 'Marcus Lee',
  company_name: 'Northgate Construction',
  file_count: 2,
  total_bytes: 412_000_000,
  expires_at: '2036-12-18T00:00:00Z',
  requires_password: false,
  requires_email_otp: false,
  unlocked: true,
  ...over,
})
const nodes = {
  items: [{ id: 'f1', name: 'S-201 Shop Drawings.pdf', kind: 'file', size_bytes: 148_000_000, modified_at: '2026-12-03T10:00:00Z' }],
  breadcrumbs: [{ id: 'd1', name: 'Structural Steel Shop Drawings' }],
}
afterEach(() => {
  vi.unstubAllGlobals()
  startShareUpload.mockClear()
})

describe('public share page', () => {
  it('shows one page for every unavailable link', async () => {
    mockApi(fakeSession(), { 'GET /public/shares/gone': problem(404, 'not_found') })
    renderAt('/s/gone')
    expect(await screen.findByText('This link is no longer available')).toBeInTheDocument()
  })

  it('lists files with download links', async () => {
    mockApi(fakeSession(), { 'GET /public/shares/tok': { body: pub() }, 'GET /public/shares/tok/nodes': { body: nodes } })
    renderAt('/s/tok')
    expect(await screen.findByText('S-201 Shop Drawings.pdf')).toBeInTheDocument()
    const link = screen.getByRole('link', { name: 'Download S-201 Shop Drawings.pdf' })
    expect(link).toHaveAttribute('href', '/api/v1/public/shares/tok/files/f1/content')
    expect(screen.getByRole('button', { name: 'Download all (.zip)' })).toBeInTheDocument()
    expect(screen.getByText(/Marcus Lee shared a folder/)).toBeInTheDocument()
  })

  it('handles an empty folder', async () => {
    mockApi(fakeSession(), { 'GET /public/shares/tok': { body: pub() }, 'GET /public/shares/tok/nodes': { body: { items: [], breadcrumbs: [] } } })
    renderAt('/s/tok')
    expect(await screen.findByText('This folder is empty')).toBeInTheDocument()
  })

  it('shows an error when the list fails', async () => {
    mockApi(fakeSession(), { 'GET /public/shares/tok': { body: pub() }, 'GET /public/shares/tok/nodes': problem(500, 'internal') })
    renderAt('/s/tok')
    expect(await screen.findByText('The files could not be loaded.', {}, { timeout: 5000 })).toBeInTheDocument()
  })

  it('unlocks with a password after a wrong try', async () => {
    const user = userEvent.setup()
    let attempts = 0
    mockApi(fakeSession(), {
      'GET /public/shares/tok': { body: pub({ requires_password: true, unlocked: false, name: '', file_count: null }) },
      'GET /public/shares/tok/nodes': { body: nodes },
      'POST /public/shares/tok/unlock': () => (++attempts === 1 ? problem(400, 'bad_password') : { body: pub({ requires_password: true }) }),
    })
    renderAt('/s/tok')
    await user.type(await screen.findByLabelText('Password'), 'wrong')
    await user.click(screen.getByRole('button', { name: 'Continue' }))
    expect(await screen.findByText(/That password didn't work/)).toBeInTheDocument()
    await user.clear(screen.getByLabelText('Password'))
    await user.type(screen.getByLabelText('Password'), 'right')
    await user.click(screen.getByRole('button', { name: 'Continue' }))
    expect(await screen.findByText('S-201 Shop Drawings.pdf')).toBeInTheDocument()
  })

  it('asks for an email code', async () => {
    const user = userEvent.setup()
    const calls = mockApi(fakeSession(), {
      'GET /public/shares/tok': { body: pub({ requires_email_otp: true, unlocked: false }) },
      'GET /public/shares/tok/nodes': { body: nodes },
      'POST /public/shares/tok/otp': { status: 202, body: { accepted: true } },
      'POST /public/shares/tok/otp/verify': { body: pub({ requires_email_otp: true }) },
    })
    renderAt('/s/tok')
    await user.type(await screen.findByLabelText('Your email address'), 'a@b.test')
    await user.click(screen.getByRole('button', { name: 'Send code' }))
    await user.type(await screen.findByLabelText('Code from your email'), '123456')
    await user.click(screen.getByRole('button', { name: 'Continue' }))
    expect(await screen.findByText('S-201 Shop Drawings.pdf')).toBeInTheDocument()
    expect(calls.find((c) => c.path.endsWith('/otp/verify'))?.body).toEqual({ email: 'a@b.test', code: '123456' })
  })

  it('uploads to an upload-request link with the share token', async () => {
    const user = userEvent.setup()
    mockApi(fakeSession(), { 'GET /public/shares/up': { body: pub({ kind: 'upload_request', name: '06 Site Photos', max_upload_bytes: 1000 }) } })
    renderAt('/s/up')
    await screen.findByRole('heading', { name: '06 Site Photos' })
    const input = document.querySelector<HTMLInputElement>('input[type=file]')!
    await user.upload(input, new File(['hi'], 'a.txt', { type: 'text/plain' }))
    await waitFor(() => expect(startShareUpload).toHaveBeenCalledTimes(1))
    expect(startShareUpload.mock.calls[0]![0]).toMatchObject({ token: 'up' })
    const big = new File([new Uint8Array(2000)], 'big.bin')
    await user.upload(input, big)
    const list = screen.getByRole('list', { name: 'Uploads' })
    expect(within(list).getByText(/Larger than the/)).toBeInTheDocument()
    expect(startShareUpload).toHaveBeenCalledTimes(1)
  })
})
