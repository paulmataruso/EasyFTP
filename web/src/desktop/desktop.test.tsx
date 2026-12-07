// SPDX-License-Identifier: AGPL-3.0-only

import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { fakeSession } from '../test/session'
import { listing, mockApi, node, project, renderAt, P1 } from '../test/helpers'
import { portalInstallerName } from './installer'
import type { EditSession } from './bridge'

const manifest = { version: '1.2.0', file: 'EasyFTP-Setup-1.2.0-x64.exe', sha256: 'ab12cd34'.repeat(8), size: 8_400_000, released_at: '2026-12-01T00:00:00Z' }
const connOn = { username: 'dana', sftp: { enabled: true, host: 'h.test', port: 22 }, ftps: { enabled: false }, ftp: { enabled: false }, webdav: { enabled: false } }
const connInfo = { username: 'dana', sftp: { enabled: false }, ftps: { enabled: false }, ftp: { enabled: false }, webdav: { enabled: false } }
const a102 = node({ id: 'n-a102', name: 'A-102 Plan.docx', path: '/A-102 Plan.docx' })

let invoke: ReturnType<typeof vi.fn>
function inApp(handler: (cmd: string, args?: Record<string, unknown>) => unknown = () => null) {
  invoke = vi.fn(async (cmd: string, args?: Record<string, unknown>) => handler(cmd, args))
  ;(window as unknown as { __TAURI_INTERNALS__: unknown }).__TAURI_INTERNALS__ = { invoke }
}
afterEach(() => {
  vi.unstubAllGlobals()
  delete (window as unknown as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
})

function portal(withInstaller: boolean, extra: Parameters<typeof mockApi>[1] = {}, protocols = true) {
  const session = fakeSession({ features: { ...fakeSession().features, protocols_available: protocols ? ['sftp'] : [] } as never })
  return mockApi(session, {
    'GET /account/connection-info': { body: protocols ? connOn : connInfo },
    'GET /projects': { body: { items: [project()], next_cursor: null } },
    [`GET /projects/${P1}`]: { body: project() },
    [`GET /projects/${P1}/nodes`]: { body: listing([a102]) },
    'GET /uploads/config': { body: { tus_endpoint: '/uploads/', chunk_size_bytes: 33554432, max_concurrent_uploads: 3, metadata_keys: [] } },
    'GET /downloads/desktop.json': withInstaller ? { body: manifest } : { status: 404 },
    ...extra,
  })
}

describe('portalInstallerName', () => {
  it('names the portal, leaving out default ports', () => {
    expect(portalInstallerName({ protocol: 'http:', hostname: '192.168.1.50', port: '' })).toBe('EasyFTP-Setup--http--192.168.1.50.exe')
    expect(portalInstallerName({ protocol: 'http:', hostname: '192.168.1.50', port: '8080' })).toBe('EasyFTP-Setup--http--192.168.1.50--8080.exe')
    expect(portalInstallerName({ protocol: 'https:', hostname: 'files.acme.com', port: '443' })).toBe('EasyFTP-Setup--https--files.acme.com.exe')
    expect(portalInstallerName({ protocol: 'https:', hostname: 'files.acme.com', port: '' })).toBe('EasyFTP-Setup--https--files.acme.com.exe')
  })
})

describe('Windows app panel and menu', () => {
  it('shows the panel, download link and menu item when an installer is published, even with no drive access', async () => {
    portal(true, {}, false)
    renderAt('/account/connect')
    await screen.findByText('No drive or FTP access')
    expect(await screen.findByRole('heading', { name: 'EasyFTP for Windows' })).toBeInTheDocument()
    const a = screen.getByRole('link', { name: /Download for Windows/ })
    expect(a).toHaveAttribute('href', `/downloads/${manifest.file}`)
    expect(a.getAttribute('download')).toMatch(/^EasyFTP-Setup--https?--[^-]+.*\.exe$/)
    expect(screen.getByText(/Sign in with the same username and password as here/)).toBeInTheDocument()
    expect(screen.getByText(/More info/)).toBeInTheDocument()
    expect(screen.getByText(manifest.sha256)).toBeInTheDocument()
    expect(screen.getByText(/Version 1\.2\.0/)).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Account' }))
    expect(await screen.findByRole('menuitem', { name: /Get the Windows app/ })).toBeInTheDocument()
  })

  it('is hidden without desktop.json', async () => {
    portal(false)
    renderAt('/account/connect')
    await screen.findByText('Your username')
    expect(screen.queryByRole('heading', { name: 'EasyFTP for Windows' })).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: 'Account' }))
    await screen.findByRole('menuitem', { name: /Profile and password/ })
    expect(screen.queryByRole('menuitem', { name: /Get the Windows app/ })).toBeNull()
  })

  it('is hidden inside the app, which gets the desktop items instead', async () => {
    const calls = portal(true)
    inApp()
    renderAt('/account/connect')
    await screen.findByText('Your username')
    expect(screen.queryByRole('heading', { name: 'EasyFTP for Windows' })).toBeNull()
    expect(calls.some((c) => c.path === '/downloads/desktop.json')).toBe(false)
    await userEvent.click(screen.getByRole('button', { name: 'Account' }))
    expect(await screen.findByRole('menuitem', { name: 'Files open for editing' })).toBeInTheDocument()
    for (const n of ['Download folder…', 'Change portal', 'About this app']) expect(screen.getByRole('menuitem', { name: n })).toBeInTheDocument()
    expect(screen.queryByRole('menuitem', { name: /Get the Windows app/ })).toBeNull()
  })

  it('shows no desktop menu items in a normal browser', async () => {
    portal(false)
    renderAt('/account/connect')
    await userEvent.click(await screen.findByRole('button', { name: 'Account' }))
    await screen.findByRole('menuitem', { name: /Profile and password/ })
    expect(screen.queryByRole('menuitem', { name: 'Files open for editing' })).toBeNull()
  })
})

