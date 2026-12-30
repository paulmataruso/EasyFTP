// SPDX-License-Identifier: AGPL-3.0-only

import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mockApi, node, P1, problem, renderAt } from '../../test/helpers'
import { fakeSession } from '../../test/session'
import { fitBox, MIN_H, MIN_W, nudge } from './field'

const openPdf = vi.hoisted(() => vi.fn())
vi.mock('./pdf', () => ({ openPdf }))

const fakeDoc = () => ({
  pages: [
    { width: 612, height: 792 },
    { width: 612, height: 792 },
  ],
  render: () => ({ done: Promise.resolve(), cancel: () => {} }),
  destroy: () => {},
})
const PNG = 'data:image/png;base64,AAAA'

beforeEach(() => {
  openPdf.mockReset()
  openPdf.mockImplementation(async () => fakeDoc())
})
afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

/** jsdom has no layout: give an element a 600x800 box at (10, 20). */
function sized(el: Element, width = 600, height = 800) {
  vi.spyOn(el, 'getBoundingClientRect').mockReturnValue({ left: 10, top: 20, width, height, right: 10 + width, bottom: 20 + height, x: 10, y: 20, toJSON: () => ({}) })
  return el
}
function drag(el: Element, from: [number, number], to: [number, number]) {
  fireEvent.pointerDown(el, { clientX: from[0], clientY: from[1], button: 0 })
  fireEvent.pointerMove(el, { clientX: to[0], clientY: to[1] })
  fireEvent.pointerUp(el, { clientX: to[0], clientY: to[1] })
}

const pdfNode = (over = {}) =>
  node({
    name: 'Contract.pdf',
    path: '/Contract.pdf',
    permissions: ['list', 'download', 'upload', 'share'],
    breadcrumbs: [],
    project: { id: P1, name: 'Riverside' },
    ...over,
  })

const request = (over = {}) => ({
  id: 'r1',
  node_id: 'n-Contract.pdf',
  project_id: P1,
  document_title: 'Contract.pdf',
  recipient_email: 'pat@client.test',
  field: { page: 1, x: 0.1, y: 0.1, w: 0.3, h: 0.07 },
  status: 'sent',
  created_at: '2026-12-01T10:00:00Z',
  expires_at: '2036-12-15T10:00:00Z',
  can_cancel: true,
  ...over,
})

function preview(extra: Parameters<typeof mockApi>[1] = {}, n = pdfNode()) {
  const calls = mockApi(fakeSession(), {
    [`GET /projects/${P1}/nodes/by-path`]: { body: n },
    'GET /files/n-Contract.pdf/versions': { body: { items: [] } },
    'GET /files/n-Contract.pdf/signature-requests': { body: { items: [] } },
    'GET /files/n-Contract.pdf/preview': { body: 'pdf' },
    ...extra,
  })
  renderAt(`/p/${P1}/preview/Contract.pdf`)
  return calls
}

async function placeBoxAndContinue(user: ReturnType<typeof userEvent.setup>) {
  await user.click(await screen.findByRole('button', { name: 'Get Signature' }))
  const overlay = sized(await screen.findByRole('group', { name: 'Draw the signature box on page 1' }))
  drag(overlay, [70, 580], [250, 660])
  await user.click(screen.getByRole('button', { name: 'Continue' }))
}

describe('signature box geometry', () => {
  it('enforces the minimum size and stays on the page', () => {
    const tiny = fitBox({ x: 0.999, y: 0.999, w: 0.001, h: 0.001 })
    expect(tiny).toEqual({ x: 0.97, y: 0.99, w: MIN_W, h: MIN_H })
    const moved = nudge({ x: 0.7, y: 0.5, w: 0.3, h: 0.1 }, 'ArrowRight', false)!
    expect(moved.x).toBe(0.7)
    expect(nudge({ x: 0.1, y: 0.5, w: 0.3, h: 0.1 }, 'ArrowRight', true)!.w).toBe(0.31)
  })
})

