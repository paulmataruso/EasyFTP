// SPDX-License-Identifier: AGPL-3.0-only

import { describe, expect, it } from 'vitest'
import { applyBrandTokens } from './branding'

describe('applyBrandTokens', () => {
  it('writes the derived tokens as --brand-* custom properties', () => {
    const t = { action_bg: '#111111', action_fg: '#ffffff', link: '#222222', selection_bg: '#333333', selection_fg: '#444444', action_bg_hover: '#0a0a0a', border: '#555555' }
    applyBrandTokens({ brand_color: '#123456', tokens: { light: t, dark: { ...t, action_bg: '#999999' } } })
    const css = document.getElementById('brand-tokens')?.textContent ?? ''
    expect(css).toContain('--brand:#123456')
    expect(css).toContain('--brand-bg:#111111')
    expect(css).toContain('--brand-bg-dark:#999999')
    expect(css).toContain('--brand-bg-hover:#0a0a0a')
    applyBrandTokens({ brand_color: '#654321', tokens: { light: t, dark: t } })
    expect(document.querySelectorAll('#brand-tokens')).toHaveLength(1)
  })
})