describe('Open in desktop app', () => {
  const openRow = async () => {
    await userEvent.click(await screen.findByRole('button', { name: `More actions for ${a102.name}` }))
  }

  it('is not offered in a browser', async () => {
    portal(false)
    renderAt(`/p/${P1}/files/`)
    await openRow()
    await screen.findByRole('menuitem', { name: /Download/ })
    expect(screen.queryByRole('menuitem', { name: /Open in desktop app/ })).toBeNull()
  })

  it.each([
    ['edit', 'Opened on your PC. Saves go back to the portal.'],
    ['readonly', 'Opened a read-only copy.'],
  ])('calls open_in_app and toasts %s', async (mode, text) => {
    portal(false)
    inApp(() => ({ mode }))
    renderAt(`/p/${P1}/files/`)
    await openRow()
    await userEvent.click(await screen.findByRole('menuitem', { name: /Open in desktop app/ }))
    await waitFor(() => expect(invoke).toHaveBeenCalledWith('open_in_app', { projectId: P1, path: a102.path }))
    expect(await screen.findByText(new RegExp(text.replace(/[.]/g, '\\.')))).toBeInTheDocument()
  })

  it('says nothing when cancelled and shows the message on rejection', async () => {
    portal(false)
    inApp(() => ({ mode: 'cancelled' }))
    renderAt(`/p/${P1}/files/`)
    await openRow()
    await userEvent.click(await screen.findByRole('menuitem', { name: /Open in desktop app/ }))
    await waitFor(() => expect(invoke).toHaveBeenCalledWith('open_in_app', expect.anything()))
    expect(screen.queryByText(/Opened/)).toBeNull()
  })

  it('shows the rejection message', async () => {
    portal(false)
    inApp((cmd) => {
      if (cmd === 'open_in_app') throw 'Windows has no program for .xyz files.'
      return null
    })
    renderAt(`/p/${P1}/files/`)
    await openRow()
    await userEvent.click(await screen.findByRole('menuitem', { name: /Open in desktop app/ }))
    expect(await screen.findByText('Windows has no program for .xyz files.')).toBeInTheDocument()
  })

  it('is on the preview toolbar', async () => {
    portal(false, { [`GET /projects/${P1}/nodes/by-path`]: { body: { ...a102, breadcrumbs: [], project: { id: P1, name: 'Riverside' } } } })
    inApp(() => ({ mode: 'edit' }))
    renderAt(`/p/${P1}/preview/A-102%20Plan.docx`)
    await userEvent.click(await screen.findByRole('button', { name: 'Open in desktop app' }))
    await waitFor(() => expect(invoke).toHaveBeenCalledWith('open_in_app', { projectId: P1, path: a102.path }))
  })
})

