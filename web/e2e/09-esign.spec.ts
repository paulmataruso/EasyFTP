// SPDX-License-Identifier: AGPL-3.0-only

// PDF signing: the owner places a box and sends the request (needs report.pdf from
// 03-files and working outgoing email), and the public signing page renders.
import { test, expect, login, readState, CLIENT_PASSWORD, SHOTS } from './helpers'
import { makePdf } from './fixtures'

test('send a PDF for signature', async ({ page }) => {
  const st = readState()
  await login(page, st.userEmail!, CLIENT_PASSWORD)
  await page.getByRole('navigation', { name: 'Workspace' }).getByRole('link', { name: st.projectName! }).click()
  await page.getByRole('link', { name: 'report.pdf' }).click()
  await page.getByRole('button', { name: 'Get Signature' }).click()

  const overlay = page.getByRole('group', { name: 'Draw the signature box on page 1' })
  const r = (await overlay.boundingBox())!
  await page.mouse.move(r.x + r.width * 0.2, r.y + r.height * 0.6)
  await page.mouse.down()
  await page.mouse.move(r.x + r.width * 0.5, r.y + r.height * 0.7)
  await page.mouse.up()
  await page.getByRole('button', { name: 'Continue' }).click()
  await page.getByLabel("Signer's email address").fill('signer@example.test')
  const sent = page.waitForRequest((q) => q.method() === 'POST' && q.url().endsWith('/signature-requests'))
  await page.getByRole('button', { name: 'Send for signature' }).click()
  const body = (await sent).postDataJSON() as { field: { page: number; x: number; w: number } }
  expect(body.field.page).toBe(1)
  expect(body.field.x).toBeCloseTo(0.2, 1)
  expect(body.field.w).toBeCloseTo(0.3, 1)
  await expect(page.getByText(/Signing link emailed to/)).toBeVisible()
})

test('public signing page renders the document from a link', async ({ page }) => {
  await page.route('**/api/v1/sign/demo', (route) =>
    route.fulfill({
      json: {
        signer_email: 'signer@example.test',
        document_title: 'report.pdf',
        field: { page: 1, x: 0.2, y: 0.6, w: 0.3, h: 0.1 },
        status: 'viewed',
        expires_at: '2036-01-01T00:00:00Z',
        sender_name: 'Marcus Lee',
        company_name: 'Northgate Construction',
      },
    }),
  )
  await page.route('**/api/v1/sign/demo/document', (route) => route.fulfill({ contentType: 'application/pdf', body: Buffer.from(makePdf()) }))
  await page.goto('/sign/demo')
  await expect(page.getByRole('heading', { name: 'report.pdf' })).toBeVisible()
  await expect(page.getByRole('group', { name: 'Page 1 of 1' }).locator('canvas')).toBeVisible()
  await expect(page.getByRole('img', { name: 'Your signature goes here' })).toBeVisible()
  await expect(page.getByRole('navigation')).toHaveCount(0)
  await page.screenshot({ path: `${SHOTS}/sign-page.png`, fullPage: true })
})
