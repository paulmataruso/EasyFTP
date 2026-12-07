// SPDX-License-Identifier: AGPL-3.0-only

import { test as base, expect, type Page, type BrowserContext } from '@playwright/test'
import { execFileSync } from 'node:child_process'
import fs from 'node:fs'
import path from 'node:path'

export { expect }

export const ADMIN_USER = 'admin'
export const ADMIN_INITIAL = process.env.ADMIN_INITIAL_PASSWORD ?? 'admin'
export const ADMIN_PASSWORD = process.env.ADMIN_PASSWORD ?? 'Correct-Horse-Battery-2026'
export const CLIENT_PASSWORD = 'Purple-Lantern-Harvest-2026'
export const SHOTS = process.env.SHOTS ?? 'test-results/shots'

const STATE_DIR = process.env.E2E_STATE_DIR ?? 'test-results/state'
const STATE_FILE = path.join(STATE_DIR, 'state.json')

export interface State {
  runId?: string
  clientName?: string
  projectName?: string
  userEmail?: string
  userName?: string
  shareUrl?: string
  sharePassword?: string
}

export function readState(): State {
  try {
    return JSON.parse(fs.readFileSync(STATE_FILE, 'utf8')) as State
  } catch {
    return {}
  }
}

export function writeState(patch: State): State {
  fs.mkdirSync(STATE_DIR, { recursive: true })
  const next = { ...readState(), ...patch }
  fs.writeFileSync(STATE_FILE, JSON.stringify(next, null, 2))
  return next
}

/** Runs a SQL statement in the stack's postgres container (test setup only). */
export function psql(sql: string): string {
  const container = process.env.DB_CONTAINER
  if (!container) throw new Error('DB_CONTAINER is required to read the email outbox')
  return execFileSync('docker', ['exec', container, 'psql', '-U', 'postgres', '-d', 'easyftp', '-At', '-c', sql], {
    encoding: 'utf8',
  }).trim()
}

/** The newest invite token queued for an address (from the email outbox payload). */
export function inviteLink(email: string): string {
  const out = psql(
    `select payload::text from app.email_outbox where to_address='${email.replace(/'/g, "''")}' order by created_at desc limit 1`,
  )
  const payload = JSON.parse(out) as Record<string, unknown>
  const url = Object.values(payload).find((v) => typeof v === 'string' && /\/invite\/[^/\s]+/.test(v)) as string | undefined
  if (!url) throw new Error(`no invite url in outbox payload: ${out.slice(0, 200)}`)
  const m = /\/invite\/[^/\s"]+/.exec(url)!
  return m[0]
}

/** Expected failures per test: "status path-substring" pairs, e.g. '401 /auth/login'. */
export interface Watch {
  expect: (...pairs: string[]) => void
}

/**
 * Every page in a test is watched: console errors, page errors, failed requests and 4xx/5xx responses
 * fail the test unless declared with watch.expect('401 /auth/login').
 */
export const test = base.extend<{ watch: Watch }>({
  watch: [
    async ({ context }, use, testInfo) => {
      // Signed-out visits legitimately get 401 from the session probe.
      const allowed: string[] = ['401 /auth/session']
      const problems: string[] = []
      const hook = (page: Page) => {
        page.on('console', (m) => {
          if (m.type() !== 'error') return
          const t = m.text()
          // The browser logs one console line per failed resource; the response check below is authoritative.
          if (/Failed to load resource/.test(t)) return
          problems.push(`console: ${t}`)
        })
        page.on('pageerror', (e) => problems.push(`pageerror: ${e.message}`))
        page.on('requestfailed', (r) => {
          const f = r.failure()?.errorText ?? ''
          if (/ERR_ABORTED/.test(f)) return
          problems.push(`requestfailed: ${r.method()} ${r.url()} ${f}`)
        })
        page.on('response', (r) => {
          const st = r.status()
          if (st < 400) return
          const line = `${st} ${new URL(r.url()).pathname}`
          problems.push(`http: ${r.request().method()} ${line}`)
        })
      }
      context.pages().forEach(hook)
      context.on('page', hook)
      await use({ expect: (...p) => allowed.push(...p) })
      const isAllowed = (p: string) =>
        allowed.some((a) => {
          const [st, ...path] = a.split(' ')
          return p.startsWith('http: ') && p.includes(` ${st} `) && p.includes(path.join(' '))
        })
      if (testInfo.status === 'passed') expect(problems.filter((p) => !isAllowed(p)), 'console errors / failed requests').toEqual([])
    },
    { auto: true },
  ],
})

export async function login(page: Page, username: string, password: string) {
  await page.goto('/login')
  await page.getByLabel('Email or username').fill(username)
  await page.getByLabel('Password', { exact: true }).fill(password)
  await page.getByRole('button', { name: 'Sign in' }).click()
}

export async function loginAdmin(page: Page) {
  await login(page, ADMIN_USER, ADMIN_PASSWORD)
  await expect(page.getByRole('navigation', { name: 'Workspace' })).toBeVisible()
}

export async function setTheme(page: Page, theme: 'light' | 'dark') {
  await page.addInitScript((t) => localStorage.setItem('ef-theme', t), theme)
}

export async function signOut(page: Page) {
  await page.getByRole('button', { name: 'Account' }).click()
  await page.getByRole('menuitem', { name: 'Sign out' }).click()
  await expect(page).toHaveURL(/\/login/)
}

export async function newContextPage(ctx: BrowserContext) {
  return ctx.newPage()
}

/** Answers the step-up password prompt when a sensitive action asks for it (either dialog variant). */
export async function confirmPassword(page: Page, password = ADMIN_PASSWORD) {
  const dlg = page.getByRole('dialog', { name: /Confirm your password|Confirm it is you/ })
  if (!(await dlg.waitFor({ timeout: 3000 }).then(() => true).catch(() => false))) return
  await dlg.locator('input[type=password]').fill(password)
  await dlg.getByRole('button', { name: /^(Confirm|Continue)$/ }).click()
  await expect(dlg).toBeHidden()
}

/**
 * Makes the install look email-configured by saving dummy SMTP settings through the API (nothing is delivered;
 * invitations then queue in the outbox, which inviteLink reads). Call after the admin has signed in on this page.
 */
export async function configureDummySmtp(page: Page) {
  const sess = await page.request.get('/api/v1/auth/session')
  expect(sess.ok()).toBeTruthy()
  const csrf = ((await sess.json()) as { csrf_token: string }).csrf_token
  const headers = { 'X-CSRF-Token': csrf, Origin: new URL(page.url()).origin }
  const cur = await page.request.get('/api/v1/admin/settings/email')
  expect(cur.ok()).toBeTruthy()
  const { version } = (await cur.json()) as { version: number }
  const put = await page.request.put('/api/v1/admin/settings/email', {
    headers,
    data: {
      section: 'email',
      version,
      enabled: true,
      smtp_host: '127.0.0.1',
      smtp_port: 2525,
      smtp_security: 'none',
      smtp_username: '',
      from_address: 'easyftp@example.test',
      from_name: 'EasyFTP acceptance',
    },
  })
  expect(put.status(), await put.text()).toBe(200)
}
