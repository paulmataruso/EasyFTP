// SPDX-License-Identifier: AGPL-3.0-only

import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'
import { adminSession, mockApi, problem, renderAt, staffSession } from '../../test/helpers'

const protocols = {
  section: 'protocols',
  version: 3,
  sftp: { enabled: true, port: 2022, host_key_fingerprint: 'SHA256:abc' },
  ftps: { enabled: true, port: 21, passive_port_min: 50000, passive_port_max: 50100 },
  ftp: { enabled: false, port: 2121 },
  webdav: { enabled: true, url: 'https://files.example/dav/' },
}
const transport = { section: 'transport', version: 5, tls_mode: 'acme', public_url: 'https://files.example', pending_apply: true }
const status = { tls_mode: 'acme', public_url: 'https://files.example', insecure_transport: false, certificate: { valid: true, not_after: '2027-02-26T00:00:00Z', auto_renew: true } }

function routes(extra: Record<string, unknown> = {}) {
  return {
    'GET /admin/settings/protocols': { body: protocols },
    'GET /admin/settings/transport': { body: transport },
    'GET /admin/transport/status': { body: status },
    ...extra,
  } as never
}

async function toggleFtp() {
  const user = userEvent.setup()
  await user.click(await screen.findByRole('switch', { name: 'Plain FTP' }))
  return user
}

