// SPDX-License-Identifier: AGPL-3.0-only

import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { fakeSession } from '../../test/session'
import { json, mockApi, problem, renderAt, sessionHandler } from '../auth/testkit'

afterEach(() => {
  vi.unstubAllGlobals()
  localStorage.clear()
})

const sessions = {
  items: [
    { id: 's1', channel: 'web', client_description: 'Chrome on Windows', ip: '10.0.0.5', started_at: '2026-12-06T08:00:00Z', last_active_at: new Date().toISOString(), current: true },
    { id: 's2', channel: 'sftp', client_description: 'WinSCP over SFTP', ip: null, started_at: '2026-12-05T08:00:00Z', last_active_at: '2026-12-05T09:00:00Z', current: false },
  ],
}
const prefs = {
  email_on_share_download: true,
  email_on_upload_request_received: false,
  email_on_new_ip_login: true,
}

function accountApi(over: Record<string, Parameters<typeof mockApi>[0][string]> = {}) {
  return mockApi({
    ...sessionHandler(),
    'GET /account/sessions': () => sessions,
    'GET /account/notification-preferences': () => prefs,
    ...over,
  })
}

describe('account page', () => {
  it('saves the profile name', async () => {
    const api = accountApi({ 'PATCH /account/profile': (_r, b) => fakeSession({ user: { display_name: (b as { display_name: string }).display_name } }).user })
    const user = userEvent.setup()
    renderAt('/account')
    const name = await screen.findByLabelText('Full name')
    expect(name).toHaveValue('Dana Whitfield')
    expect(screen.getByLabelText('Email')).toHaveAttribute('readonly')
    const save = screen.getByRole('button', { name: 'Save changes' })
    expect(save).toBeDisabled()
    await user.clear(name)
    await user.type(name, 'Dana W')
    await user.click(save)
    await waitFor(() => expect(api.find('PATCH', '/account/profile')).toHaveLength(1))
    expect(api.find('PATCH', '/account/profile')[0].body).toEqual({ display_name: 'Dana W' })
    await waitFor(() => expect(screen.getByLabelText('Full name')).toHaveValue('Dana W'))
  })

  it('shows a profile save error inline', async () => {
    accountApi({ 'PATCH /account/profile': () => problem(500, 'internal') })
    const user = userEvent.setup()
    renderAt('/account')
    const name = await screen.findByLabelText('Full name')
    await user.type(name, 'x')
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    expect(await screen.findByRole('alert')).toHaveTextContent("Couldn't save your profile.")
  })

  it('changes the theme locally and saves it to the account', async () => {
    const api = accountApi({ 'PATCH /account/profile': () => fakeSession().user })
    const user = userEvent.setup()
    renderAt('/account')
    await user.click(await screen.findByRole('radio', { name: /Dark/ }))
    expect(localStorage.getItem('ef-theme')).toBe('dark')
    await waitFor(() => expect(api.find('PATCH', '/account/profile')[0]?.body).toEqual({ preferences: { theme: 'dark' } }))
  })

  it('lists sessions and revokes another one', async () => {
    const api = accountApi({ 'DELETE /account/sessions/s2': () => undefined })
    const user = userEvent.setup()
    renderAt('/account')
    expect(await screen.findByText('Chrome on Windows')).toBeInTheDocument()
    expect(screen.getByText('This device')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Sign out Chrome on Windows' })).toBeNull()
    await user.click(screen.getByRole('button', { name: 'Sign out WinSCP over SFTP' }))
    await waitFor(() => expect(api.find('DELETE', '/account/sessions/s2')).toHaveLength(1))
  })

  it('signs out other sessions after confirmation', async () => {
    const api = accountApi({ 'DELETE /account/sessions': () => undefined })
    const user = userEvent.setup()
    renderAt('/account')
    await user.click(await screen.findByRole('button', { name: 'Sign out other sessions' }))
    await user.click(await screen.findByRole('button', { name: 'Sign out' }))
    await waitFor(() => expect(api.find('DELETE', '/account/sessions')).toHaveLength(1))
  })

  it('shows a retry when sessions fail to load', async () => {
    accountApi({ 'GET /account/sessions': () => problem(500, 'internal') })
    renderAt('/account')
    expect(await screen.findByText("Couldn't load your sessions.", {}, { timeout: 5000 })).toBeInTheDocument()
  })

  it('shows locked notification toggles disabled with the reason and saves the others', async () => {
    const api = accountApi({ 'PUT /account/notification-preferences': (_r, b) => b as object })
    const user = userEvent.setup()
    renderAt('/account')
    const locked = await screen.findByRole('switch', { name: 'Sign-in from a new location' })
    expect(locked).toBeDisabled()
    expect(screen.getByText(/Your administrator decides whether these are sent/)).toBeInTheDocument()
    // Preferences that do not apply to this person are not shown.
    expect(screen.queryByRole('switch', { name: 'File quarantined' })).not.toBeInTheDocument()
    await user.click(screen.getByRole('switch', { name: 'Upload request received' }))
    await waitFor(() => expect(api.find('PUT', '/account/notification-preferences')).toHaveLength(1))
    expect(api.find('PUT', '/account/notification-preferences')[0].body).toMatchObject({ email_on_upload_request_received: true })
  })

  it('changes the password with the current password', async () => {
    const api = accountApi({
      'POST /auth/password/check': () => ({ acceptable: true, meets_length: true, not_common: true }),
      'POST /auth/password/change': () => undefined,
    })
    const user = userEvent.setup()
    renderAt('/account')
    await user.type(await screen.findByLabelText('Current password'), 'old-password')
    await user.type(screen.getByLabelText('New password'), 'a-long-secret-1')
    await user.type(screen.getByLabelText('Confirm new password'), 'a-long-secret-1')
    const btn = screen.getByRole('button', { name: 'Change password' })
    await waitFor(() => expect(btn).toBeEnabled())
    await user.click(btn)
    await waitFor(() => expect(api.find('POST', '/auth/password/change')).toHaveLength(1))
  })
})

const endpoint = (extra: object) => ({ enabled: true, ...extra })
const info = {
  username: 'dana.whitfield',
  sftp: endpoint({ host: 'files.example.test', port: 2022, host_key_fingerprint: 'SHA256:abc' }),
  ftps: endpoint({ host: 'files.example.test', port: 21, encryption: 'Require explicit FTP over TLS' }),
  webdav: endpoint({ url: 'https://files.example.test/dav/' }),
}

describe('connect page', () => {
  it('shows each protocol the user has with copy fields', async () => {
    mockApi({ ...sessionHandler(), 'GET /account/connection-info': () => info })
    renderAt('/account/connect')
    expect(await screen.findByRole('heading', { name: 'Windows File Explorer' })).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'macOS Finder' })).toBeInTheDocument()
    const sftp = screen.getByRole('heading', { name: 'WinSCP or FileZilla' }).closest('section')!
    expect(within(sftp).getByText('2022')).toBeInTheDocument()
    expect(within(sftp).getByRole('button', { name: 'Copy host key fingerprint' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Copy username' })).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'FTPS' })).toBeInTheDocument()
  })

  it('warns that Windows needs HTTPS when the drive address is plain http, and mentions the 50 MB limit', async () => {
    mockApi({ ...sessionHandler(), 'GET /account/connection-info': () => ({ ...info, webdav: endpoint({ url: 'http://192.168.1.50/dav' }) }) })
    renderAt('/account/connect')
    const win = (await screen.findByRole('heading', { name: 'Windows File Explorer' })).closest('section')!
    expect(within(win).getByText(/Windows only connects a drive over HTTPS/)).toBeInTheDocument()
    expect(within(win).getByText(/up to 50 MB/)).toBeInTheDocument()
  })

  it('does not warn about HTTPS when the drive address is https', async () => {
    mockApi({ ...sessionHandler(), 'GET /account/connection-info': () => info })
    renderAt('/account/connect')
    const win = (await screen.findByRole('heading', { name: 'Windows File Explorer' })).closest('section')!
    expect(within(win).queryByText(/Windows only connects a drive over HTTPS/)).toBeNull()
  })

  it('hides protocols the user does not have', async () => {
    mockApi({ ...sessionHandler({ user: { allowed_protocols: ['webdav'] } }), 'GET /account/connection-info': () => info })
    renderAt('/account/connect')
    expect(await screen.findByRole('heading', { name: 'Windows File Explorer' })).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: 'WinSCP or FileZilla' })).not.toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: 'FTPS' })).not.toBeInTheDocument()
  })

  it('shows an empty state when no protocol is available', async () => {
    mockApi({ ...sessionHandler({ user: { allowed_protocols: [] } }), 'GET /account/connection-info': () => info })
    renderAt('/account/connect')
    expect(await screen.findByText('No drive or FTP access')).toBeInTheDocument()
  })

  it('shows an error with retry', async () => {
    mockApi({ ...sessionHandler(), 'GET /account/connection-info': () => json({ status: 500, code: 'internal' }, 500) })
    renderAt('/account/connect')
    expect(await screen.findByRole('button', { name: 'Try again' }, { timeout: 5000 })).toBeInTheDocument()
  })
})
