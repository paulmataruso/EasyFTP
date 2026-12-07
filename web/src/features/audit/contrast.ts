// SPDX-License-Identifier: AGPL-3.0-only

/** WCAG 2.2 contrast, computed in the browser so the form can warn before anything is saved. */

export function parseHex(input: string): [number, number, number] | null {
  const m = /^#?([0-9a-f]{6})$/i.exec(input.trim())
  if (!m) return null
  const n = parseInt(m[1]!, 16)
  return [(n >> 16) & 255, (n >> 8) & 255, n & 255]
}

export const normalizeHex = (input: string): string | null => {
  const rgb = parseHex(input)
  return rgb ? '#' + rgb.map((v) => v.toString(16).padStart(2, '0')).join('').toUpperCase() : null
}

function channel(v: number): number {
  const c = v / 255
  return c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4
}

export function luminance(hex: string): number {
  const rgb = parseHex(hex)
  if (!rgb) return 0
  return 0.2126 * channel(rgb[0]) + 0.7152 * channel(rgb[1]) + 0.0722 * channel(rgb[2])
}

export function contrastRatio(a: string, b: string): number {
  const la = luminance(a)
  const lb = luminance(b)
  return (Math.max(la, lb) + 0.05) / (Math.min(la, lb) + 0.05)
}

export type Level = 'AAA' | 'AA' | 'fail'

/** Normal-size text thresholds: 7 for AAA, 4.5 for AA. */
export const levelOf = (ratio: number): Level => (ratio >= 7 ? 'AAA' : ratio >= 4.5 ? 'AA' : 'fail')

export const LIGHT_CANVAS = '#FFFFFF'
export const DARK_CANVAS = '#131619'

export interface Check {
  id: string
  title: string
  use: string
  swatchHex: string
  pair: string
  ratio: number
  level: Level
}

interface Tokens {
  action_bg: string
  action_fg: string
  link: string
  selection_bg: string
  selection_fg: string
}

export function checksFor(theme: 'light' | 'dark', t: Tokens): Check[] {
  const canvas = theme === 'light' ? LIGHT_CANVAS : DARK_CANVAS
  const mk = (id: string, title: string, use: string, swatchHex: string, pair: string, fg: string, bg: string): Check => {
    const ratio = contrastRatio(fg, bg)
    return { id, title, use, swatchHex, pair, ratio, level: levelOf(ratio) }
  }
  return [
    mk('buttons', 'Buttons', 'Fills for buttons and the active marker', t.action_bg, 'Button text', t.action_fg, t.action_bg),
    mk('links', 'Text and links', `Brand-coloured text on ${theme === 'light' ? 'white' : 'the dark background'}`, t.link, `On ${theme === 'light' ? 'white' : 'dark'}`, t.link, canvas),
    mk('selection', 'Selection', 'Selected rows and the active menu item', t.selection_bg, 'Text on it', t.selection_fg, t.selection_bg),
  ]
}
