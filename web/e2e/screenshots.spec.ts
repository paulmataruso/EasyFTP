// SPDX-License-Identifier: AGPL-3.0-only

/**
 * Regenerates the README screenshots in docs/screenshots/ against a running stack.
 *
 *   BASE_URL=http://127.0.0.1:8080 ADMIN_PASSWORD=... npm run screenshots
 *
 * The admin account must already exist (easyftp admin bootstrap) with ADMIN_PASSWORD. Everything else is seeded
 * through the API and the UI (client masters get their password set directly, so no email server is needed).
 * Re-runnable: existing demo data is reused.
 */
import { test, expect, ADMIN_PASSWORD } from './helpers'
import { makeDrawingPdf, makeDocPdf } from './fixtures'
import { makeOffice } from './ooxml.mjs'
import type { Browser, BrowserContext, Page } from '@playwright/test'
import fs from 'node:fs'
import path from 'node:path'
import crypto from 'node:crypto'

const OUT = process.env.SCREENSHOT_DIR ?? '../docs/screenshots'
const WORK = process.env.SCREENSHOT_WORK ?? 'test-results/demo-files'
const PASSWORD = 'Granite-Harbor-Ledger-2026'
const VIEW = { width: 1440, height: 900 }
// Sample CAD/BIM files for the preview (relative to web/, like the other paths here).
const CAD = 'e2e/fixtures/cad'

interface Demo {
  client: string
  code: string
  master: { name: string; email: string }
  project: { name: string; code: string }
  full: boolean
}
const DEMOS: Demo[] = [
  { client: 'Harbor Health Group', code: 'HHG', master: { name: 'Elena Marsh', email: 'elena.marsh@example.com' }, project: { name: 'Riverside Medical Center – Phase 2', code: 'NG-2026-014' }, full: true },
  { client: 'Lakeview Schools District', code: 'LSD', master: { name: 'David Okafor', email: 'david.okafor@example.com' }, project: { name: 'Lakeview Elementary Addition', code: 'NG-2026-021' }, full: false },
]

// ---- file tree ------------------------------------------------------------------------------------------------

async function jpeg(browser: Browser, seed: number, label: string): Promise<Buffer> {
  const page = await browser.newPage()
  const b64 = await page.evaluate(
    ([seed, label]) => {
      const c = document.createElement('canvas')
      c.width = 1280
      c.height = 853
      const g = c.getContext('2d')!
      const r = (n: number) => ((Math.sin(seed * 977 + n * 131) + 1) / 2)
      const sky = g.createLinearGradient(0, 0, 0, 520)
      sky.addColorStop(0, `hsl(${205 + r(1) * 15},70%,${62 + r(2) * 10}%)`)
      sky.addColorStop(1, 'hsl(35,60%,86%)')
      g.fillStyle = sky
      g.fillRect(0, 0, 1280, 853)
      g.fillStyle = `hsl(30,${18 + r(3) * 10}%,${46 + r(4) * 8}%)`
      g.fillRect(0, 560, 1280, 293)
      // Building frame: concrete floors and steel columns.
      const bx = 220 + r(5) * 120
      const floors = 3 + Math.floor(r(6) * 3)
      for (let f = 0; f < floors; f++) {
        g.fillStyle = '#9aa0a6'
        g.fillRect(bx, 560 - (f + 1) * 90, 620, 14)
        for (let col = 0; col < 6; col++) {
          g.fillStyle = f === floors - 1 ? '#c2410c' : '#6b7280'
          g.fillRect(bx + col * 120 + 4, 560 - (f + 1) * 90 + 14, 12, 76)
        }
      }
      // Tower crane.
      g.strokeStyle = '#eab308'
      g.lineWidth = 8
      const cx = 1000 + r(7) * 60
      g.beginPath(); g.moveTo(cx, 575); g.lineTo(cx, 120); g.stroke()
      g.lineWidth = 6
      g.beginPath(); g.moveTo(cx - 380, 120); g.lineTo(cx + 120, 120); g.stroke()
      g.lineWidth = 2
      g.beginPath(); g.moveTo(cx - 300, 120); g.lineTo(cx - 300, 300); g.stroke()
      g.fillStyle = '#374151'
      g.fillRect(cx - 316, 300, 32, 24)
      // Site fence and dirt piles.
      g.fillStyle = '#d97706'
      for (let i = 0; i < 18; i++) g.fillRect(i * 74, 690 + r(i) * 6, 52, 34)
      g.fillStyle = 'rgba(0,0,0,0.45)'
      g.fillRect(0, 813, 1280, 40)
      g.fillStyle = '#fff'
      g.font = '22px sans-serif'
      g.fillText(label, 20, 840)
      return c.toDataURL('image/jpeg', 0.7).split(',')[1]
    },
    [seed, label] as [number, string],
  )
  await page.close()
  return Buffer.from(b64!, 'base64')
}

