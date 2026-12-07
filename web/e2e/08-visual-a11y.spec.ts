// SPDX-License-Identifier: AGPL-3.0-only

import AxeBuilder from '@axe-core/playwright'
import { test, expect, login, readState, ADMIN_USER, ADMIN_PASSWORD, CLIENT_PASSWORD, SHOTS } from './helpers'
import type { Browser, Page } from '@playwright/test'

test.setTimeout(600_000)

const SIZES = [
  { name: '1280', width: 1280, height: 800 },
  { name: '1024', width: 1024, height: 768 },
]
const THEMES = ['light', 'dark'] as const

interface Target {
  name: string
  path: string
  /** Wait for something that proves the page rendered its data. */
  ready?: (p: Page) => Promise<void>
}

const publicPages: Target[] = [
  { name: 'login', path: '/login' },
  { name: 'forgot', path: '/forgot' },
  { name: 'about', path: '/about' },
]
const adminPages: Target[] = [
  { name: 'admin-dashboard', path: '/admin' },
  { name: 'admin-clients', path: '/admin/clients' },
  { name: 'admin-projects', path: '/admin/projects' },
  { name: 'admin-people', path: '/admin/people' },
  { name: 'admin-shares', path: '/admin/shares' },
  { name: 'admin-audit', path: '/admin/audit', ready: async (p) => { await p.getByRole('table', { name: 'Audit events' }).waitFor() } },
  { name: 'admin-settings', path: '/admin/settings/protocols' },
  { name: 'admin-settings-security', path: '/admin/settings/security' },
  { name: 'admin-branding', path: '/admin/branding' },
  { name: 'account', path: '/account' },
  { name: 'account-connect', path: '/account/connect' },
  { name: 'home-admin', path: '/' },
  { name: 'trash', path: '/trash' },
]
const clientPages = (projectId: string): Target[] => [
  { name: 'home-client', path: '/' },
  { name: 'files', path: `/p/${projectId}/files`, ready: async (p) => { await p.getByRole('grid').first().waitFor() } },
  { name: 'shares', path: '/shares' },
  { name: 'team', path: '/team' },
  { name: 'activity', path: '/activity' },
]

async function newCtx(browser: Browser, size: (typeof SIZES)[number], theme: (typeof THEMES)[number]) {
  const ctx = await browser.newContext({ viewport: { width: size.width, height: size.height }, colorScheme: theme })
  await ctx.addInitScript((t) => localStorage.setItem('ef-theme', t), theme)
  return ctx
}

const problemsOf = (page: Page) => {
  const out: string[] = []
  page.on('pageerror', (e) => out.push(`pageerror ${e.message}`))
  page.on('console', (m) => m.type() === 'error' && !/Failed to load resource/.test(m.text()) && out.push(`console ${m.text().slice(0, 200)}`))
  page.on('response', (r) => r.status() >= 400 && !/\/auth\/session$/.test(r.url()) && out.push(`http ${r.status()} ${new URL(r.url()).pathname}`))
  return out
}

async function audit(page: Page, t: Target, tag: string, found: string[], withShot: boolean) {
  await page.goto(t.path)
  await page.waitForLoadState('networkidle', { timeout: 5000 }).catch(() => {})
  await t.ready?.(page)
  await page.waitForTimeout(400)
  if (withShot) await page.screenshot({ path: `${SHOTS}/${t.name}-${tag}.png` })
  const res = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa']).analyze()
  for (const v of res.violations.filter((x) => x.impact === 'serious' || x.impact === 'critical')) {
    found.push(`${tag} ${t.name}: ${v.id} (${v.impact}) ${v.nodes.slice(0, 2).map((n) => n.target.join(' ')).join(' | ')}`)
  }
  // Layout sanity: nothing scrolls sideways at the minimum width.
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
  if (overflow > 0) found.push(`${tag} ${t.name}: horizontal overflow ${overflow}px`)
}

for (const size of SIZES) {
  for (const theme of THEMES) {
    test(`screenshots and axe at ${size.name} ${theme}`, async ({ browser }) => {
      const st = readState()
      const found: string[] = []
      const tag = `${size.name}-${theme}`

      const pub = await newCtx(browser, size, theme)
      const pp = await pub.newPage()
      const probs = problemsOf(pp)
      for (const t of publicPages) await audit(pp, t, tag, found, true)
      if (st.shareUrl) await audit(pp, { name: 'public-share-gate', path: new URL(st.shareUrl).pathname }, tag, found, true)
      await pub.close()

      const a = await newCtx(browser, size, theme)
      const ap = await a.newPage()
      probs.push(...problemsOf(ap))
      await login(ap, ADMIN_USER, ADMIN_PASSWORD)
      await ap.getByRole('navigation', { name: 'Workspace' }).waitFor()
      for (const t of adminPages) await audit(ap, t, tag, found, true)
      await a.close()

      const c = await newCtx(browser, size, theme)
      const cp = await c.newPage()
      probs.push(...problemsOf(cp))
      await login(cp, st.userEmail!, CLIENT_PASSWORD)
      await cp.getByRole('navigation', { name: 'Workspace' }).waitFor()
      await cp.getByRole('link', { name: st.projectName! }).first().click()
      const projectId = /\/p\/([^/]+)\//.exec(cp.url())![1]!
      for (const t of clientPages(projectId)) await audit(cp, t, tag, found, true)
      await c.close()

      // 4xx from deliberate negative checks are not expected here, so any console or network problem fails the run.
      expect(probs, 'console errors / failed requests').toEqual([])
      expect(found, 'serious or critical accessibility violations and layout problems').toEqual([])
    })
  }
}
