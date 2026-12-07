// SPDX-License-Identifier: AGPL-3.0-only

import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { fakeSession } from '../../test/session'
import { json, mockApi, problem, renderAt, sessionHandler } from './testkit'

afterEach(() => vi.unstubAllGlobals())

const check = (_r: Request, body: unknown) => {
  const pw = (body as { password: string }).password
  return { acceptable: pw.length >= 12 && pw !== 'passwordpassword', meets_length: pw.length >= 12, not_common: pw !== 'passwordpassword', not_username: true }
}

const invitation = {
  email: 'grace.kim@harborhealth.example',
  display_name: 'Grace Kim',
  username: 'grace.kim',
  company_name: 'Northgate Construction',
  invited_by: { id: 'u1', display_name: 'Dana Whitfield' },
  client: { id: 'c1', name: 'Harbor Health Group' },
  expires_at: '2026-12-20T00:00:00Z',
}

describe('invite page', () => {
  it('shows who is invited, drives the checklist from the API and accepts', async () => {
    const api = mockApi({
      'GET /auth/invitations/tok1': () => invitation,
      'POST /auth/password/check': check,
      'POST /auth/invitations/tok1/accept': () => fakeSession(),
    })
    const user = userEvent.setup()
    const router = renderAt('/invite/tok1')
    expect(await screen.findByText(/Dana Whitfield invited you to work with Harbor Health Group/)).toBeInTheDocument()
    expect(screen.getByLabelText('Email')).toHaveValue('grace.kim@harborhealth.example')
    expect(screen.getByLabelText('Full name')).toHaveValue('Grace Kim')

    const submit = screen.getByRole('button', { name: 'Create account' })
    expect(submit).toBeDisabled()
    await user.type(screen.getByLabelText('Password'), 'a-long-secret-1')
    await waitFor(() => expect(screen.getByText(/At least 12 characters/).closest('li')).toHaveClass('is-met'))
    expect(screen.getByText(/Passwords match/).closest('li')).toHaveClass('is-pend')
    await user.type(screen.getByLabelText('Confirm password'), 'a-long-secret-1')
    await waitFor(() => expect(submit).toBeEnabled())
    await user.click(submit)
    await waitFor(() => expect(router.state.location.pathname).toBe('/'))
    expect(api.find('POST', '/auth/invitations/tok1/accept')[0].body).toEqual({ display_name: 'Grace Kim', password: 'a-long-secret-1' })
  })

  it('marks a common password as not met', async () => {
    mockApi({ 'GET /auth/invitations/tok1': () => invitation, 'POST /auth/password/check': check })
    const user = userEvent.setup()
    renderAt('/invite/tok1')
    await user.type(await screen.findByLabelText('Password'), 'passwordpassword')
    await waitFor(() => expect(screen.getByText(/Not a commonly used password/).closest('li')).toHaveClass('is-pend'))
    expect(screen.getByText(/At least 12 characters/).closest('li')).toHaveClass('is-met')
  })

  it('explains an expired or used invitation', async () => {
    mockApi({ 'GET /auth/invitations/old': () => problem(404, 'not_found') })
    renderAt('/invite/old')
    expect(await screen.findByRole('heading', { name: "This invitation can't be used" })).toBeInTheDocument()
    expect(screen.getByText(/Still stuck\?/)).toBeInTheDocument()
  })

  it('offers a retry on a server error', async () => {
    mockApi({ 'GET /auth/invitations/tok1': () => problem(500, 'internal') })
    renderAt('/invite/tok1')
    expect(await screen.findByRole('button', { name: 'Try again' })).toBeInTheDocument()
  })
})

