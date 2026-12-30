// SPDX-License-Identifier: AGPL-3.0-only

import { test, expect, login, loginAdmin, signOut, readState, CLIENT_PASSWORD, SHOTS } from './helpers'
import { makePdf, makePng } from './fixtures'
import fs from 'node:fs'
import type { Page } from '@playwright/test'

test.describe.configure({ mode: 'serial' })

const rowOf = (page: Page, name: string) => page.getByRole('row').filter({ has: page.getByText(name, { exact: true }) })
const menuOf = async (page: Page, name: string, item: string) => {
  await page.getByRole('button', { name: `More actions for ${name}` }).click()
  await page.getByRole('menuitem', { name: item, exact: true }).click()
}

test.beforeEach(async ({ page }) => {
  const st = readState()
  await login(page, st.userEmail!, CLIENT_PASSWORD)
  await page.getByRole('navigation', { name: 'Workspace' }).waitFor()
  await page.getByRole('navigation', { name: 'Workspace' }).getByRole('link', { name: st.projectName! }).click().catch(() => {})
  if (!/\/files/.test(page.url())) await page.getByRole('link', { name: st.projectName! }).first().click()
  await expect(page).toHaveURL(/\/files/)
})

test('upload with the picker and by drag and drop; watch the queue complete', async ({ page }) => {
  const dir = 'test-results/fixtures'
  fs.mkdirSync(dir, { recursive: true })
  fs.writeFileSync(`${dir}/photo.png`, makePng())
  fs.writeFileSync(`${dir}/report.pdf`, makePdf())
  fs.writeFileSync(`${dir}/notes.txt`, 'Hello from the EasyFTP acceptance run.\nSecond line.\n')
  await page.locator('input[type=file][aria-label="Upload files"]').setInputFiles([`${dir}/photo.png`, `${dir}/report.pdf`])
  const queue = page.getByRole('region', { name: 'Uploads' })
  await expect(queue).toBeVisible()
  await expect(queue.locator('[data-status="done"]')).toHaveCount(2, { timeout: 60_000 })
  await page.screenshot({ path: `${SHOTS}/files-upload-done.png` })

  // Drag and drop a text file onto the file area.
  const data = await page.evaluateHandle(() => {
    const dt = new DataTransfer()
    dt.items.add(new File(['Hello from the EasyFTP acceptance run.\nSecond line.\n'], 'notes.txt', { type: 'text/plain' }))
    return dt
  })
  const target = page.locator('main, .content').first()
  await target.dispatchEvent('dragenter', { dataTransfer: data })
  await target.dispatchEvent('dragover', { dataTransfer: data })
  await target.dispatchEvent('drop', { dataTransfer: data })
  await expect(queue.locator('[data-status="done"]')).toHaveCount(3, { timeout: 60_000 })
  for (const n of ['photo.png', 'report.pdf', 'notes.txt']) await expect(rowOf(page, n)).toBeVisible()
})

test('create folder, rename, move, trash and restore', async ({ page }) => {
  await page.getByRole('button', { name: 'New' }).first().click()
  await page.getByRole('menuitem', { name: 'New folder' }).click()
  await page.getByLabel('Folder name').fill('Drawings')
  await page.getByRole('button', { name: 'Create', exact: true }).click()
  await expect(rowOf(page, 'Drawings')).toBeVisible()

  await menuOf(page, 'notes.txt', 'Rename')
  await page.getByLabel('Name', { exact: true }).fill('meeting-notes.txt')
  await page.getByRole('button', { name: 'Rename', exact: true }).click()
  await expect(rowOf(page, 'meeting-notes.txt')).toBeVisible()
  await expect(rowOf(page, 'notes.txt')).toHaveCount(0)

  await menuOf(page, 'meeting-notes.txt', 'Move')
  const mv = page.getByRole('dialog', { name: /Move meeting-notes/ })
  await mv.getByRole('button', { name: /Drawings/ }).click()
  await mv.getByRole('button', { name: 'Move here' }).click()
  await expect(rowOf(page, 'meeting-notes.txt')).toHaveCount(0)
  await rowOf(page, 'Drawings').dblclick()
  await expect(rowOf(page, 'meeting-notes.txt')).toBeVisible()

  await menuOf(page, 'meeting-notes.txt', 'Delete')
  await page.getByRole('button', { name: 'Delete', exact: true }).click()
  await expect(rowOf(page, 'meeting-notes.txt')).toHaveCount(0)

  await page.getByRole('link', { name: 'Trash' }).click()
  const trashed = page.getByRole('main').or(page.locator('.content')).getByText('meeting-notes.txt', { exact: true })
  await expect(trashed).toBeVisible()
  await page.getByRole('checkbox', { name: /meeting-notes\.txt/ }).check()
  await page.getByRole('button', { name: 'Restore' }).click()
  await expect(trashed).toHaveCount(0)
})

