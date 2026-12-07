// SPDX-License-Identifier: AGPL-3.0-only
import { screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { mockApi, renderAt, staffSession } from '../../test/helpers'

afterEach(() => vi.unstubAllGlobals())

// Settings nav item is shown for security.manage / settings.manage, but /admin/settings always redirects to the protocols section.
it('staff with only settings.manage lands on a real settings section, not Not Found', async () => {
  mockApi(staffSession(['settings.manage', 'projects.view_all']), {
    'GET /admin/settings/*': { body: { section: 'sharing', version: 1 } },
  })
  renderAt('/admin/settings')
  expect(await screen.findByRole('heading', { name: 'Settings' })).toBeInTheDocument()
})
it('staff with only security.manage lands on a real settings section', async () => {
  mockApi(staffSession(['security.manage', 'projects.view_all']), { 'GET /admin/settings/*': { body: { section: 'security', version: 1 } } })
  renderAt('/admin/settings')
  expect(await screen.findByRole('heading', { name: 'Settings' })).toBeInTheDocument()
})