describe('Get Signature', () => {
  it('is offered for a PDF the person may share', async () => {
    preview()
    expect(await screen.findByRole('button', { name: 'Get Signature' })).toBeInTheDocument()
  })

  it('is hidden without the share permission', async () => {
    preview({}, pdfNode({ permissions: ['list', 'download', 'upload'] }))
    await screen.findByRole('button', { name: 'Download' })
    expect(screen.queryByRole('button', { name: 'Get Signature' })).not.toBeInTheDocument()
  })

  it('sends the drawn box as fractions of the page', async () => {
    const user = userEvent.setup()
    const calls = preview({ 'POST /files/n-Contract.pdf/signature-requests': { status: 201, body: request() } })
    await placeBoxAndContinue(user)
    await user.type(screen.getByLabelText("Signer's email address"), 'pat@client.test')
    await user.type(screen.getByLabelText('Message (optional)'), 'Please sign')
    await user.click(screen.getByRole('button', { name: 'Send for signature' }))
    expect(await screen.findByText(/Signing link emailed to/)).toHaveTextContent('pat@client.test')
    // A 600x800 page at (10,20), dragged from (70,580) to (250,660).
    expect(calls.find((c) => c.method === 'POST')?.body).toEqual({
      recipient_email: 'pat@client.test',
      message: 'Please sign',
      field: { page: 1, x: 0.1, y: 0.7, w: 0.3, h: 0.1 },
    })
  })

  it('puts the box on the chosen page', async () => {
    const user = userEvent.setup()
    const calls = preview({ 'POST /files/n-Contract.pdf/signature-requests': { status: 201, body: request() } })
    await user.click(await screen.findByRole('button', { name: 'Get Signature' }))
    await user.click(await screen.findByRole('button', { name: 'Next page' }))
    await user.click(screen.getByRole('button', { name: 'Add box' }))
    await user.click(screen.getByRole('button', { name: 'Continue' }))
    await user.type(screen.getByLabelText("Signer's email address"), 'pat@client.test')
    await user.type(screen.getByLabelText('Link expires after, in days (optional)'), '7')
    await user.click(screen.getByRole('button', { name: 'Send for signature' }))
    await screen.findByText(/Signing link emailed to/)
    expect(calls.find((c) => c.method === 'POST')?.body).toMatchObject({ field: { page: 2, x: 0.35, y: 0.8, w: 0.3, h: 0.07 }, expires_in_days: 7 })
  })

  it.each([
    [409, 'email_not_configured', /Email is not set up/],
    [409, 'sharing_disabled', /Sharing outside the company is turned off/],
    [415, 'pdf_unsupported', /This PDF cannot be signed/],
    [413, 'pdf_too_large', /over 40 MB/],
    [409, 'scan_pending', /still being checked for viruses/],
  ])('explains %i %s', async (status, code, text) => {
    const user = userEvent.setup()
    preview({ 'POST /files/n-Contract.pdf/signature-requests': problem(status, code) })
    await placeBoxAndContinue(user)
    await user.type(screen.getByLabelText("Signer's email address"), 'pat@client.test')
    await user.click(screen.getByRole('button', { name: 'Send for signature' }))
    expect(await screen.findByRole('alert')).toHaveTextContent(text)
    expect(screen.queryByRole('button', { name: 'Try again' }) !== null).toBe(code === 'scan_pending')
  })
})

describe('signature status', () => {
  it('lists requests with their status, links the signed copy and cancels an open one', async () => {
    const user = userEvent.setup()
    const calls = preview({
      'GET /files/n-Contract.pdf/signature-requests': {
        body: { items: [request(), request({ id: 'r2', recipient_email: 'sam@client.test', status: 'signed', signer_name: 'Sam Roe', signed_at: '2026-12-02T10:00:00Z', result_node_id: 's1', can_cancel: false })] },
      },
      'GET /nodes/s1': { body: pdfNode({ id: 's1', name: 'Contract (signed).pdf', path: '/Contract (signed).pdf' }) },
      'POST /signature-requests/r1/cancel': { body: request({ status: 'canceled', can_cancel: false }) },
    })
    const list = await screen.findByRole('list', { name: 'Signature requests' })
    expect(within(list).getByText('Sent', { selector: '.badge' })).toBeInTheDocument()
    expect(within(list).getByText(/Signed by Sam Roe/)).toBeInTheDocument()
    expect(await within(list).findByRole('link', { name: 'Open Contract (signed).pdf' })).toBeInTheDocument()
    await user.click(within(list).getByRole('button', { name: 'Cancel request to pat@client.test' }))
    await user.click(screen.getByRole('button', { name: 'Cancel the request' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path === '/signature-requests/r1/cancel')).toBe(true))
  })
})

const signing = (over = {}) => ({
  signer_email: 'pat@client.test',
  document_title: 'Contract.pdf',
  field: { page: 2, x: 0.1, y: 0.8, w: 0.3, h: 0.07 },
  status: 'viewed',
  expires_at: '2036-12-15T10:00:00Z',
  sender_name: 'Marcus Lee',
  message: 'Please sign by Friday',
  company_name: 'Northgate Construction',
  ...over,
})

function publicPage(extra: Parameters<typeof mockApi>[1] = {}) {
  const calls = mockApi(fakeSession(), {
    'GET /sign/tok': { body: signing() },
    'GET /sign/tok/document': { body: 'pdf' },
    'POST /sign/tok': { body: { status: 'signed', document_title: 'Contract.pdf', signed_at: '2026-12-02T10:00:00Z' } },
    ...extra,
  })
  renderAt('/sign/tok')
  return calls
}

/** jsdom has no canvas: record nothing, export a fixed PNG. */
function stubCanvas() {
  const ctx = new Proxy({}, { get: () => () => {}, set: () => true })
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(ctx as never)
  vi.spyOn(HTMLCanvasElement.prototype, 'toDataURL').mockReturnValue(PNG)
}
function drawSignature() {
  const pad = sized(screen.getByLabelText(/Signature drawing area/), 300, 100)
  drag(pad, [20, 40], [200, 80])
}

