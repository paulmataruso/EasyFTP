// SPDX-License-Identifier: AGPL-3.0-only

import { test, expect, loginAdmin, confirmPassword, SHOTS } from './helpers'

test('audit viewer: filter, verify now, export', async ({ page, watch }) => {
  // Verify and export are step-up actions: the first call answers 403 reauth_required, then the password prompt retries.
  watch.expect('403 /audit')
  await loginAdmin(page)
  await page.getByRole('link', { name: 'Audit log' }).click()
  await expect(page.getByRole('heading', { name: 'Audit log' })).toBeVisible()
  const table = page.getByRole('table', { name: 'Audit events' })
  await expect(table.getByRole('row').nth(1)).toBeVisible()
  const before = await table.getByRole('row').count()
  expect(before).toBeGreaterThan(3)
  await page.screenshot({ path: `${SHOTS}/audit.png` })

  // Filter by outcome, then by text.
  await page.getByRole('group', { name: 'Filters' }).getByRole('button', { name: /Outcome/ }).click()
  await page.getByRole('menuitemradio', { name: 'Denied' }).or(page.getByRole('menuitem', { name: 'Denied' })).click()
  await expect(page.getByRole('group', { name: 'Filters' }).getByRole('button', { name: /Outcome.*Denied/ })).toBeVisible()
  await page.getByRole('group', { name: 'Filters' }).getByRole('button', { name: /Outcome/ }).click()
  await page.getByRole('menuitemradio', { name: /Any outcome|All/ }).or(page.getByRole('menuitem', { name: /Any outcome|All/ })).first().click()
  await page.getByLabel('Search audit log').fill('zzz-no-such-file')
  await expect(page.getByText('No events match')).toBeVisible()
  await page.getByLabel('Search audit log').fill('')
  await expect(table.getByRole('row').nth(1)).toBeVisible()

  // Verify now completes within about 30 seconds.
  await page.getByRole('button', { name: 'Verify now' }).click()
  await confirmPassword(page)
  await expect(page.getByText('Chain verified').first()).toBeVisible({ timeout: 30_000 })
  await expect(page.getByRole('button', { name: 'Verify now' })).toBeEnabled({ timeout: 30_000 })
  await page.screenshot({ path: `${SHOTS}/audit-verified.png` })

  // Export CSV.
  await page.getByRole('button', { name: 'Export' }).click()
  const dl = page.waitForEvent('download', { timeout: 30_000 })
  await page.getByRole('menuitem', { name: 'CSV' }).click()
  await confirmPassword(page)
  const d = await dl
  expect(d.suggestedFilename()).toMatch(/\.csv$/)
})
