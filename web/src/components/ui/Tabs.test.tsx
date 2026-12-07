// SPDX-License-Identifier: AGPL-3.0-only

import { useState } from 'react'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { Tabs, TabPanel } from './Tabs'

const TABS = [
  { id: 'details', label: 'Details' },
  { id: 'versions', label: 'Versions', count: 3 },
  { id: 'activity', label: 'Activity' },
]

function Harness() {
  const [v, setV] = useState('details')
  return (
    <>
      <Tabs label="Sections" tabs={TABS} value={v} onChange={setV} idPrefix="t" />
      {TABS.map((t) => (
        <TabPanel key={t.id} idPrefix="t" tabId={t.id} value={v}>
          Panel {t.label}
        </TabPanel>
      ))}
    </>
  )
}

describe('Tabs', () => {
  it('uses a roving tabindex and links tabs to panels', () => {
    render(<Harness />)
    const tabs = screen.getAllByRole('tab')
    expect(tabs.map((t) => t.getAttribute('tabindex'))).toEqual(['0', '-1', '-1'])
    expect(tabs[0]).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByRole('tabpanel')).toHaveAccessibleName('Details')
    expect(screen.getByText('Panel Details')).toBeInTheDocument()
  })

  it('moves and selects with arrows, Home and End, wrapping at the ends', async () => {
    const user = userEvent.setup()
    render(<Harness />)
    screen.getByRole('tab', { name: 'Details' }).focus()
    await user.keyboard('{ArrowRight}')
    expect(screen.getByRole('tab', { name: /Versions/ })).toHaveFocus()
    expect(screen.getByRole('tab', { name: /Versions/ })).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByText('Panel Versions')).toBeInTheDocument()
    await user.keyboard('{End}')
    expect(screen.getByRole('tab', { name: 'Activity' })).toHaveFocus()
    await user.keyboard('{ArrowRight}')
    expect(screen.getByRole('tab', { name: 'Details' })).toHaveFocus()
    await user.keyboard('{ArrowLeft}')
    expect(screen.getByRole('tab', { name: 'Activity' })).toHaveFocus()
    await user.keyboard('{Home}')
    expect(screen.getByRole('tab', { name: 'Details' })).toHaveAttribute('aria-selected', 'true')
  })
})
