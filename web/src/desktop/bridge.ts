// SPDX-License-Identifier: AGPL-3.0-only

// Typed wrappers around the native commands the Windows app exposes to the portal.
// Everything here is inert in a normal browser: nothing calls invoke unless isDesktopApp() is true.

export interface DesktopInfo {
  appVersion: string
  portal: string
  secure: boolean
  update: null | { version: string; file: string }
}

export type EditState = 'watching' | 'uploading' | 'scanning' | 'saved' | 'conflict' | 'needs_signin' | 'blocked' | 'error'

export interface EditSession {
  nodeId: string
  projectId: string
  path: string
  name: string
  state: EditState
  message: string | null
  lastSavedAt: string | null
  pending: boolean
}

export type OpenMode = 'edit' | 'readonly' | 'cancelled'

interface TauriInternals {
  invoke: (cmd: string, args?: Record<string, unknown>) => Promise<unknown>
}

declare global {
  interface Window {
    __TAURI_INTERNALS__?: TauriInternals
  }
}

/** True only inside the EasyFTP Windows app. Checked on every call so tests can switch it. */
export const isDesktopApp = (): boolean => typeof window !== 'undefined' && !!window.__TAURI_INTERNALS__

function invoke<T>(cmd: string, args?: Record<string, unknown>): Promise<T> {
  const t = typeof window !== 'undefined' ? window.__TAURI_INTERNALS__ : undefined
  if (!t) return Promise.reject(new Error('This only works in the EasyFTP Windows app.'))
  return t.invoke(cmd, args) as Promise<T>
}

export const desktopInfo = () => invoke<DesktopInfo>('desktop_info')
export const openInApp = (projectId: string, path: string) => invoke<{ mode: OpenMode }>('open_in_app', { projectId, path })
export const editSessions = () => invoke<EditSession[]>('edit_sessions')
export const stopEdit = (nodeId: string) => invoke<null>('stop_edit', { nodeId })
export const retrySave = (nodeId: string) => invoke<null>('retry_save', { nodeId })
export const saveCopyAs = (nodeId: string) => invoke<null>('save_copy_as', { nodeId })
export const downloadFolder = () => invoke<{ folder: string }>('download_folder')
export const setDownloadFolder = () => invoke<{ folder: string } | null>('set_download_folder')
export const changePortal = () => invoke<null>('change_portal')

/** The message to show for a rejected command: the shell sends plain-language strings. */
export function bridgeError(e: unknown, fallback = 'Something went wrong in the app. Please try again.'): string {
  if (typeof e === 'string' && e.trim()) return e
  if (e instanceof Error && e.message) return e.message
  return fallback
}
