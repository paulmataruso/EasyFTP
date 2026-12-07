// SPDX-License-Identifier: AGPL-3.0-only

import { test, expect, login, ADMIN_USER, ADMIN_INITIAL, ADMIN_PASSWORD, signOut, loginAdmin, SHOTS } from './helpers'

test('login page follows the owner design decisions', async ({ page }) => {
  await page.goto('/login')
  await expect(page.getByRole('button', { name: 'Sign in' })).toBeVisible()
  // No visible heading, subtitle or help paragraph; the logo spans the form width.
  for (const h of await page.getByRole('heading').all()) await expect(h).toHaveClass(/visually-hidden/)
  await expect(page.getByText(/need help|contact your administrator/i)).toHaveCount(0)
  const logo = page.locator('.auth__logo img:visible')
  await expect(logo).toBeVisible()
  const form = await page.locator('.auth__form').boundingBox()
  const box = await logo.boundingBox()
  expect(Math.abs(box!.width - form!.width)).toBeLessThan(2)
  // The default lockup carries the tagline.
  const svg = await (await page.request.get(await logo.getAttribute('src') as string)).text()
  expect(svg).toContain('Secure File Sharing')
  // HTTP banner is admin only: nothing on the login page.
  await expect(page.getByText('Encryption is off')).toHaveCount(0)
})

test('wrong password shows the error', async ({ page, watch }) => {
  watch.expect('401 /auth/login')
  await login(page, ADMIN_USER, 'definitely-wrong-password')
  await expect(page.getByRole('alert')).toContainText("didn't work")
  await expect(page).toHaveURL(/\/login/)
})

test('empty form is validated client side', async ({ page }) => {
  await page.goto('/login')
  await page.getByRole('button', { name: 'Sign in' }).click()
  await expect(page.getByText('Enter your email or username.')).toBeVisible()
  await expect(page.getByText('Enter your password.')).toBeVisible()
})

test('forced password change, logout and login', async ({ page, watch }) => {
  // Fresh stack: the admin signs in with the initial password. If a change is forced, complete it.
  const res = page.waitForResponse((r) => r.url().includes('/auth/login'))
  await login(page, ADMIN_USER, ADMIN_INITIAL)
  const status = (await res).status()
  if (status === 401) {
    watch.expect('401 /auth/login')
    await loginAdmin(page)
  } else if (/password-required/.test(page.url()) || (await page.waitForURL(/password-required|\/$/).then(() => page.url()).catch(() => '')).includes('password-required')) {
    await expect(page.getByRole('heading', { name: 'Choose a new password' })).toBeVisible()
    // No nav, no insecure banner noise while the change is pending: nothing but the form.
    await expect(page.getByRole('navigation', { name: 'Workspace' })).toHaveCount(0)
    await page.screenshot({ path: `${SHOTS}/password-required.png` })
    await page.getByLabel('Current password').fill(ADMIN_INITIAL)
    await page.getByLabel('New password', { exact: true }).fill(ADMIN_PASSWORD)
    await page.getByLabel('Confirm new password').fill(ADMIN_PASSWORD)
    await page.getByRole('button', { name: 'Change password and continue' }).click()
    await expect(page.getByRole('navigation', { name: 'Workspace' })).toBeVisible()
  } else {
    // Bootstrapped with the explicit insecure override: no forced change; the initial password is the working one.
    await expect(page.getByRole('navigation', { name: 'Workspace' })).toBeVisible()
  }
  await expect(page.getByText('Encryption is off')).toBeVisible()
  await signOut(page)
  await page.goto('/')
  await expect(page).toHaveURL(/\/login/)
})
