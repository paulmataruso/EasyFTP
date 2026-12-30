// SPDX-License-Identifier: AGPL-3.0-only

import { fireEvent, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it } from 'vitest'
import { PANES, type PaneConfig } from './panes'
import { ResizablePane } from './ResizablePane'

function setup(config: PaneConfig = PANES.tree) {
  const view = render(
    <div>
      <ResizablePane {...config}>
        <aside>Side</aside>
      </ResizablePane>
      <main className="pane-center">Content</main>
    </div>,
  )
  const splitter = screen.getByRole('separator', { name: config.label })
  return { ...view, splitter, pane: splitter.parentElement!, content: screen.getByRole('main') }
}
const widthOf = (pane: HTMLElement) => pane.style.getPropertyValue('--pane-w')
/** jsdom has no layout, so say how wide an element is. */
const lay = (el: HTMLElement, width: number) => Object.defineProperty(el, 'offsetWidth', { configurable: true, value: width })

function drag(el: HTMLElement, from: number, to: number) {
  fireEvent.pointerDown(el, { button: 0, pointerId: 1, clientX: from })
  fireEvent.pointerMove(el, { pointerId: 1, clientX: to })
  fireEvent.pointerUp(el, { pointerId: 1, clientX: to })
}

afterEach(() => localStorage.clear())

describe('ResizablePane', () => {
  it('is a focusable vertical separator with its range', () => {
    const { splitter } = setup()
    expect(splitter).toHaveAttribute('tabindex', '0')
    expect(splitter).toHaveAttribute('aria-orientation', 'vertical')
    expect(splitter).toHaveAttribute('aria-valuenow', '240')
    expect(splitter).toHaveAttribute('aria-valuemin', '180')
    expect(splitter).toHaveAttribute('aria-valuemax', '480')
  })

  it('resizes by dragging, within min and max, and remembers it', () => {
    const { splitter, pane } = setup()
    drag(splitter, 240, 300)
    expect(widthOf(pane)).toBe('300px')
    expect(splitter).toHaveAttribute('aria-valuenow', '300')
    expect(localStorage.getItem('ef-tree-w')).toBe('300')
    drag(splitter, 300, 2000)
    expect(widthOf(pane)).toBe('480px')
    drag(splitter, 480, -2000)
    expect(widthOf(pane)).toBe('180px')
    expect(localStorage.getItem('ef-tree-w')).toBe('180')
  })

  it('widens a right-hand pane when dragged or arrowed to the left', async () => {
    const user = userEvent.setup()
    const { splitter, pane } = setup(PANES.details)
    drag(splitter, 800, 760)
    expect(widthOf(pane)).toBe('380px')
    splitter.focus()
    await user.keyboard('{ArrowLeft}')
    expect(widthOf(pane)).toBe('396px')
    await user.keyboard('{ArrowRight}{ArrowRight}')
    expect(widthOf(pane)).toBe('364px')
  })

  it('marks the page while dragging and ignores other buttons', () => {
    const { splitter, pane } = setup()
    fireEvent.pointerDown(splitter, { button: 2, pointerId: 1, clientX: 0 })
    fireEvent.pointerMove(splitter, { pointerId: 1, clientX: 50 })
    expect(widthOf(pane)).toBe('240px')
    fireEvent.pointerDown(splitter, { button: 0, pointerId: 1, clientX: 0 })
    expect(document.body).toHaveClass('is-resizing')
    fireEvent.pointerCancel(splitter, { pointerId: 1 })
    expect(document.body).not.toHaveClass('is-resizing')
  })

  it('resizes from the keyboard, with Home and End', async () => {
    const user = userEvent.setup()
    const { splitter, pane } = setup()
    splitter.focus()
    await user.keyboard('{ArrowRight}')
    expect(widthOf(pane)).toBe('256px')
    await user.keyboard('{ArrowLeft}{ArrowLeft}')
    expect(widthOf(pane)).toBe('224px')
    await user.keyboard('{Shift>}{ArrowRight}{/Shift}')
    expect(widthOf(pane)).toBe('288px')
    await user.keyboard('{Home}')
    expect(widthOf(pane)).toBe('180px')
    await user.keyboard('{End}')
    expect(widthOf(pane)).toBe('480px')
    expect(localStorage.getItem('ef-tree-w')).toBe('480')
  })

  it('goes back to the default on double-click', () => {
    localStorage.setItem('ef-tree-w', '400')
    const { splitter, pane } = setup()
    fireEvent.doubleClick(splitter)
    expect(widthOf(pane)).toBe('240px')
    expect(localStorage.getItem('ef-tree-w')).toBeNull()
  })

  it.each([
    ['321', '321px'],
    ['9999', '480px'],
    ['1', '180px'],
    ['wide', '240px'],
  ])('restores a stored width of %s as %s', (saved, shown) => {
    localStorage.setItem('ef-tree-w', saved)
    const { pane } = setup()
    expect(widthOf(pane)).toBe(shown)
  })

  it('stops where the content would drop below its minimum', async () => {
    const user = userEvent.setup()
    const { splitter, pane, content } = setup()
    lay(pane, 240)
    lay(content, 400) // 40px to spare above the 360px the content keeps
    drag(splitter, 240, 700)
    expect(widthOf(pane)).toBe('280px')
    lay(pane, 240)
    splitter.focus()
    await user.keyboard('{End}')
    expect(widthOf(pane)).toBe('280px')
  })

  it('keeps the remembered width when a squeezed pane is only clicked', () => {
    localStorage.setItem('ef-tree-w', '400')
    const { splitter, pane } = setup()
    lay(pane, 200)
    drag(splitter, 100, 100)
    fireEvent.pointerDown(splitter, { button: 0, pointerId: 1, clientX: 0 })
    fireEvent.pointerUp(splitter, { pointerId: 1, clientX: 0 })
    expect(localStorage.getItem('ef-tree-w')).toBe('400')
  })
})
