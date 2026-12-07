// SPDX-License-Identifier: AGPL-3.0-only

import { act, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { ToastProvider, useToast } from './Toast'

function Trigger({ onUndo }: { onUndo?: () => void }) {
  const toast = useToast()
  return (
    <button onClick={() => toast.show({ message: 'Moved 3 items', actionLabel: 'Undo', onAction: onUndo, duration: 1000 })}>
      Go
    </button>
  )
}

describe('Toast', () => {
  afterEach(() => vi.useRealTimers())

  it('has the live region before any toast and announces messages inside it', async () => {
    const user = userEvent.setup()
    render(
      <ToastProvider>
        <Trigger />
      </ToastProvider>,
    )
    const region = screen.getByRole('status')
    expect(region).toHaveAttribute('aria-live', 'polite')
    expect(region).toBeEmptyDOMElement()
    await user.click(screen.getByRole('button', { name: 'Go' }))
    expect(region).toHaveTextContent('Moved 3 items')
  })

  it('runs the action and dismisses', async () => {
    const user = userEvent.setup()
    const onUndo = vi.fn()
    render(
      <ToastProvider>
        <Trigger onUndo={onUndo} />
      </ToastProvider>,
    )
    await user.click(screen.getByRole('button', { name: 'Go' }))
    await user.click(screen.getByRole('button', { name: 'Undo' }))
    expect(onUndo).toHaveBeenCalled()
    expect(screen.queryByText('Moved 3 items')).not.toBeInTheDocument()
  })

  it('auto-dismisses after its duration', () => {
    vi.useFakeTimers()
    render(
      <ToastProvider>
        <Trigger />
      </ToastProvider>,
    )
    act(() => screen.getByRole('button', { name: 'Go' }).click())
    expect(screen.getByText('Moved 3 items')).toBeInTheDocument()
    act(() => {
      vi.advanceTimersByTime(1100)
    })
    expect(screen.queryByText('Moved 3 items')).not.toBeInTheDocument()
  })
})
