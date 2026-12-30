// SPDX-License-Identifier: AGPL-3.0-only

import { test, expect, loginAdmin, confirmPassword, SHOTS } from './helpers'
import fs from 'node:fs'

// The published colour is adjusted for contrast with white text, so check the hue rather than the exact value.
function expectOrange(rgb: string) {
  const [r, g, b] = rgb.match(/\d+/g)!.map(Number)
  expect(r!, rgb).toBeGreaterThan(150)
  expect(b!, rgb).toBeLessThan(60)
  expect(g!, rgb).toBeLessThan(r!)
}

const LOGO = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 400 100" width="400" height="100"><rect width="400" height="100" rx="12" fill="#e8590c"/><text x="200" y="62" text-anchor="middle" font-family="sans-serif" font-size="40" fill="#fff">AcceptCo</text></svg>`

test('branding: upload a logo and change the brand colour; both show on the login page and in the shell', async ({ page, browser, watch }) => {
  watch.expect('403 /branding', '403 /admin')
  fs.mkdirSync('test-results/fixtures', { recursive: true })
  fs.writeFileSync('test-results/fixtures/logo.svg', LOGO)
  await loginAdmin(page)
  await page.getByRole('link', { name: 'Branding' }).click()
  await expect(page.getByRole('heading', { name: /Branding/ }).first()).toBeVisible()
  await page.screenshot({ path: `${SHOTS}/branding.png` })

  await page.getByLabel('Company name').fill('AcceptCo')
  await page.getByLabel('Logo for light backgrounds file').setInputFiles('test-results/fixtures/logo.svg')
  await confirmPassword(page)
  // Alternate between two oranges so a re-run still has a change to save.
  const colour = page.getByLabel('Colour', { exact: true })
  await colour.fill((await colour.inputValue()).toUpperCase() === '#E8590C' ? '#D9480F' : '#E8590C')
  await page.getByRole('button', { name: 'Save draft' }).click()
  await confirmPassword(page)
  await page.getByRole('button', { name: 'Publish', exact: true }).click()
  await page.getByRole('dialog', { name: 'Publish branding?' }).getByRole('button', { name: 'Publish' }).click()
  await confirmPassword(page)
  await expect(page.getByText(/Published|published/).first()).toBeVisible()
  await page.screenshot({ path: `${SHOTS}/branding-published.png` })

  // The shell picks the new logo and colour up after a reload.
  await page.goto('/')
  const shellLogo = page.locator('.sidebar__brand img:visible')
  await expect(shellLogo).toHaveAttribute('src', /\/api\/v1\/branding|assets|logo/)
  await expect(shellLogo).not.toHaveAttribute('src', '/wordmark.svg')
  const primary = await page.getByRole('button', { name: 'New' }).first().evaluate((el) => getComputedStyle(el).backgroundColor)
  expectOrange(primary)
  await page.screenshot({ path: `${SHOTS}/shell-branded.png` })

  // A header wordmark replaces the logo in the shell only; removing it restores the fallback.
  const wordmarkSlot = 'Header wordmark for light backgrounds'
  await page.getByRole('link', { name: 'Branding' }).click()
  await page.getByLabel(`${wordmarkSlot} file`).setInputFiles('test-results/fixtures/logo.svg')
  await confirmPassword(page)
  await page.getByRole('button', { name: 'Publish', exact: true }).click()
  await page.getByRole('dialog', { name: 'Publish branding?' }).getByRole('button', { name: 'Publish' }).click()
  await confirmPassword(page)
  await expect(shellLogo).toHaveAttribute('src', /assets\/wordmark\?/)
  await page.getByRole('button', { name: `Remove ${wordmarkSlot}` }).click()
  await confirmPassword(page)
  await page.getByRole('button', { name: 'Publish', exact: true }).click()
  await page.getByRole('dialog', { name: 'Publish branding?' }).getByRole('button', { name: 'Publish' }).click()
  await confirmPassword(page)
  await expect(shellLogo).toHaveAttribute('src', /assets\/logo\?/)

  // The login page, in a fresh context: same logo, brand colour, no heading, no help text.
  const ctx = await browser.newContext()
  const pub = await ctx.newPage()
  await pub.goto('/login')
  const logo = pub.locator('.auth__logo img:visible')
  await expect(logo).toBeVisible()
  await expect(logo).not.toHaveAttribute('src', '/logo.svg')
  await expect.poll(() => logo.evaluate((i: HTMLImageElement) => i.naturalWidth)).toBeGreaterThan(0)
  const btn = await pub.getByRole('button', { name: 'Sign in' }).evaluate((el) => getComputedStyle(el).backgroundColor)
  expectOrange(btn)
  await pub.screenshot({ path: `${SHOTS}/login-branded.png` })
  await ctx.close()
})