async function writeTree(browser: Browser, d: Demo): Promise<string[]> {
  const root = path.join(WORK, d.code)
  fs.rmSync(root, { recursive: true, force: true })
  const put = (rel: string, data: Buffer | string) => {
    const f = path.join(root, rel)
    fs.mkdirSync(path.dirname(f), { recursive: true })
    fs.writeFileSync(f, data)
  }
  const proj = d.project.name
  const office = (rel: string) => put(rel, makeOffice(path.basename(rel), proj)!)
  if (d.full) {
    put('Drawings/Architectural/A-101 Floor Plan Level 1.pdf', makeDrawingPdf({ sheet: 'A-101', title: 'Floor Plan Level 1', project: proj, pages: 2 }))
    put('Drawings/Architectural/A-201 Floor Plan Level 2.pdf', makeDrawingPdf({ sheet: 'A-201', title: 'Floor Plan Level 2', project: proj, pages: 3 }))
    put('Drawings/Architectural/A-301 Building Elevations.pdf', makeDrawingPdf({ sheet: 'A-301', title: 'Building Elevations', project: proj, pages: 2 }))
    put('Drawings/Architectural/A-102 Roof Plan.pdf', makeDrawingPdf({ sheet: 'A-102', title: 'Roof Plan', project: proj, pages: 1 }))
    put('Drawings/Architectural/A-401 Wall Sections.pdf', makeDrawingPdf({ sheet: 'A-401', title: 'Wall Sections', project: proj, pages: 2 }))
    put('Drawings/Architectural/A-501 Details.pdf', makeDrawingPdf({ sheet: 'A-501', title: 'Details', project: proj, pages: 3 }))
    put('Drawings/Architectural/A-601 Door and Window Schedules.pdf', makeDrawingPdf({ sheet: 'A-601', title: 'Door and Window Schedules', project: proj, pages: 2 }))
    office('Project Directory.xlsx')
    put('Drawing Index - Issued for Construction.pdf', makeDocPdf('Drawing Index - Issued for Construction', ['A-101 to A-601 Architectural', 'S-101 to S-201 Structural', 'Issue date: 2026-11-02'], 1))
    office('OAC Meeting Minutes 2026-11-20.docx')
    put('Baseline Schedule Rev 3.pdf', makeDocPdf('Baseline Schedule - Revision 3', ['Substantial completion: 2027-09-30', 'Critical path: structural steel, curtain wall'], 2))
    put('Drawings/Structural/S-101 Foundation Plan.pdf', makeDrawingPdf({ sheet: 'S-101', title: 'Foundation Plan', project: proj, pages: 2 }))
    put('Drawings/Structural/S-201 Framing Plan Level 2.pdf', makeDrawingPdf({ sheet: 'S-201', title: 'Framing Plan Level 2', project: proj, pages: 2 }))
    put('Submittals/Submittal 05 12 00 Structural Steel.pdf', makeDocPdf('Submittal 05 12 00 - Structural Steel', ['Spec section: 05 12 00', 'Subcontractor: Ridgeline Steel Fabricators', 'Status: Approved as noted', 'Shop drawings, mill certificates and weld procedures attached.'], 4))
    put('Submittals/Submittal 03 30 00 Cast-in-Place Concrete.pdf', makeDocPdf('Submittal 03 30 00 - Cast-in-Place Concrete', ['Spec section: 03 30 00', 'Mix designs MD-4000 and MD-5000', 'Status: Under review'], 2))
    office('Submittals/Submittal Log.xlsx')
    put('RFIs/RFI-014 Slab Penetration at Grid C4.pdf', makeDocPdf('RFI-014 - Slab penetration at Grid C4', ['Question: Confirm sleeve size for the 6 in. sanitary riser.', 'Response requested by: 2026-12-11', 'Referenced sheets: S-201, A-201'], 2))
    office('RFIs/RFI-015 Door Hardware Schedule.docx')
    office('RFIs/RFI Log.xlsx')
    const photos = ['North Elevation', 'Level 2 Steel Erection', 'Foundation Pour Grid C', 'Crane Pick Roof Trusses', 'Site Logistics Plan View', 'Rebar Inspection Level 1']
    for (let i = 0; i < photos.length; i++) put(`Photos/Site Photo 2026-11-${String(10 + i * 2)} ${photos[i]}.jpg`, await jpeg(browser, i + 1, `${proj}  |  ${photos[i]}`))
    office('Closeout/Closeout Checklist.docx')
    office('Closeout/Warranty Tracker.xlsx')
    office('Closeout/Owner Training.pptx')
    for (const n of fs.readdirSync(CAD)) put(`Drawings/${n}`, fs.readFileSync(path.join(CAD, n)))
  } else {
    put('Drawings/Architectural/A-101 Site and Floor Plan.pdf', makeDrawingPdf({ sheet: 'A-101', title: 'Site and Floor Plan', project: proj, pages: 2 }))
    put('Drawings/Architectural/A-201 Classroom Wing Elevations.pdf', makeDrawingPdf({ sheet: 'A-201', title: 'Classroom Wing Elevations', project: proj, pages: 2 }))
    put('Submittals/Submittal 07 21 00 Roof Insulation.pdf', makeDocPdf('Submittal 07 21 00 - Roof Insulation', ['Spec section: 07 21 00', 'Status: Approved'], 2))
    put('Photos/Site Photo 2026-11-16 Addition Footings.jpg', await jpeg(browser, 11, `${proj}  |  Addition Footings`))
    office('RFIs/RFI Log.xlsx')
  }
  return fs.readdirSync(root).map((n) => path.join(root, n))
}