describe('public signing page', () => {
  it('shows the request and signs with a typed name, without any session call', async () => {
    const user = userEvent.setup()
    const calls = publicPage()
    expect(await screen.findByRole('heading', { name: 'Contract.pdf' })).toBeInTheDocument()
    expect(screen.getByText('Marcus Lee asked you to sign a document')).toBeInTheDocument()
    expect(screen.getByText('Please sign by Friday')).toBeInTheDocument()
    expect(screen.getAllByRole('img', { name: 'Northgate Construction' }).length).toBeGreaterThan(0)
    expect(await screen.findByRole('group', { name: 'Page 2 of 2' })).toContainElement(screen.getByRole('img', { name: 'Your signature goes here' }))
    expect(screen.queryByRole('navigation')).not.toBeInTheDocument()

    const submit = screen.getByRole('button', { name: 'Sign document' })
    await user.type(screen.getByLabelText('Your full name'), 'Pat Doe')
    expect(submit).toBeDisabled()
    await user.click(screen.getByRole('checkbox'))
    await user.click(submit)
    expect(await screen.findByText('Thank you, your signature is in')).toBeInTheDocument()
    expect(calls.find((c) => c.method === 'POST')?.body).toEqual({ signer_name: 'Pat Doe', signature_kind: 'typed', consent: true })
    expect(calls.some((c) => c.path === '/auth/session')).toBe(false)
  })

  it('signs with a drawing', async () => {
    stubCanvas()
    const user = userEvent.setup()
    const calls = publicPage()
    await user.type(await screen.findByLabelText('Your full name'), 'Pat Doe')
    await user.click(screen.getByRole('radio', { name: 'Draw' }))
    await user.click(screen.getByRole('checkbox'))
    const submit = screen.getByRole('button', { name: 'Sign document' })
    expect(submit).toBeDisabled()
    drawSignature()
    await user.click(screen.getByRole('button', { name: 'Clear drawing' }))
    expect(submit).toBeDisabled()
    drawSignature()
    await waitFor(() => expect(submit).toBeEnabled())
    await user.click(submit)
    await screen.findByText('Thank you, your signature is in')
    expect(calls.find((c) => c.method === 'POST')?.body).toEqual({ signer_name: 'Pat Doe', signature_kind: 'drawn', signature_image: PNG, consent: true })
  })

  it('asks for a drawing when the typed name cannot be typeset', async () => {
    stubCanvas()
    const user = userEvent.setup()
    publicPage({
      'POST /sign/tok': {
        status: 400,
        body: { type: 'about:blank', title: 'Invalid', status: 400, code: 'validation_failed', errors: [{ field: 'signer_name', code: 'unsupported_characters', message: 'This name cannot be typeset. Draw your signature instead.' }] },
      },
    })
    await user.type(await screen.findByLabelText('Your full name'), '李雷')
    await user.click(screen.getByRole('checkbox'))
    await user.click(screen.getByRole('button', { name: 'Sign document' }))
    expect(await screen.findByText(/Draw your signature instead, then sign again/)).toBeInTheDocument()
    expect(screen.getByRole('radio', { name: 'Draw' })).toBeChecked()
  })

  it.each([
    [429, 'rate_limited', /Too many attempts/],
    [507, 'insufficient_storage', /storage is full/],
  ])('keeps the form after %i', async (status, code, text) => {
    const user = userEvent.setup()
    publicPage({ 'POST /sign/tok': problem(status, code) })
    await user.type(await screen.findByLabelText('Your full name'), 'Pat Doe')
    await user.click(screen.getByRole('checkbox'))
    await user.click(screen.getByRole('button', { name: 'Sign document' }))
    expect(await screen.findByRole('alert')).toHaveTextContent(text)
    expect(screen.getByLabelText('Your full name')).toHaveValue('Pat Doe')
  })

  it('declines with a reason', async () => {
    const user = userEvent.setup()
    const calls = publicPage({ 'POST /sign/tok/decline': { body: { status: 'declined', document_title: 'Contract.pdf' } } })
    await user.click(await screen.findByRole('button', { name: 'Decline to sign' }))
    await user.type(screen.getByLabelText('Reason (optional)'), 'Wrong amount')
    await user.click(screen.getByRole('button', { name: 'Decline' }))
    expect(await screen.findByText('You declined to sign')).toBeInTheDocument()
    expect(calls.find((c) => c.path === '/sign/tok/decline')?.body).toEqual({ reason: 'Wrong amount' })
  })

  it.each([
    [410, 'signature_signed', 'This document has already been signed'],
    [410, 'signature_expired', 'This signing link has expired'],
    [410, 'signature_canceled', 'This signature request was canceled'],
    [410, 'signature_declined', 'This signature request was declined'],
    [410, 'signature_unavailable', 'This document is no longer available'],
    [404, 'not_found', 'This signing link isn’t valid'],
  ])('shows a closed screen for %i %s', async (status, code, title) => {
    publicPage({ 'GET /sign/tok': problem(status, code) })
    expect(await screen.findByRole('heading', { name: title })).toBeInTheDocument()
  })
})
