// SPDX-License-Identifier: AGPL-3.0-only

import { useState } from 'react'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { PasswordField, Switch, TextField } from './Forms'

describe('Switch', () => {
  it('is a switch role that toggles with click and Space', async () => {
    const user = userEvent.setup()
    function S() {
      const [on, setOn] = useState(false)
      return <Switch label="Share links" checked={on} onChange={(e) => setOn(e.target.checked)} />
    }
    render(<S />)
    const sw = screen.getByRole('switch', { name: 'Share links' })
    expect(sw).not.toBeChecked()
    await user.click(sw)
    expect(sw).toBeChecked()
    sw.focus()
    await user.keyboard(' ')
    expect(sw).not.toBeChecked()
  })
  it('respects disabled', async () => {
    const user = userEvent.setup()
    render(<Switch label="Locked" disabled defaultChecked />)
    await user.click(screen.getByRole('switch', { name: 'Locked' }))
    expect(screen.getByRole('switch', { name: 'Locked' })).toBeChecked()
  })
})

describe('PasswordField', () => {
  it('hides by default and toggles visibility with an accessible button', async () => {
    const user = userEvent.setup()
    render(<PasswordField label="Password" />)
    const input = screen.getByLabelText('Password')
    expect(input).toHaveAttribute('type', 'password')
    await user.click(screen.getByRole('button', { name: 'Show password' }))
    expect(input).toHaveAttribute('type', 'text')
    expect(screen.getByRole('button', { name: 'Hide password' })).toHaveAttribute('aria-pressed', 'true')
    await user.click(screen.getByRole('button', { name: 'Hide password' }))
    expect(input).toHaveAttribute('type', 'password')
  })
  it('links help and error text to the input', () => {
    render(<PasswordField label="Password" error="Too short" help="At least 12 characters" />)
    const input = screen.getByLabelText('Password')
    expect(input).toHaveAttribute('aria-invalid', 'true')
    expect(input).toHaveAccessibleDescription('Too short At least 12 characters')
  })
})

describe('TextField', () => {
  it('labels the input', () => {
    render(<TextField label="Company name" defaultValue="Northgate" />)
    expect(screen.getByLabelText('Company name')).toHaveValue('Northgate')
  })
})