// ---- API helpers ----------------------------------------------------------------------------------------------

class Api {
  csrf = ''
  private ctx: BrowserContext
  private base: string
  // Plain fields, not parameter properties: Node's built-in type stripping
  // (used by Playwright on Node 22.6+) rejects parameter properties.
  constructor(ctx: BrowserContext, base: string) {
    this.ctx = ctx
    this.base = base
  }
  private headers() {
    return { 'X-CSRF-Token': this.csrf, Origin: this.base, 'Content-Type': 'application/json' }
  }
  async session() {
    const r = await this.ctx.request.get('/api/v1/auth/session')
    this.csrf = ((await r.json()) as { csrf_token: string }).csrf_token
  }
  async reauth() {
    const r = await this.ctx.request.post('/api/v1/auth/reauth', { headers: this.headers(), data: { password: ADMIN_PASSWORD } })
    expect(r.ok(), 'reauth').toBeTruthy()
  }
  async get<T>(p: string): Promise<T> {
    const r = await this.ctx.request.get('/api/v1' + p)
    expect(r.ok(), `GET ${p}`).toBeTruthy()
    return (await r.json()) as T
  }
  async send(method: 'POST' | 'PUT' | 'PATCH', p: string, data: unknown) {
    let r = await this.ctx.request.fetch('/api/v1' + p, { method, headers: this.headers(), data })
    if (r.status() === 403) {
      await this.reauth()
      r = await this.ctx.request.fetch('/api/v1' + p, { method, headers: this.headers(), data })
    }
    return r
  }
}

async function newCtx(browser: Browser, theme: 'light' | 'dark' = 'light', scale = 2) {
  const ctx = await browser.newContext({ viewport: VIEW, deviceScaleFactor: scale, colorScheme: theme })
  await ctx.addInitScript((t) => localStorage.setItem('ef-theme', t), theme)
  return ctx
}

async function signIn(page: Page, user: string, password: string) {
  await page.goto('/login')
  await page.getByLabel('Email or username').fill(user)
  await page.getByLabel('Password', { exact: true }).fill(password)
  await page.getByRole('button', { name: 'Sign in' }).click()
  await expect(page.getByRole('navigation', { name: 'Workspace' })).toBeVisible()
}

async function settle(page: Page) {
  await page.waitForLoadState('networkidle', { timeout: 5000 }).catch(() => {})
  await expect(page.locator('[aria-busy="true"], .skeleton')).toHaveCount(0, { timeout: 15_000 })
  await page.waitForTimeout(500)
}

async function shot(page: Page, name: string) {
  fs.mkdirSync(OUT, { recursive: true })
  await settle(page)
  await page.screenshot({ path: path.join(OUT, `${name}.png`) })
}

// ---- the run --------------------------------------------------------------------------------------------------

