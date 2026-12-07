// SPDX-License-Identifier: AGPL-3.0-only
import { afterEach, expect, it, vi } from 'vitest'
import { reloadBranding, type Branding } from './branding'

afterEach(() => vi.unstubAllGlobals())

const tok = { action_bg: '#111111', action_fg: '#ffffff', link: '#222222', selection_bg: '#333333', selection_fg: '#444444' }
const body = (name: string) => ({ company_name: name, brand_color: '#123456', tokens: { light: tok, dark: tok }, logo_url: null, logo_dark_url: null, support_email: null, support_phone: null })

it('reloadBranding pulls the newly published branding into the running app', async () => {
  const { renderHook, waitFor } = await import('@testing-library/react')
  const { useBranding } = await import('./branding')
  let name = 'Old Co'
  vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify(body(name)), { headers: { 'Content-Type': 'application/json' } })))
  const { result } = renderHook(() => useBranding())
  name = 'New Co'
  await reloadBranding()
  await waitFor(() => expect((result.current as Branding).companyName).toBe('New Co'))
})
