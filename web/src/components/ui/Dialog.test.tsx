// SPDX-License-Identifier: AGPL-3.0-only

import { useState } from 'react'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { Dialog } from './Dialog'

// jsdom may not implement the modal <dialog> API; provide a minimal version.
beforeAll(() => {
  const proto = HTMLDialogElement.prototype
  proto.showModal = function (this: HTMLDialogElement) {
    this.setAttribute('open', '')
  }
  proto.close = function (this: HTMLDialogElement) {
    this.removeAttribute('open')
    this.dispatchEvent(new Event('close'))
  }
})

function Harness() {
  const [open, setOpen] = useState(false)
  return (
    <>
      <button onClick={() => setOpen(true)}>Invite</button>
      <Dialog open={open} onClose={() => setOpen(false)} title="Invite member" footer={<button onClick={() => setOpen(false)}>Done</button>}>
        <label>
          Email <input />
        </label>
      </Dialog>
    </>
  )
}

describe('Dialog', () => {
  it('is labelled by its title, opens modally and focuses the first field', async () => {
    const user = userEvent.setup()
    render(<Harness />)
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Invite' }))
    const dialog = screen.getByRole('dialog', { name: 'Invite member' })
    expect(dialog).toHaveAttribute('open')
    expect(screen.getByLabelText('Email')).toHaveFocus()
  })

  it('closes from the close button and returns focus to the opener', async () => {
    const user = userEvent.setup()
    render(<Harness />)
    const opener = screen.getByRole('button', { name: 'Invite' })
    await user.click(opener)
    await user.click(screen.getByRole('button', { name: 'Close' }))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(opener).toHaveFocus()
  })

  it('closes on the cancel event (Escape) and returns focus', async () => {
    const user = userEvent.setup()
    render(<Harness />)
    const opener = screen.getByRole('button', { name: 'Invite' })
    await user.click(opener)
    screen.getByRole('dialog', { hidden: true }).dispatchEvent(new Event('cancel', { cancelable: true }))
    await screen.findByRole('button', { name: 'Invite' })
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(opener).toHaveFocus()
  })
})