test('preview an image, a PDF and a text file; download', async ({ page }) => {
  await rowOf(page, 'photo.png').dblclick()
  const img = page.getByRole('main', { name: 'Document' }).getByRole('img', { name: 'photo.png' })
  await expect(img).toBeVisible()
  await expect.poll(() => img.evaluate((i: HTMLImageElement) => i.naturalWidth)).toBe(64)
  await page.screenshot({ path: `${SHOTS}/preview-image.png` })

  await page.goBack()
  await rowOf(page, 'report.pdf').dblclick()
  const frame = page.locator('iframe[title="Preview of report.pdf"]')
  await expect(frame).toBeVisible()
  const src = (await frame.getAttribute('src'))!
  const res = await page.request.get(src)
  expect(res.status()).toBe(200)
  expect(res.headers()['content-type']).toContain('application/pdf')
  // The frame must not be blocked from embedding (X-Frame-Options / CSP frame-ancestors).
  expect.soft(res.headers()['x-frame-options'] ?? '').not.toMatch(/deny/i)
  expect.soft(res.headers()['content-security-policy'] ?? '').not.toMatch(/frame-ancestors\s+'none'/)
  // A blank frame is a single flat colour; a rendered PDF has viewer chrome or page contents. Chromium's
  // viewer can take several seconds to draw the first page, so poll rather than wait a fixed time.
  const box = (await frame.boundingBox())!
  await expect
    .poll(
      async () => {
        const png = await page.screenshot({ clip: box })
        const distinct = new Set<number>()
        // A flat frame compresses to a few hundred bytes; a drawn page or viewer toolbar does not.
        for (let i = 0; i < png.length; i += 97) distinct.add(png[i]!)
        return distinct.size
      },
      { message: 'PDF frame looks blank', timeout: 20_000, intervals: [1000] },
    )
    .toBeGreaterThan(20)
  await page.screenshot({ path: `${SHOTS}/preview-pdf.png` })

})

test('preview text and download', async ({ page }) => {
  await rowOf(page, 'Drawings').dblclick()
  await rowOf(page, 'meeting-notes.txt').dblclick()
  await expect(page.getByLabel('File contents')).toContainText('Hello from the EasyFTP acceptance run.')
  await page.screenshot({ path: `${SHOTS}/preview-text.png` })
  await page.goBack()
  const dl = page.waitForEvent('download')
  await page.getByRole('button', { name: 'Download meeting-notes.txt' }).click()
  const d = await dl
  expect(d.suggestedFilename()).toBe('meeting-notes.txt')
  const p = await d.path()
  expect(fs.readFileSync(p, 'utf8')).toContain('Second line.')
})

