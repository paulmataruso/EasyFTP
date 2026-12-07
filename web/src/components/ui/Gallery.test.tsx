// SPDX-License-Identifier: AGPL-3.0-only

import { render, screen } from '@testing-library/react'
import { Gallery } from './Gallery'

describe('Gallery', () => {
  it('renders every section without errors', () => {
    render(<Gallery />)
    expect(screen.getByRole('heading', { level: 1, name: 'Component gallery' })).toBeInTheDocument()
    expect(screen.getByRole('region', { name: 'Uploads' })).toBeInTheDocument()
    expect(screen.getAllByRole('region').length).toBeGreaterThan(8)
  })
})