describe('Settings', () => {
  it('redirects to protocols and shows the pending apply notice', async () => {
    mockApi(adminSession(), routes())
    renderAt('/admin/settings')
    expect(await screen.findByText('Protocols and transport', { selector: 'a' })).toBeInTheDocument()
    expect(await screen.findByText(/not applied yet/)).toBeInTheDocument()
    expect(screen.getByText('easyftp apply')).toBeInTheDocument()
    expect(screen.getByRole('switch', { name: 'Plain FTP' })).not.toBeChecked()
  })

  it('saves protocols with the version that was read', async () => {
    const calls = mockApi(adminSession(), routes({ 'PUT /admin/settings/protocols': { body: { ...protocols, version: 4, ftp: { enabled: true, port: 2121 } } } }))
    renderAt('/admin/settings/protocols')
    const user = await toggleFtp()
    expect(screen.getByText(/Plain FTP is on/)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
    const put = calls.find((c) => c.method === 'PUT')!
    expect((put.body as { version: number; ftp: { enabled: boolean } }).version).toBe(3)
    expect((put.body as { ftp: { enabled: boolean } }).ftp.enabled).toBe(true)
    expect(await screen.findByText('Settings saved.')).toBeInTheDocument()
  })

  it('asks for the password on reauth_required and retries', async () => {
    let n = 0
    const calls = mockApi(
      adminSession(),
      routes({
        'PUT /admin/settings/protocols': () => (n++ === 0 ? problem(403, 'reauth_required') : { body: { ...protocols, version: 4 } }),
        'POST /auth/reauth': { body: adminSession() },
      }),
    )
    renderAt('/admin/settings/protocols')
    const user = await toggleFtp()
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    await user.type(await screen.findByLabelText('Your password'), 'secret')
    await user.click(screen.getByRole('button', { name: 'Confirm' }))
    await waitFor(() => expect(calls.filter((c) => c.method === 'PUT')).toHaveLength(2))
    expect(calls.some((c) => c.path === '/auth/reauth')).toBe(true)
  })

  it('offers a reload on version_conflict', async () => {
    const calls = mockApi(adminSession(), routes({ 'PUT /admin/settings/protocols': problem(409, 'version_conflict') }))
    renderAt('/admin/settings/protocols')
    const user = await toggleFtp()
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    expect(await screen.findByText(/changed while you were editing/)).toBeInTheDocument()
    const before = calls.filter((c) => c.path === '/admin/settings/protocols' && c.method === 'GET').length
    await user.click(screen.getByRole('button', { name: 'Reload' }))
    await waitFor(() => expect(calls.filter((c) => c.path === '/admin/settings/protocols' && c.method === 'GET').length).toBeGreaterThan(before))
    await waitFor(() => expect(screen.queryByText(/changed while you were editing/)).toBeNull())
  })

  it('shows an error with retry when a section fails to load', async () => {
    mockApi(adminSession(), routes({ 'GET /admin/settings/protocols': problem(422, 'bad', 'Could not load') }))
    renderAt('/admin/settings/protocols')
    expect(await screen.findByText('Could not load')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Try again' })).toBeInTheDocument()
  })

  it('never echoes the SMTP password and sends one only when typed', async () => {
    const email = { section: 'email', version: 1, enabled: true, smtp_host: 'smtp.example', smtp_port: 587, smtp_security: 'starttls', smtp_username: 'mailer', smtp_password_set: true, from_address: 'files@example' }
    const calls = mockApi(staffSession(['settings.manage']), {
      'GET /admin/settings/email': { body: email },
      'PUT /admin/settings/email': { body: { ...email, version: 2 } },
    })
    renderAt('/admin/settings/email')
    const pw = await screen.findByLabelText('Password')
    expect(pw).toHaveValue('')
    expect(pw).toHaveAttribute('placeholder', 'Password is set')
    const user = userEvent.setup()
    await user.type(pw, 'hunter2')
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
    expect((calls.find((c) => c.method === 'PUT')!.body as { smtp_password: string }).smtp_password).toBe('hunter2')
  })

  it('shows only the sections the session may use', async () => {
    mockApi(staffSession(['settings.manage']), { 'GET /admin/settings/sharing': { body: { section: 'sharing', version: 1, enabled: true } } })
    renderAt('/admin/settings/sharing')
    expect(await screen.findByRole('switch', { name: 'Share links' })).toBeChecked()
    expect(screen.queryByRole('link', { name: 'Protocols and transport' })).toBeNull()
    expect(screen.getByRole('link', { name: 'Email' })).toBeInTheDocument()
  })

  it('gives staff without a settings capability the not-found page', async () => {
    mockApi(staffSession(['projects.view_all']), routes())
    renderAt('/admin/settings/protocols')
    expect(await screen.findByText("This page isn't available")).toBeInTheDocument()
  })

  it('gives staff without protocols.manage the not-found page for protocols', async () => {
    mockApi(staffSession(['settings.manage']), routes())
    renderAt('/admin/settings/protocols')
    expect(await screen.findByText("This page isn't available")).toBeInTheDocument()
  })
})

describe('Settings save refreshes the session', () => {
  it('reloads session features after saving protocols', async () => {
    const calls = mockApi(adminSession(), routes({ 'PUT /admin/settings/protocols': { body: { ...protocols, version: 4, ftp: { enabled: true, port: 2121 } } } }))
    renderAt('/admin/settings/protocols')
    const user = await toggleFtp()
    const before = calls.filter((c) => c.path === '/auth/session').length
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    await waitFor(() => expect(calls.filter((c) => c.path === '/auth/session').length).toBeGreaterThan(before))
  })
})

describe('Settings validation', () => {
  const security = { section: 'security', version: 2, password_min_length: 14, breached_password_check: true, lockout: { threshold: 5, window_minutes: 15, duration_minutes: 15 } }
  const session = { section: 'session', version: 1, admin_idle_minutes: 30, admin_absolute_hours: 12, client_idle_hours: 8, client_absolute_days: 7 }
  const secRoutes = (extra: Record<string, unknown> = {}) => ({ 'GET /admin/settings/security': { body: security }, 'GET /admin/settings/session': { body: session }, ...extra }) as never

  it('shows each server error under its own setting', async () => {
    mockApi(
      staffSession(['security.manage']),
      secRoutes({
        'PUT /admin/settings/security': {
          status: 400,
          body: { type: 'about:blank', title: 'Bad Request', status: 400, code: 'validation_failed', errors: [{ field: 'lockout.window_minutes', code: 'out_of_range', message: 'must be between 1 and 1440' }] },
        },
      }),
    )
    renderAt('/admin/settings/security')
    const user = userEvent.setup()
    const input = await screen.findByLabelText('Count failed attempts over')
    await user.clear(input)
    await user.type(input, '5000')
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    const msg = await screen.findByText('must be between 1 and 1440')
    expect(msg.closest('.form-row')).toHaveTextContent('Count failed attempts over')
    expect(screen.getByText(/These settings were not saved/)).toBeInTheDocument()
  })

  it('puts the server limits on number inputs', async () => {
    mockApi(staffSession(['security.manage']), secRoutes())
    renderAt('/admin/settings/security')
    const pw = await screen.findByLabelText('Minimum password length')
    expect(pw).toHaveAttribute('min', '12')
    expect(pw).toHaveAttribute('max', '128')
    expect(screen.getByLabelText('Company staff, idle timeout')).toHaveAttribute('min', '5')
    expect(screen.getByLabelText('Company staff, idle timeout')).toHaveAttribute('max', '1440')
  })

  it('does not turn an empty number into 0 and refuses to save it', async () => {
    const calls = mockApi(staffSession(['security.manage']), secRoutes({ 'PUT /admin/settings/security': { body: security } }))
    renderAt('/admin/settings/security')
    const user = userEvent.setup()
    const input = await screen.findByLabelText('Minimum password length')
    await user.clear(input)
    expect(input).toHaveValue(null)
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    expect(await screen.findByText('Enter a number.')).toBeInTheDocument()
    expect(calls.some((c) => c.method === 'PUT')).toBe(false)
  })
})

describe('Address rules', { timeout: 15000 }, () => {
  const security = { section: 'security', version: 2, password_min_length: 14, lockout: { threshold: 5, window_minutes: 15, duration_minutes: 15 }, admin_area_ip_allowlist_enabled: true }
  const session = { section: 'session', version: 1, admin_idle_minutes: 30, admin_absolute_hours: 12, client_idle_hours: 8, client_absolute_days: 7 }
  const rule = { id: 'r1', cidr: '203.0.113.0/24', action: 'allow', scope: 'admin_web', note: 'Office', created_at: '2026-12-01T00:00:00Z' }
  const setup = (extra: Record<string, unknown> = {}) =>
    mockApi(staffSession(['security.manage']), {
      'GET /admin/settings/security': { body: security },
      'GET /admin/settings/session': { body: session },
      'GET /admin/ip-rules': { body: { items: [rule] } },
      ...extra,
    } as never)

  it('lists the rules with plain-language help', async () => {
    setup()
    renderAt('/admin/settings/security')
    expect(await screen.findByText('203.0.113.0/24')).toBeInTheDocument()
    expect(screen.getByText('Office')).toBeInTheDocument()
    expect(screen.getByText(/If there are no allow rules, only blocked addresses are refused/)).toBeInTheDocument()
  })

  it('adds a rule', async () => {
    const calls = setup({ 'POST /admin/ip-rules': { status: 201, body: { ...rule, id: 'r2', cidr: '198.51.100.7', action: 'deny' } } })
    renderAt('/admin/settings/security')
    const user = userEvent.setup()
    await user.type(await screen.findByLabelText('Address or range'), '198.51.100.7')
    await user.selectOptions(screen.getByLabelText('Rule'), 'deny')
    await user.selectOptions(screen.getByLabelText('Applies to'), 'protocols')
    await user.click(screen.getByRole('button', { name: 'Add rule' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path === '/admin/ip-rules')).toBe(true))
    expect(calls.find((c) => c.method === 'POST')!.body).toMatchObject({ cidr: '198.51.100.7', action: 'deny', scope: 'protocols' })
  })

  it('removes a rule', async () => {
    const calls = setup({ 'DELETE /admin/ip-rules/r1': { status: 204 } })
    renderAt('/admin/settings/security')
    await userEvent.click(await screen.findByRole('button', { name: 'Remove rule for 203.0.113.0/24' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'DELETE' && c.path === '/admin/ip-rules/r1')).toBe(true))
  })

  it('explains when a change would lock the caller out', async () => {
    setup({ 'POST /admin/ip-rules': problem(409, 'would_lock_out_caller', 'Your address 192.0.2.5 would be blocked.') })
    renderAt('/admin/settings/security')
    const user = userEvent.setup()
    await user.type(await screen.findByLabelText('Address or range'), '10.0.0.0/8')
    await user.click(screen.getByRole('button', { name: 'Add rule' }))
    expect(await screen.findByText(/lock you out of the admin area/)).toBeInTheDocument()
    expect(screen.getByText(/Your address 192.0.2.5 would be blocked/)).toBeInTheDocument()
  })
})

describe('Settings sizes and names', () => {
  it('enters the largest file in MB or GB and saves bytes', async () => {
    const upload = { section: 'upload', version: 2, max_file_bytes: 5_000_000_000, chunk_mib: 32, max_concurrent_uploads: 3, abandon_after_hours: 24, default_conflict: 'prompt', denied_extensions: [] }
    const calls = mockApi(adminSession(), { 'GET /admin/settings/upload': { body: upload }, 'PUT /admin/settings/upload': { body: { ...upload, version: 3 } } })
    renderAt('/admin/settings/upload')
    const user = userEvent.setup()
    const field = await screen.findByLabelText('Largest file')
    expect(field).toHaveValue(5)
    expect(screen.getByLabelText('Largest file unit')).toHaveValue('GB')
    await user.clear(field)
    await user.type(field, '2')
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
    expect((calls.find((c) => c.method === 'PUT')!.body as { max_file_bytes: number }).max_file_bytes).toBe(2_000_000_000)
  })

  it('saves who may create projects and the quota clients get, in GB', async () => {
    const storage = { section: 'storage', version: 2, disk_free_floor_percent: 5, protocol_copy_max_bytes: 5_000_000_000, allow_unversioned: false, trash_fail_mode: 'deny', clients_can_create_projects: true, client_project_quota_bytes: null }
    const calls = mockApi(adminSession(), { 'GET /admin/settings/storage': { body: storage }, 'PUT /admin/settings/storage': { body: { ...storage, version: 3 } } })
    renderAt('/admin/settings/storage')
    const user = userEvent.setup()
    expect(await screen.findByLabelText('Let client contacts create projects')).toBeChecked()
    const field = screen.getByLabelText('Storage limit for projects clients create')
    await user.type(field, '50')
    await user.selectOptions(screen.getByLabelText('Storage limit for projects clients create unit'), 'GB')
    await user.click(screen.getByLabelText('Let client contacts create projects'))
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
    const body = calls.find((c) => c.method === 'PUT')!.body as { client_project_quota_bytes: number; clients_can_create_projects: boolean }
    expect(body.client_project_quota_bytes).toBe(50_000_000_000)
    expect(body.clients_can_create_projects).toBe(false)
  })

  it('names the settings page "Audit settings" so it is not mistaken for the audit log', async () => {
    mockApi(adminSession(), { 'GET /admin/settings/audit': { body: { section: 'audit', version: 1, retention_years: 7, hot_retention_months: 12 } } })
    renderAt('/admin/settings/audit')
    const nav = await screen.findByRole('navigation', { name: 'Settings sections' })
    expect(within(nav).getByRole('link', { name: 'Audit settings' })).toBeInTheDocument()
    expect(within(nav).queryByRole('link', { name: 'Audit log' })).toBeNull()
  })

  it('shows the server reason when the test email is refused', async () => {
    const email = { section: 'email', version: 1, enabled: false, smtp_host: '', smtp_port: 587, smtp_security: 'starttls', smtp_username: '', smtp_password_set: false, from_address: '' }
    mockApi(adminSession(), { 'GET /admin/settings/email': { body: email }, 'POST /admin/settings/email/test': problem(409, 'email_not_configured', 'Email is not set up yet. Fill in the SMTP server and save first.') })
    renderAt('/admin/settings/email')
    const user = userEvent.setup()
    await user.type(await screen.findByLabelText('Send a test email to'), 'me@example.com')
    await user.click(screen.getByRole('button', { name: 'Send test' }))
    expect(await screen.findByText('Email is not set up yet. Fill in the SMTP server and save first.')).toBeInTheDocument()
  })
})