test('show and hide the folder tree, and move around with it', async ({ page }) => {
  const st = readState()
  const toggle = page.getByRole('button', { name: 'Folder tree', exact: true })
  const tree = page.getByRole('tree', { name: 'Folders' })
  const item = (name: string) => tree.getByRole('treeitem', { name, exact: true })
  await expect(tree).toBeVisible()

  await toggle.click()
  await expect(tree).toHaveCount(0)
  await page.reload()
  await expect(toggle).toHaveAttribute('aria-expanded', 'false')
  await toggle.click()
  await expect(item(st.projectName!)).toHaveAttribute('aria-selected', 'true')

  await item('Drawings').click()
  await expect(page).toHaveURL(/\/files\/Drawings$/)
  await expect(item('Drawings')).toHaveAttribute('aria-selected', 'true')
  await expect(rowOf(page, 'meeting-notes.txt')).toBeVisible()
  await item(st.projectName!).click()
  await expect(page).toHaveURL(/\/files\/?$/)
  await expect(rowOf(page, 'report.pdf')).toBeVisible()
  await page.screenshot({ path: `${SHOTS}/files-tree.png` })
})

test('browse all projects, each as a folder', async ({ page }) => {
  const st = readState()
  await signOut(page)
  await loginAdmin(page)
  await page.getByRole('link', { name: 'Browse all projects' }).click()
  await expect(page).toHaveURL(/\/browse/)
  await expect(page.getByRole('heading', { name: 'All projects' })).toBeVisible()

  await page.getByRole('tree', { name: 'Folders' }).getByRole('treeitem', { name: st.projectName!, exact: true }).click()
  await expect(rowOf(page, 'Drawings')).toBeVisible()
  await rowOf(page, 'Drawings').dblclick()
  await expect(page).toHaveURL(/\/browse\?.*path=Drawings/)
  await expect(rowOf(page, 'meeting-notes.txt')).toBeVisible()
  await page.screenshot({ path: `${SHOTS}/browse-all.png` })
})

test('open a document in the editor; convert an image to PDF', async ({ page }) => {
  // The Document Server's script is replaced so the test does not depend on it being deployed.
  await page.route('**/office-session', (route) =>
    route.request().method() === 'POST'
      ? route.fulfill({ json: { mode: 'edit', api_script_url: '/onlyoffice/web-apps/apps/api/documents/api.js', config: { documentType: 'word' } } })
      : route.fallback(),
  )
  await page.route('**/onlyoffice/web-apps/apps/api/documents/api.js', (route) =>
    route.fulfill({
      contentType: 'application/javascript',
      body: 'window.DocsAPI={DocEditor:function(id,c){var f=document.createElement("iframe");f.title="Document editor";document.getElementById(id).replaceWith(f);c.events.onDocumentReady();this.destroyEditor=function(){f.remove()}}}',
    }),
  )
  const dir = 'test-results/fixtures'
  fs.mkdirSync(dir, { recursive: true })
  fs.writeFileSync(`${dir}/minutes.docx`, Buffer.from('PK placeholder'))
  await page.locator('input[type=file][aria-label="Upload files"]').setInputFiles(`${dir}/minutes.docx`)
  await expect(rowOf(page, 'minutes.docx')).toBeVisible()
  await expect(rowOf(page, 'minutes.docx').getByText('Checking for viruses')).toHaveCount(0, { timeout: 60_000 })

  const session = page.waitForRequest((r) => r.method() === 'POST' && r.url().endsWith('/office-session'))
  await menuOf(page, 'minutes.docx', 'Edit')
  await session
  await expect(page.getByRole('region', { name: 'Editor for minutes.docx' }).locator('iframe[title="Document editor"]')).toBeVisible()
  await page.getByRole('link', { name: /^Back to/ }).click()

  // Images are converted by EasyFTP's own worker, without the Document Server.
  await page.getByRole('button', { name: 'More actions for photo.png' }).click()
  await page.getByRole('menuitem', { name: 'Convert to…' }).click()
  await page.getByRole('menuitem', { name: 'PDF', exact: true }).click()
  await expect(rowOf(page, 'photo.pdf')).toBeVisible({ timeout: 60_000 })
})