describe('forgot password', () => {
  it('confirms without revealing whether the account exists', async () => {
    const api = mockApi({ 'POST /auth/password/forgot': () => json({ accepted: true }, 202) })
    const user = userEvent.setup()
    renderAt('/forgot')
    await user.click(await screen.findByRole('button', { name: 'Send reset link' }))
    expect(screen.getByText('Enter your email or username.')).toBeInTheDocument()
    await user.type(screen.getByLabelText('Email or username'), 'nobody@example.test')
    await user.click(screen.getByRole('button', { name: 'Send reset link' }))
    expect(await screen.findByText(/If an account matches/)).toBeInTheDocument()
    expect(api.find('POST', '/auth/password/forgot')[0].body).toEqual({ identifier: 'nobody@example.test' })
  })

  it('shows a rate limit message', async () => {
    mockApi({ 'POST /auth/password/forgot': () => problem(429, 'rate_limited') })
    const user = userEvent.setup()
    renderAt('/forgot')
    await user.type(await screen.findByLabelText('Email or username'), 'dana')
    await user.click(screen.getByRole('button', { name: 'Send reset link' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Too many attempts')
  })
})

describe('reset password', () => {
  async function fill(user: ReturnType<typeof userEvent.setup>) {
    await user.type(await screen.findByLabelText('New password'), 'a-long-secret-1')
    await user.type(screen.getByLabelText('Confirm new password'), 'a-long-secret-1')
    const btn = screen.getByRole('button', { name: 'Set new password' })
    await waitFor(() => expect(btn).toBeEnabled())
    await user.click(btn)
  }

  it('sets the new password with the token', async () => {
    const api = mockApi({ 'POST /auth/password/check': check, 'POST /auth/password/reset': () => undefined })
    const user = userEvent.setup()
    renderAt('/reset/tok9')
    await fill(user)
    expect(await screen.findByRole('heading', { name: 'Password changed' })).toBeInTheDocument()
    expect(api.find('POST', '/auth/password/reset')[0].body).toEqual({ token: 'tok9', new_password: 'a-long-secret-1' })
  })

  it('explains an expired link', async () => {
    mockApi({ 'POST /auth/password/check': check, 'POST /auth/password/reset': () => problem(404, 'not_found') })
    const user = userEvent.setup()
    renderAt('/reset/tok9')
    await fill(user)
    expect(await screen.findByRole('heading', { name: "This link can't be used" })).toBeInTheDocument()
  })
})

describe('forced password change', () => {
  it('changes the password and continues', async () => {
    let must = true
    const api = mockApi({
      'GET /auth/session': () => fakeSession({ user: { must_change_password: must } }),
      'POST /auth/password/check': check,
      'POST /auth/password/change': () => {
        must = false
        return undefined
      },
    })
    const user = userEvent.setup()
    const router = renderAt('/account/password-required')
    await user.type(await screen.findByLabelText('Current password'), 'old-password')
    await user.type(screen.getByLabelText('New password'), 'a-long-secret-1')
    await user.type(screen.getByLabelText('Confirm new password'), 'a-long-secret-1')
    const btn = screen.getByRole('button', { name: 'Change password and continue' })
    await waitFor(() => expect(btn).toBeEnabled())
    await user.click(btn)
    await waitFor(() => expect(router.state.location.pathname).toBe('/'))
    expect(api.find('POST', '/auth/password/change')[0].body).toEqual({ current_password: 'old-password', new_password: 'a-long-secret-1' })
  })

  it('shows the current-password error inline', async () => {
    mockApi({ ...sessionHandler(), 'POST /auth/password/check': check, 'POST /auth/password/change': () => problem(401, 'unauthenticated') })
    const user = userEvent.setup()
    renderAt('/account/password-required')
    await user.type(await screen.findByLabelText('Current password'), 'nope')
    await user.type(screen.getByLabelText('New password'), 'a-long-secret-1')
    await user.type(screen.getByLabelText('Confirm new password'), 'a-long-secret-1')
    const btn = screen.getByRole('button', { name: 'Change password and continue' })
    await waitFor(() => expect(btn).toBeEnabled())
    await user.click(btn)
    expect(await screen.findByText("That isn't your current password.")).toBeInTheDocument()
  })
})

describe('login', () => {
  it('links to forgot password and honours must_change_password', async () => {
    let signedIn = false
    mockApi({
      'POST /auth/login': () => {
        signedIn = true
        return fakeSession({ user: { must_change_password: true } })
      },
      'GET /auth/session': () => (signedIn ? fakeSession({ user: { must_change_password: true } }) : problem(401, 'unauthenticated')),
    })
    const user = userEvent.setup()
    const router = renderAt('/login')
    expect(await screen.findByRole('link', { name: 'Forgot password?' })).toHaveAttribute('href', '/forgot')
    await user.type(screen.getByLabelText('Email or username'), 'dana')
    await user.type(screen.getByLabelText('Password'), 'secret')
    await user.click(screen.getByRole('button', { name: 'Sign in' }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/account/password-required'))
  })
})
