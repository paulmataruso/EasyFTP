// SPDX-License-Identifier: AGPL-3.0-only

export type ThemePref = 'light' | 'dark' | 'system'
export const THEME_KEY = 'ef-theme'

export function getThemePref(): ThemePref {
  try {
    const v = localStorage.getItem(THEME_KEY)
    if (v === 'light' || v === 'dark' || v === 'system') return v
  } catch {
    /* storage unavailable */
  }
  return 'system'
}

export function resolveTheme(pref: ThemePref): 'light' | 'dark' {
  if (pref !== 'system') return pref
  return window.matchMedia?.('(prefers-color-scheme: dark)').matches ? 'dark' : 'light'
}

/** Sets data-theme on <html>. "system" follows prefers-color-scheme and tracks changes. */
export function applyTheme(pref: ThemePref = getThemePref()): void {
  document.documentElement.dataset.theme = resolveTheme(pref)
}

export function setThemePref(pref: ThemePref): void {
  try {
    localStorage.setItem(THEME_KEY, pref)
  } catch {
    /* storage unavailable */
  }
  applyTheme(pref)
}

export function initTheme(): void {
  applyTheme()
  window.matchMedia?.('(prefers-color-scheme: dark)').addEventListener('change', () => {
    if (getThemePref() === 'system') applyTheme('system')
  })
}