describe('Files open for editing', () => {
  const s = (over: Partial<EditSession>): EditSession => ({ nodeId: 'n1', projectId: P1, path: '/x.docx', name: 'x.docx', state: 'saved', message: null, lastSavedAt: new Date(Date.now() - 120_000).toISOString(), pending: false, ...over })

  async function openDialog(list: EditSession[], extra?: (cmd: string) => unknown) {
    portal(false)
    inApp((cmd) => (cmd === 'edit_sessions' ? list : extra?.(cmd) ?? null))
    renderAt('/account')
    await userEvent.click(await screen.findByRole('button', { name: 'Account' }))
    await userEvent.click(await screen.findByRole('menuitem', { name: 'Files open for editing' }))
    return await screen.findByRole('dialog', { name: /Files open for editing/ })
  }

  it('renders each state in plain words', async () => {
    const list = [
      s({ nodeId: 'a', name: 'a.docx' }),
      s({ nodeId: 'b', name: 'b.docx', state: 'uploading', pending: true }),
      s({ nodeId: 'c', name: 'c.docx', state: 'scanning' }),
      s({ nodeId: 'd', name: 'd.docx', state: 'conflict' }),
      s({ nodeId: 'e', name: 'e.docx', state: 'needs_signin' }),
      s({ nodeId: 'f', name: 'f.docx', state: 'blocked', message: 'This project is archived.' }),
    ]
    const d = await openDialog(list)
    for (const t of ['Saved 2 minutes ago', 'Uploading…', 'Being checked for viruses', 'Someone else changed it: choose what to do', 'Sign in again to finish saving', "Can't save: This project is archived."])
      expect(await within(d).findByText(t)).toBeInTheDocument()
    expect(within(d).getByRole('button', { name: 'Stop editing b.docx' })).toBeDisabled()
    expect(within(d).getByText(/A save is waiting/)).toBeInTheDocument()
    expect(within(d).getByRole('button', { name: 'Stop editing a.docx' })).toBeEnabled()
  })

  it('calls the right commands and polls every 3 seconds', async () => {
    const d = await openDialog([s({})])
    await userEvent.click(await within(d).findByRole('button', { name: 'Retry x.docx' }))
    await waitFor(() => expect(invoke).toHaveBeenCalledWith('retry_save', { nodeId: 'n1' }))
    await userEvent.click(within(d).getByRole('button', { name: /Save a copy of x.docx as/ }))
    await waitFor(() => expect(invoke).toHaveBeenCalledWith('save_copy_as', { nodeId: 'n1' }))
    await userEvent.click(within(d).getByRole('button', { name: 'Stop editing x.docx' }))
    await waitFor(() => expect(invoke).toHaveBeenCalledWith('stop_edit', { nodeId: 'n1' }))
    const before = invoke.mock.calls.filter((c) => c[0] === 'edit_sessions').length
    await act(async () => {
      await new Promise((r) => setTimeout(r, 3300))
    })
    expect(invoke.mock.calls.filter((c) => c[0] === 'edit_sessions').length).toBeGreaterThan(before)
  }, 15000)

  it('shows and changes the download folder, about, and confirms before changing portal', async () => {
    portal(false)
    inApp((cmd) => {
      if (cmd === 'download_folder') return { folder: 'C:\\Users\\Dana\\Downloads\\EasyFTP' }
      if (cmd === 'set_download_folder') return { folder: 'D:\\Plans' }
      if (cmd === 'desktop_info') return { appVersion: '1.2.0', portal: 'http://192.168.1.50', secure: false, update: { version: '1.3.0', file: 'EasyFTP-Setup-1.3.0-x64.exe' } }
      return null
    })
    renderAt('/account')
    const menu = async (name: string) => {
      await userEvent.click(await screen.findByRole('button', { name: 'Account' }))
      await userEvent.click(await screen.findByRole('menuitem', { name }))
    }
    await menu('Download folder…')
    expect(await screen.findByText('C:\\Users\\Dana\\Downloads\\EasyFTP')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Change…' }))
    expect(await screen.findByText('D:\\Plans')).toBeInTheDocument()
    await userEvent.click(screen.getAllByRole('button', { name: 'Close' }).at(-1)!)
    await menu('About this app')
    expect(await screen.findByText(/version 1\.2\.0/)).toBeInTheDocument()
    expect(screen.getByText('Update available: version 1.3.0')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Download' })).toHaveAttribute('href', '/downloads/EasyFTP-Setup-1.3.0-x64.exe')
    await userEvent.click(screen.getAllByRole('button', { name: 'Close' }).at(-1)!)
    await menu('Change portal')
    expect(invoke).not.toHaveBeenCalledWith('change_portal', undefined)
    await userEvent.click(await screen.findByRole('button', { name: 'Change portal' }))
    await waitFor(() => expect(invoke).toHaveBeenCalledWith('change_portal', undefined))
  })
})
