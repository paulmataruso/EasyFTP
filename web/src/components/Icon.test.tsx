// SPDX-License-Identifier: AGPL-3.0-only

import { render } from '@testing-library/react'
import { Icon } from './Icon'

describe('Icon', () => {
  it('references the sprite symbol and is decorative by default', () => {
    const { container } = render(<Icon name="house" size="lg" />)
    const svg = container.querySelector('svg')!
    expect(svg).toHaveClass('icon', 'icon--lg')
    expect(svg).toHaveAttribute('aria-hidden', 'true')
    expect(svg.querySelector('use')).toHaveAttribute('href', '/icons.svg#house')
  })
  it('is exposed when labelled', () => {
    const { getByRole } = render(<Icon name="bell" aria-label="Notifications" />)
    expect(getByRole('img', { name: 'Notifications' })).toBeInTheDocument()
  })
})