test('regenerate the README screenshots', async ({ browser, baseURL }) => {
  test.setTimeout(20 * 60_000)
  const base = baseURL!

  // 1. Admin: branding, clients, projects, grants.
  const adminCtx = await newCtx(browser)
  const admin = await adminCtx.newPage()
  await signIn(admin, 'admin', ADMIN_PASSWORD)
  const api = new Api(adminCtx, base)
  await api.session()
  await api.reauth()
  await api.send('PUT', '/admin/branding/draft', { company_name: 'Northgate Construction' })
  await api.send('POST', '/admin/branding/publish', {})
  // Email is configured up front so no shot carries an "Email isn't set up" notice (nothing is ever sent).
  const em = await api.get<Record<string, unknown>>('/admin/settings/email')
  const emr = await api.send('PUT', '/admin/settings/email', { ...em, enabled: true, smtp_host: 'mail.example.test', smtp_port: 587, smtp_security: 'starttls', from_address: 'files@example.com', from_name: 'Northgate Construction' })
  expect(emr.ok(), await emr.text()).toBeTruthy()

  const ids: Record<string, { client: string; project: string }> = {}
  for (const d of DEMOS) {
    const found = await api.get<{ items: { id: string; name: string }[] }>(`/admin/clients?q=${encodeURIComponent(d.client)}`)
    let clientId = found.items.find((c) => c.name === d.client)?.id
    if (!clientId) {
      const r = await api.send('POST', '/admin/clients', { name: d.client, code: d.code, contact_name: d.master.name, contact_email: d.master.email, master: { display_name: d.master.name, email: d.master.email, initial_password: { password: PASSWORD, must_change_password: false } } })
      expect(r.status(), await r.text()).toBe(201)
      clientId = ((await r.json()) as { id?: string; client?: { id: string } }).id ?? ((await r.json()) as { client: { id: string } }).client.id
    }
    const pf = await api.get<{ items: { id: string; name: string }[] }>(`/admin/projects?q=${encodeURIComponent(d.project.code)}`)
    let projectId = pf.items.find((p) => p.name === d.project.name)?.id
    if (!projectId) {
      const r = await api.send('POST', '/admin/projects', { code: d.project.code, name: d.project.name, primary_client_id: clientId, sharing_enabled: true, site_address: '1200 Riverside Drive' })
      expect(r.status(), await r.text()).toBe(201)
      projectId = ((await r.json()) as { id: string }).id
    }
    await api.send('POST', `/admin/projects/${projectId}/grants`, { principal_type: 'client', principal_id: clientId, profile: 'full', can_share: true })
    ids[d.client] = { client: clientId, project: projectId }
  }

  // 2. Masters are created with their password set (no email needed), so they can sign in straight away.

  // 3. Upload each project's files through the browser (folder upload keeps the structure).
  const harborPage: { ctx?: BrowserContext; page?: Page } = {}
  for (const d of DEMOS) {
    const top = await writeTree(browser, d)
    const c = await newCtx(browser)
    const p = await c.newPage()
    await signIn(p, d.master.email, PASSWORD)
    await p.goto(`/p/${ids[d.client]!.project}/files`)
    await settle(p)
    const hasData = await p.getByText('Drawings', { exact: true }).first().isVisible().catch(() => false)
    if (!hasData) {
      // Folders go through the folder picker (keeps the structure); loose files
      // at the project root through the file picker.
      // Create the folder tree first: parallel uploads into a not-yet-existing folder race on creating it, and the
      // loser is recorded as a failed upload (it then retries), which would show up as a failure in the audit log.
      const mapi = new Api(c, base)
      await mapi.session()
      const nodeIds = new Map<string, string | null>([['', null]])
      const rels: string[] = []
      const walk = (abs: string, rel: string) => {
        for (const e of fs.readdirSync(abs, { withFileTypes: true })) {
          if (!e.isDirectory()) continue
          const r = rel ? `${rel}/${e.name}` : e.name
          rels.push(r)
          walk(path.join(abs, e.name), r)
        }
      }
      walk(path.join(WORK, d.code), '')
      for (const rel of rels) {
        const i = rel.lastIndexOf('/')
        const res = await mapi.send('POST', `/projects/${ids[d.client]!.project}/folders`, { parent_node_id: nodeIds.get(i < 0 ? '' : rel.slice(0, i)), name: rel.slice(i + 1) })
        expect(res.status(), await res.text()).toBe(201)
        nodeIds.set(rel, ((await res.json()) as { id: string }).id)
      }
      const dirs = top.filter((t) => fs.statSync(t).isDirectory())
      const loose = top.filter((t) => !fs.statSync(t).isDirectory())
      for (const dir of dirs) await p.locator('input[type=file][aria-label="Upload folder"]').setInputFiles(dir)
      if (loose.length) await p.locator('input[type=file][aria-label="Upload files"]').setInputFiles(loose)
      const queue = p.getByRole('region', { name: 'Uploads' })
      await expect(queue).toBeVisible()
      await expect(queue.locator('[data-status="waiting"], [data-status="uploading"], [data-status="scanning"]')).toHaveCount(0, { timeout: 180_000 })
      await expect(queue.locator('[data-status="failed"]')).toHaveCount(0)
    }
    if (d.full) {
      harborPage.ctx = c
      harborPage.page = p
    } else await c.close()
  }
  const hctx = harborPage.ctx!
  const harbor = harborPage.page!
  const hp = ids[DEMOS[0]!.client]!.project

  // 4. Shot 1: login (anonymous).
  const anon = await newCtx(browser)
  const ap = await anon.newPage()
  await ap.goto('/login')
  await shot(ap, 'login')
  await anon.close()

  // 5. Shot 2: files browser at the project root (folders and files, breadcrumb
  // and header visible, nothing selected so the selection bar does not cover them).
  await harbor.goto(`/p/${hp}/files`)
  await expect(harbor.getByText('Baseline Schedule Rev 3.pdf', { exact: true })).toBeVisible()
  await expect(harbor.getByText('Drawings', { exact: true }).first()).toBeVisible()
  await harbor.getByText('Drawing Index - Issued for Construction.pdf', { exact: true }).hover()
  await shot(harbor, 'files-browser')

  // 6. Shot 3: upload queue with progress (throttled upload of a few larger archives).
  await harbor.goto(`/p/${hp}/files/Photos`)
  await expect(harbor.getByRole('grid')).toBeVisible()
  const day = new Date().toISOString().slice(0, 10)
  const big = ['Drone Survey Orthophotos', 'Progress Video Clips', 'Laser Scan Level 2'].map((n, i) => {
    const f = path.join(WORK, `${n} ${day}.zip`)
    fs.writeFileSync(f, crypto.randomBytes(3_000_000 + i * 500_000))
    return f
  })
  const cdp = await hctx.newCDPSession(harbor)
  await cdp.send('Network.enable')
  await cdp.send('Network.emulateNetworkConditions', { offline: false, latency: 40, downloadThroughput: -1, uploadThroughput: 180 * 1024 })
  await harbor.locator('input[type=file][aria-label="Upload files"]').setInputFiles(big)
  const queue = harbor.getByRole('region', { name: 'Uploads' })
  // Re-runs on the same day find the archives already there: replace them.
  const exists = harbor.getByRole('dialog')
  if (await exists.waitFor({ timeout: 3000 }).then(() => true).catch(() => false)) await exists.getByRole('button', { name: /Replace/ }).click()
  await expect(queue.locator('[data-status="uploading"]').first()).toBeVisible({ timeout: 30_000 })
  await harbor.waitForTimeout(6000)
  fs.mkdirSync(OUT, { recursive: true })
  await harbor.screenshot({ path: path.join(OUT, 'upload-queue.png') })
  await cdp.send('Network.emulateNetworkConditions', { offline: false, latency: 0, downloadThroughput: -1, uploadThroughput: -1 })
  await expect(queue.locator('[data-status="waiting"], [data-status="uploading"], [data-status="scanning"]')).toHaveCount(0, { timeout: 120_000 })

  // 7. Shot 4: PDF preview. Taken at scale 1: headless Chromium over-scales its
  // PDF viewer inside an iframe at deviceScaleFactor 2 (real browsers do not).
  const pctx = await newCtx(browser, 'light', 1)
  const pp = await pctx.newPage()
  await signIn(pp, DEMOS[0]!.master.email, PASSWORD)
  await pp.goto(`/p/${hp}/preview/Drawings/Architectural/A-201 Floor Plan Level 2.pdf`)
  await expect(pp.locator('iframe[title^="Preview of"]')).toBeVisible()
  // Chromium's PDF viewer needs several seconds to paint pages in headless mode.
  await pp.waitForTimeout(15_000)
  await shot(pp, 'preview-pdf')
  await pctx.close()

  // 8. Shot 5 and 6: share dialog, then the public page.
  await harbor.goto(`/p/${hp}/files/Submittals`)
  await harbor.getByRole('button', { name: 'More actions for Submittal 05 12 00 Structural Steel.pdf' }).click()
  await harbor.getByRole('menuitem', { name: 'Share link', exact: true }).click()
  const dlg = harbor.getByRole('dialog', { name: 'Create share link' })
  await dlg.getByLabel('Require a password').check()
  await dlg.getByLabel('Password', { exact: true }).fill('Steel-Review-2026')
  await expect(dlg).toBeVisible()
  await shot(harbor, 'share-dialog')
  await dlg.getByRole('button', { name: 'Create link' }).click()
  const reauth = harbor.getByRole('dialog', { name: /Confirm your password|Confirm it is you/ })
  if (await reauth.waitFor({ timeout: 3000 }).then(() => true).catch(() => false)) {
    await reauth.locator('input[type=password]').fill(PASSWORD)
    await reauth.getByRole('button', { name: /^(Confirm|Continue)$/ }).click()
  }
  const link = dlg.locator('.copy-field > span').first()
  await expect(link).toContainText('/s/')
  const shareUrl = (await link.innerText()).trim()
  await dlg.getByRole('button', { name: 'Done' }).click()

  const pubCtx = await newCtx(browser)
  const pub = await pubCtx.newPage()
  await pub.goto(new URL(shareUrl).pathname, { baseURL: base })
  await pub.getByLabel('Password', { exact: true }).fill('Steel-Review-2026')
  await pub.getByRole('button', { name: 'Continue' }).click()
  await expect(pub.getByRole('heading', { name: /Submittal 05 12 00/ })).toBeVisible()
  await shot(pub, 'public-share')
  await pubCtx.close()

  // 9. Dark files browser.
  const dctx = await newCtx(browser, 'dark')
  const dp = await dctx.newPage()
  await signIn(dp, DEMOS[0]!.master.email, PASSWORD)
  await dp.goto(`/p/${hp}/files/Drawings/Architectural`)
  await expect(dp.getByText('A-201 Floor Plan Level 2.pdf', { exact: true })).toBeVisible()
  await shot(dp, 'files-browser-dark')
  await dctx.close()
  await hctx.close()

  // 10. Admin shots.
  // Verify the whole audit chain first so the dashboard card reads "verified".
  const vr = await api.send('POST', '/admin/audit/verification-runs', { full: true })
  expect(vr.ok(), await vr.text()).toBeTruthy()
  const runId = ((await vr.json()) as { id: string }).id
  await expect
    .poll(async () => (await api.get<{ result: string }>(`/admin/audit/verification-runs/${runId}`)).result, { timeout: 60_000 })
    .toBe('ok')
  await admin.goto('/admin')
  await expect(admin.getByRole('heading', { name: 'Dashboard' })).toBeVisible()
  await shot(admin, 'admin-dashboard')
  // Dark twin, taken now so it shows the same quiet install (later seeding adds sessions and an open invitation).
  const dark = await newCtx(browser, 'dark')
  const da = await dark.newPage()
  await signIn(da, 'admin', ADMIN_PASSWORD)
  await da.goto('/admin')
  await expect(da.getByRole('heading', { name: 'Dashboard' })).toBeVisible()
  await shot(da, 'admin-dashboard-dark')
  await dark.close()
  await admin.goto('/admin/clients')
  await expect(admin.getByText(DEMOS[0]!.client).first()).toBeVisible()
  await shot(admin, 'clients')
  await admin.goto(`/admin/projects/${hp}/access`)
  await expect(admin.getByRole('region', { name: 'Client access' }).getByText(DEMOS[0]!.client)).toBeVisible()
  await shot(admin, 'project-access')

  await admin.goto('/admin/audit')
  await expect(admin.getByRole('table', { name: 'Audit events' })).toBeVisible()
  await admin.getByRole('button', { name: 'Verify now' }).click()
  const rd = admin.getByRole('dialog', { name: /Confirm your password|Confirm it is you/ })
  if (await rd.waitFor({ timeout: 3000 }).then(() => true).catch(() => false)) {
    await rd.locator('input[type=password]').fill(ADMIN_PASSWORD)
    await rd.getByRole('button', { name: /^(Confirm|Continue)$/ }).click()
  }
  await expect(admin.getByText('Chain verified').first()).toBeVisible({ timeout: 30_000 })
  await expect(admin.getByRole('button', { name: 'Verify now' })).toBeEnabled({ timeout: 30_000 })
  await admin.getByRole('group', { name: 'Filters' }).getByRole('button', { name: /Channel/ }).click()
  await admin.getByRole('menuitemradio', { name: /^Web$/ }).or(admin.getByRole('menuitem', { name: /^Web$/ })).first().click()
  await expect(admin.getByText('Audit chain verified')).toHaveCount(0, { timeout: 15_000 })
  await shot(admin, 'audit-log')

  await admin.goto('/admin/branding')
  await expect(admin.getByLabel('Company name')).toHaveValue('Northgate Construction')
  await shot(admin, 'branding')
  await admin.goto('/admin/settings/protocols')
  await expect(admin.getByText('File transfer protocols')).toBeVisible()
  await shot(admin, 'settings-protocols')
  await admin.goto('/about')
  await shot(admin, 'about')

  // 11. Settings, staff, client-created projects, team members (all seeded after the shots above so those stay as they were).
  const pg = (await api.get<{ items: { id: string; name: string }[] }>('/admin/projects?limit=100')).items
  const settings = async (section: string, patch: Record<string, unknown>) => {
    const cur = await api.get<Record<string, unknown>>(`/admin/settings/${section}`)
    const r = await api.send('PUT', `/admin/settings/${section}`, { ...cur, ...patch })
    expect(r.ok(), `PUT settings ${section}: ${await r.text()}`).toBeTruthy()
  }
  const curProto = await api.get<{ sftp: Record<string, unknown>; webdav: Record<string, unknown> }>('/admin/settings/protocols')
  await settings('protocols', { sftp: { ...curProto.sftp, enabled: true }, webdav: { ...curProto.webdav, enabled: true } })
  await settings('storage', { clients_can_create_projects: true, client_project_quota_bytes: 50_000_000_000, protocol_copy_max_bytes: 5_000_000_000 })

  const hid = ids[DEMOS[0]!.client]!
  const lid = ids[DEMOS[1]!.client]!
  for (const c of [hid, lid]) {
    const r = await api.send('PATCH', `/admin/clients/${c.client}`, { allowed_protocols: ['sftp', 'webdav'] })
    expect(r.ok(), await r.text()).toBeTruthy()
  }
  const roles = (await api.get<{ items: { id: string; name: string }[] }>('/admin/staff-roles')).items
  const roleId = async (name: string, capabilities: string[]) => {
    const f = roles.find((x) => x.name === name)
    if (f) return f.id
    const r = await api.send('POST', '/admin/staff-roles', { name, capabilities })
    expect(r.status(), await r.text()).toBe(201)
    return ((await r.json()) as { id: string }).id
  }
  const pm = await roleId('Project Manager', ['clients.view', 'projects.view_all', 'projects.manage', 'projects.grants.manage', 'files.access_all'])
  const dc = await roleId('Document Controller', ['projects.view_all', 'files.access_all', 'shares.manage_all'])
  const oa = await roleId('Office Administrator', ['clients.view', 'clients.manage', 'users.manage', 'audit.view'])
  const ipw = { password: PASSWORD, must_change_password: false }
  const staff = [
    { display_name: 'Rachel Dunn', email: 'rachel.dunn@example.com', staff_role_id: pm },
    { display_name: 'Carlos Vega', email: 'carlos.vega@example.com', staff_role_id: pm },
    { display_name: 'Hannah Whitfield', email: 'hannah.whitfield@example.com', staff_role_id: dc },
    { display_name: 'Owen Patel', email: 'owen.patel@example.com', staff_role_id: oa },
  ]
  for (const st of staff) {
    const r = await api.send('POST', '/admin/users/staff', { ...st, allowed_protocols: ['sftp', 'webdav'], initial_password: ipw })
    expect([201, 409], await r.text()).toContain(r.status())
  }

  // Client masters create projects (through the browser for the first, the API for the rest).
  const mctx = await newCtx(browser)
  const mp = await mctx.newPage()
  await signIn(mp, DEMOS[0]!.master.email, PASSWORD)
  await mp.goto('/')
  await settle(mp)
  const westbrook = 'Westbrook Urgent Care Build-Out'
  const have = (await api.get<{ items: { id: string; name: string }[] }>('/admin/projects?limit=100')).items.some((x) => x.name === westbrook)
  if (!have) {
    await mp.getByRole('button', { name: 'New project' }).first().click()
    const nd = mp.getByRole('dialog', { name: 'New project' })
    await nd.getByLabel('Project name').fill(westbrook)
    await nd.getByLabel('Description').fill('Ground-up 12,000 sq ft urgent care clinic with site utilities')
    await nd.getByLabel('Site address').fill('418 Westbrook Avenue, Springfield')
    await mp.getByRole('dialog').getByLabel('Project name').click()
    await shot(mp, 'client-new-project')
    await nd.getByRole('button', { name: 'Create project' }).click()
    await expect(mp.getByText(`${westbrook} was created.`)).toBeVisible()
  }
  const mapi = new Api(mctx, base)
  await mapi.session()
  const mk = async (a: Api, d: { name: string; description: string; site_address: string }) => {
    const r = await a.send('POST', '/team/projects', d)
    expect([201, 409], await r.text()).toContain(r.status())
  }
  await mk(mapi, { name: 'Harbor Health Pharmacy Renovation', description: 'Interior renovation of the ground-floor outpatient pharmacy', site_address: '1200 Riverside Drive' })
  await mctx.close()
  const lctx = await newCtx(browser)
  const lp = await lctx.newPage()
  await signIn(lp, DEMOS[1]!.master.email, PASSWORD)
  const lapi = new Api(lctx, base)
  await lapi.session()
  await mk(lapi, { name: 'Lakeview High School Gym Roof Replacement', description: 'Tear-off and re-roof of the main gymnasium', site_address: '75 Maple Street' })
  await lctx.close()
  // One project a staff member opened for the client, so the list mixes both origins.
  if (!pg.some((x) => x.name === 'Harbor Health Imaging Suite Renovation')) {
    const r = await api.send('POST', '/admin/projects', { code: 'NG-2026-033', name: 'Harbor Health Imaging Suite Renovation', primary_client_id: hid.client, sharing_enabled: true, site_address: '1200 Riverside Drive' })
    expect(r.status(), await r.text()).toBe(201)
    const pj = ((await r.json()) as { id: string }).id
    await api.send('POST', `/admin/projects/${pj}/grants`, { principal_type: 'client', principal_id: hid.client, profile: 'full', can_share: true })
  }

  // Harbor's team: different access levels and protocols.
  const all = (await api.get<{ items: { id: string; name: string }[] }>('/admin/projects?limit=100')).items
  const pid = (n: string) => all.find((x) => x.name === n)!.id
  const riverside = pid(DEMOS[0]!.project.name)
  const wb = pid(westbrook)
  const team = [
    { display_name: 'Priya Nair', email: 'priya.nair@example.com', access: { mode: 'all_client_projects' }, allowed_protocols: ['webdav', 'sftp'] },
    { display_name: 'Marcus Bell', email: 'marcus.bell@example.com', access: { mode: 'selected', projects: [{ project_id: riverside, profile: 'contributor' }, { project_id: wb, profile: 'contributor' }] }, allowed_protocols: ['webdav'] },
    { display_name: 'Tom Reyes', email: 'tom.reyes@example.com', access: { mode: 'selected', projects: [{ project_id: riverside, profile: 'read_only' }] }, allowed_protocols: [] },
    { display_name: 'Aisha Khan', email: 'aisha.khan@example.com', access: { mode: 'selected', projects: [{ project_id: riverside, profile: 'upload_only' }, { project_id: wb, profile: 'upload_only' }] }, allowed_protocols: ['sftp'] },
  ]
  for (const m of team) {
    const r = await api.send('POST', `/admin/clients/${hid.client}/users`, { ...m, initial_password: ipw })
    expect([201, 409], await r.text()).toContain(r.status())
  }
  const inv = await api.send('POST', `/admin/clients/${hid.client}/users`, { display_name: 'Jamal Carter', email: 'jamal.carter@example.com', access: { mode: 'selected', projects: [{ project_id: wb, profile: 'full' }] } })
  expect([201, 409, 503], await inv.text()).toContain(inv.status())

  await admin.goto('/admin/projects')
  await expect(admin.getByText(/Created by Elena Marsh/).first()).toBeVisible()
  await shot(admin, 'projects')
  await admin.goto('/admin/people')
  await expect(admin.getByText('Hannah Whitfield').first()).toBeVisible()
  await shot(admin, 'people')
  await admin.goto('/admin/settings/storage')
  await expect(admin.getByText('Let client masters create projects')).toBeVisible()
  await shot(admin, 'settings-storage')

  const tctx = await newCtx(browser)
  const tp = await tctx.newPage()
  await signIn(tp, DEMOS[0]!.master.email, PASSWORD)
  await tp.goto('/team')
  await expect(tp.getByText('Priya Nair').first()).toBeVisible()
  await expect(tp.getByText('Aisha Khan').first()).toBeVisible()
  await shot(tp, 'team')
  await tctx.close()

  const cctx = await newCtx(browser)
  const cp = await cctx.newPage()
  await signIn(cp, 'priya.nair@example.com', PASSWORD)
  await cp.goto('/account/connect')
  await expect(cp.getByText('EasyFTP for Windows').first()).toBeVisible()
  await shot(cp, 'connect-windows-app')
  await cctx.close()
  await adminCtx.close()
})
