// SPDX-License-Identifier: AGPL-3.0-only

// A small browserless API client for the scripts that top up demo data on a running stack: cookie login, CSRF,
// project and folder listing, and tus uploads to /uploads/ (the same endpoint and metadata as the web app).

/* global fetch, URL */
import { Buffer } from 'node:buffer'
import process from 'node:process'

/** Project names the screenshot seeder creates. */
export const DEMO_PROJECTS = [
  'Riverside Medical Center – Phase 2',
  'Lakeview Elementary Addition',
  'Westbrook Urgent Care Build-Out',
  'Harbor Health Pharmacy Renovation',
  'Harbor Health Imaging Suite Renovation',
  'Lakeview High School Gym Roof Replacement',
]

export class DemoApi {
  cookie = ''
  csrf = ''

  constructor(baseUrl) {
    this.origin = new URL(baseUrl).origin
  }

  /** Signs in using BASE_URL, ADMIN_PASSWORD and optionally ADMIN_USER. */
  static async fromEnv() {
    const { BASE_URL, ADMIN_PASSWORD, ADMIN_USER = 'admin' } = process.env
    if (!BASE_URL || !ADMIN_PASSWORD) throw new Error('set BASE_URL and ADMIN_PASSWORD')
    const api = new DemoApi(BASE_URL)
    await api.login(ADMIN_USER, ADMIN_PASSWORD)
    return api
  }

  async request(method, path, { headers = {}, body } = {}) {
    const res = await fetch(this.origin + path, {
      method,
      redirect: 'error',
      headers: {
        Origin: this.origin,
        ...(this.cookie ? { Cookie: this.cookie } : {}),
        ...(this.csrf ? { 'X-CSRF-Token': this.csrf } : {}),
        ...headers,
      },
      body,
    })
    if (!res.ok) throw new Error(`${method} ${path}: ${res.status} ${(await res.text()).slice(0, 300)}`)
    return res
  }

  async json(method, path, data) {
    const res = await this.request(method, '/api/v1' + path, data === undefined ? {} : { headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(data) })
    return res.json()
  }

  async login(username, password) {
    const res = await this.request('POST', '/api/v1/auth/login', { headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ username, password }) })
    const info = await res.json()
    if (info.user.must_change_password) throw new Error(`${username} must change the password in the browser first`)
    this.cookie = res.headers.getSetCookie().map((c) => c.split(';')[0]).join('; ')
    this.csrf = info.csrf_token
  }

  async all(path) {
    const items = []
    let cursor
    do {
      const sep = path.includes('?') ? '&' : '?'
      const page = await this.json('GET', `${path}${sep}limit=200${cursor ? `&cursor=${encodeURIComponent(cursor)}` : ''}`)
      items.push(...page.items)
      cursor = page.next_cursor
    } while (cursor)
    return items
  }

  projects() {
    return this.all('/admin/projects')
  }

  children(projectId, parentId) {
    return this.all(`/projects/${projectId}/nodes${parentId ? `?parent_id=${parentId}` : ''}`)
  }

  createFolder(projectId, parentId, name) {
    return this.json('POST', `/projects/${projectId}/folders`, { parent_node_id: parentId ?? null, name })
  }

  async download(nodeId) {
    const res = await this.request('GET', `/api/v1/files/${nodeId}/content`)
    return Buffer.from(await res.arrayBuffer())
  }

  /** One-request tus upload (creation-with-upload). conflict "replace" adds a new version of an existing file. */
  async upload({ projectId, parentId, name, data, conflict = 'fail' }) {
    const meta = { project_id: projectId, parent_node_id: parentId ?? '', filename: name, conflict }
    const res = await this.request('POST', '/uploads/', {
      headers: {
        'Tus-Resumable': '1.0.0',
        'Upload-Length': String(data.length),
        'Upload-Metadata': Object.entries(meta).map(([k, v]) => `${k} ${Buffer.from(v).toString('base64')}`).join(','),
        'Content-Type': 'application/offset+octet-stream',
      },
      body: data,
    })
    const offset = Number(res.headers.get('Upload-Offset'))
    if (res.status !== 201 || offset !== data.length) throw new Error(`upload of ${name} incomplete: ${res.status}, offset ${offset} of ${data.length}`)
  }
}
