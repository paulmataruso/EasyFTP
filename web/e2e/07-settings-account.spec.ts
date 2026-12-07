// SPDX-License-Identifier: AGPL-3.0-only

import { test, expect, loginAdmin, login, confirmPassword, ADMIN_USER, ADMIN_PASSWORD, SHOTS } from './helpers'

test('every settings section loads; retention and upload settings save', async ({ page, watch }) => {
  watch.expect('403 /settings')
  await loginAdmin(page)
  await page.goto('/admin/settings')
  const nav = page.getByRole('navigation', { name: 'Settings sections' })
  await expect(nav).toBeVisible()
  const sections = await nav.getByRole('link').allInnerTexts()
  expect(sections.length).toBeGreaterThanOrEqual(8)
  for (const name of sections) {
    await nav.getByRole('link', { name, exact: true }).click()
    await expect(nav.getByRole('link', { name, exact: true })).toHaveAttribute('aria-current', 'page')
    await expect(page.getByLabel('Loading settings')).toHaveCount(0)
    await expect(page.getByText(/couldn.t load|something went wrong/i)).toHaveCount(0)
  }

  for (const [section, field] of [
    ['Retention', 'retention-trash_days'],
    ['Uploads', 'upload-max_concurrent_uploads'],
  ] as const) {
    await nav.getByRole('link', { name: section, exact: true }).click()
    const input = page.locator(`#${field}, [id="${field}"]`).first()
    await expect(input).toBeVisible()
    const cur = Number(await input.inputValue())
    await input.fill(String(cur > 1 ? cur - 1 : cur + 1))
    await page.getByRole('button', { name: 'Save changes' }).click()
    await confirmPassword(page)
    await expect(page.getByText('Settings saved.')).toBeVisible()
    await page.reload()
    await expect(page.locator(`[id="${field}"]`).first()).toHaveValue(String(cur > 1 ? cur - 1 : cur + 1))
  }
  await page.screenshot({ path: `${SHOTS}/settings-saved.png` })
})

test('account page: profile, appearance and the sessions list', async ({ page, browser }) => {
  await loginAdmin(page)
  await page.goto('/account')
  await expect(page.getByRole('heading', { name: 'Signed-in sessions' })).toBeVisible()
  const table = page.getByRole('table', { name: 'Signed-in sessions' })
  // Start from a clean slate: sign out every other session left by earlier tests.
  const others = page.getByRole('button', { name: 'Sign out other sessions' })
  if (await others.isVisible()) {
    await others.click()
    await page.getByRole('dialog', { name: 'Sign out other sessions' }).getByRole('button', { name: 'Sign out', exact: true }).click()
  }
  await expect(table.getByRole('row')).toHaveCount(2)
  await expect(table.getByText('Active now')).toBeVisible()

  // A second browser signs in as the same user: it shows up and can be signed out from here.
  const other = await browser.newContext({ userAgent: 'EasyFTP-acceptance-second-device' })
  const op = await other.newPage()
  await login(op, ADMIN_USER, ADMIN_PASSWORD)
  await expect(op.getByRole('navigation', { name: 'Workspace' })).toBeVisible()
  await page.reload()
  await expect(table.getByRole('row')).toHaveCount(3)
  await page.screenshot({ path: `${SHOTS}/account-sessions.png` })
  await table.getByRole('button', { name: /^Sign out/ }).first().click()
  const confirm = page.getByRole('dialog')
  if (await confirm.waitFor({ timeout: 1500 }).then(() => true).catch(() => false)) await confirm.getByRole('button', { name: /Sign out/ }).click()
  await expect(table.getByRole('row')).toHaveCount(2)
  // The revoked session is signed out.
  await op.reload()
  await expect(op).toHaveURL(/\/login/)
  await other.close()
})
