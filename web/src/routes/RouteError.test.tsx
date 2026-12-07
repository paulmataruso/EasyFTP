// SPDX-License-Identifier: AGPL-3.0-only
import { screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'
import { fakeSession } from '../test/session'
import { mockApi, renderAt } from '../test/helpers'

afterEach(() => vi.unstubAllGlobals())

it('a page that throws renders an error panel inside the shell, and navigation recovers', async () => {
  vi.spyOn(console, 'error').mockImplementation(() => undefined)
  // Recent page receives a malformed body (items is not a list), so rendering throws.
  mockApi(fakeSession(), { 'GET /recent': { body: { items: 'oops', next_cursor: null } }, 'GET /projects': { body: { items: [], next_cursor: null } } })
  renderAt('/recent')
  expect(await screen.findByText("This page couldn't be shown")).toBeInTheDocument()
  expect(screen.getByRole('navigation', { name: 'Workspace' })).toBeInTheDocument()
  expect(screen.getByRole('button', { name: 'Try again' })).toBeInTheDocument()
  expect(screen.getByRole('link', { name: 'Go home' })).toHaveAttribute('href', '/')
  // The sidebar still works, and leaving the broken page clears the error.
  await userEvent.click(screen.getByRole('link', { name: 'Starred' }))
  expect(await screen.findByRole('heading', { name: 'Starred' })).toBeInTheDocument()
  vi.restoreAllMocks()
})
