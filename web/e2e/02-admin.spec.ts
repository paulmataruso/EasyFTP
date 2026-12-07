// SPDX-License-Identifier: AGPL-3.0-only

import { test, expect, loginAdmin, login, readState, writeState, inviteLink, CLIENT_PASSWORD, confirmPassword, signOut } from './helpers'

test.describe.configure({ mode: 'serial' })

test('admin creates a client, a project, and the client master is invited', async ({ page, watch }) => {
  // Step-up auth: the first grant attempt answers 403 reauth_required, then the password prompt retries it.
  watch.expect('403 /grants')
  const runId = Date.now().toString(36)
  const clientName = `Acme ${runId}`
  const projectName = `Apollo ${runId}`
  const userEmail = `master-${runId}@example.test`
  writeState({ runId, clientName, projectName, userEmail, userName: `Maria ${runId}` })

  await loginAdmin(page)

  await page.getByRole('link', { name: 'Clients' }).click()
  await page.getByRole('button', { name: 'New client' }).click()
  const dlg = page.getByRole('dialog', { name: 'New client' })
  await dlg.getByLabel('Client name').fill(clientName)
  await dlg.getByLabel('Master name').fill(`Maria ${runId}`)
  await dlg.getByLabel('Master email').fill(userEmail)
  await dlg.getByRole('button', { name: /create client/i }).click()
  await expect(page.getByRole('dialog')).toBeHidden()
  await expect(page.getByText(clientName).first()).toBeVisible()

  await page.getByRole('navigation', { name: 'Workspace' }).waitFor()
  await page.getByRole('link', { name: 'Projects', exact: true }).click()
  await page.getByRole('button', { name: 'New project' }).click()
  const pd = page.getByRole('dialog', { name: 'New project' })
  await pd.getByLabel('Project name').fill(projectName)
  await pd.getByLabel('Project code').fill(`AP-${runId}`.toUpperCase())
  await pd.getByLabel('Primary client').selectOption({ label: clientName })
  await pd.getByRole('button', { name: 'Create project' }).click()
  await expect(page.getByRole('dialog')).toBeHidden()
  await expect(page.getByText(projectName).first()).toBeVisible()

  // Access comes only from grants: give the client full access, with sharing allowed.
  await page.getByRole('link', { name: projectName }).click()
  await page.getByRole('button', { name: 'Grant access' }).click()
  const gd = page.getByRole('dialog', { name: 'Grant access' })
  await gd.getByLabel('Client', { exact: true }).selectOption({ label: clientName })
  await gd.getByLabel('Can share links').check()
  await gd.getByRole('button', { name: 'Grant access' }).click()
  await confirmPassword(page)
  await expect(page.getByRole('dialog')).toBeHidden()
  await expect(page.getByRole('region', { name: 'Client access' }).getByText(clientName)).toBeVisible()
})

test('the invited client master sets a password in the browser and signs in', async ({ page }) => {
  const st = readState()
  const link = inviteLink(st.userEmail!)
  await page.goto(link)
  await expect(page.getByRole('heading', { name: 'Create your account' })).toBeVisible()
  await expect(page.getByLabel('Email')).toHaveValue(st.userEmail!)
  await page.getByLabel('Password', { exact: true }).fill(CLIENT_PASSWORD)
  await page.getByLabel('Confirm password').fill(CLIENT_PASSWORD)
  await page.getByRole('button', { name: /create account|continue|set password/i }).click()
  // After accepting, the app either signs in directly or sends the user to the login form.
  await page.waitForURL((u) => !u.pathname.startsWith('/invite'))
  if (/\/login/.test(page.url())) await login(page, st.userEmail!, CLIENT_PASSWORD)
  await expect(page.getByRole('navigation', { name: 'Workspace' })).toBeVisible()
  // Not an admin: no encryption banner, no Administration group.
  await expect(page.getByText('Encryption is off')).toHaveCount(0)
  await expect(page.getByText('Administration')).toHaveCount(0)
  await signOut(page)
})
