// SPDX-License-Identifier: AGPL-3.0-only

import { test, expect, login, readState, writeState, confirmPassword, CLIENT_PASSWORD, SHOTS } from './helpers'
import fs from 'node:fs'

const SHARE_PASSWORD = 'Share-Secret-Lantern-2026'

test('create a share link from the file browser, unlock it in a fresh browser and download', async ({ page, browser, watch }) => {
  // Step-up auth may answer 403 reauth_required once before the password prompt; the public gate answers 4xx on a wrong password.
  watch.expect('403 /shares', '401 /unlock', '403 /unlock', '404 /unlock')
  const st = readState()
  await login(page, st.userEmail!, CLIENT_PASSWORD)
  await page.getByRole('link', { name: st.projectName! }).first().click()
  await expect(page).toHaveURL(/\/files/)

  await page.getByRole('button', { name: 'More actions for photo.png' }).click()
  await page.getByRole('menuitem', { name: 'Share link', exact: true }).click()
  const dlg = page.getByRole('dialog', { name: 'Create share link' })
  await dlg.getByLabel('Require a password').check()
  await dlg.getByLabel('Password', { exact: true }).fill(SHARE_PASSWORD)
  await dlg.getByRole('button', { name: 'Create link' }).click()
  await confirmPassword(page, CLIENT_PASSWORD)
  const link = dlg.locator('.copy-field > span').first()
  await expect(link).toContainText('/s/')
  const url = (await link.innerText()).trim()
  await page.screenshot({ path: `${SHOTS}/share-created.png` })
  await dlg.getByRole('button', { name: 'Done' }).click()
  writeState({ shareUrl: url, sharePassword: SHARE_PASSWORD })

  // A fresh browser context has no session: the recipient only has the link and the password.
  const ctx = await browser.newContext({ acceptDownloads: true, baseURL: new URL(url).origin })
  const pub = await ctx.newPage()
  const problems: string[] = []
  pub.on('pageerror', (e) => problems.push(e.message))
  pub.on('console', (m) => m.type() === 'error' && !/Failed to load resource/.test(m.text()) && problems.push(m.text()))
  await pub.goto(new URL(url).pathname)
  await expect(pub.getByText(/This link is protected/)).toBeVisible()
  await pub.screenshot({ path: `${SHOTS}/share-gate.png` })
  await pub.getByLabel('Password', { exact: true }).fill('not-the-password')
  await pub.getByRole('button', { name: 'Continue' }).click()
  await expect(pub.getByText(/That password didn.t work/)).toBeVisible()
  await pub.getByLabel('Password', { exact: true }).fill(SHARE_PASSWORD)
  await pub.getByRole('button', { name: 'Continue' }).click()
  await expect(pub.getByRole('heading', { name: 'photo.png' })).toBeVisible()
  await pub.screenshot({ path: `${SHOTS}/share-public.png` })
  const dl = pub.waitForEvent('download')
  await pub.getByRole('link', { name: /download/i }).or(pub.getByRole('button', { name: /download/i })).first().click()
  const d = await dl
  expect(d.suggestedFilename()).toBe('photo.png')
  const buf = fs.readFileSync((await d.path())!)
  expect(buf.subarray(1, 4).toString()).toBe('PNG')
  expect(problems).toEqual([])
  await ctx.close()
})
