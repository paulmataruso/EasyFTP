// SPDX-License-Identifier: AGPL-3.0-only

import { useQuery } from '@tanstack/react-query'
import { isDesktopApp } from './bridge'

export interface InstallerInfo {
  version: string
  file: string
  sha256: string
  size: number
  released_at: string
}

/** The published Windows installer, or null when there is none (404 or any error). Never runs inside the app. */
export async function fetchInstaller(): Promise<InstallerInfo | null> {
  try {
    const res = await fetch(new URL('/downloads/desktop.json', window.location.href).toString(), { cache: 'no-cache' })
    if (!res.ok) return null
    const j = (await res.json()) as Partial<InstallerInfo>
    if (!j || typeof j.file !== 'string' || typeof j.version !== 'string') return null
    return { version: j.version, file: j.file, sha256: j.sha256 ?? '', size: j.size ?? 0, released_at: j.released_at ?? '' }
  } catch {
    return null
  }
}

export function useInstaller(): InstallerInfo | null {
  const q = useQuery({
    queryKey: ['desktop', 'installer'],
    queryFn: fetchInstaller,
    enabled: !isDesktopApp(),
    staleTime: 10 * 60_000,
    retry: false,
  })
  return q.data ?? null
}

/** EasyFTP-Setup--<scheme>--<host>[--<port>].exe: names the portal so the app can pre-fill its address. */
export function portalInstallerName(loc: Pick<Location, 'protocol' | 'hostname' | 'port'> = window.location): string {
  const scheme = loc.protocol.replace(':', '')
  const port = loc.port && loc.port !== '80' && loc.port !== '443' ? `--${loc.port}` : ''
  return `EasyFTP-Setup--${scheme}--${loc.hostname}${port}.exe`
}
