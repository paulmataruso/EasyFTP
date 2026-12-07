// SPDX-License-Identifier: AGPL-3.0-only

import { useState } from 'react'
import { act, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { DataTable, type SortState } from './DataTable'

interface Row {
  id: string
  name: string
  size: number
}
const ROWS: Row[] = ['Alpha', 'Bravo', 'Charlie', 'Delta', 'Echo'].map((name, i) => ({ id: name.toLowerCase(), name, size: i }))

function Harness({ onSort, onActivate }: { onSort?: (s: SortState) => void; onActivate?: (r: Row) => void }) {
  const [selected, setSelected] = useState<ReadonlySet<string>>(new Set())
  const [sort, setSort] = useState<SortState | undefined>({ columnId: 'name', direction: 'ascending' })
  return (
    <DataTable
      label="Files"
      rows={ROWS}
      getRowId={(r) => r.id}
      getRowLabel={(r) => r.name}
      selectedIds={selected}
      onSelectionChange={setSelected}
      sort={sort}
      onSortChange={(s) => {
        setSort(s)
        onSort?.(s)
      }}
      onRowActivate={onActivate}
      rowActions={(r) => <button aria-label={`More actions for ${r.name}`}>…</button>}
      columns={[
        { id: 'name', header: 'Name', sortable: true, cell: (r) => r.name },
        { id: 'size', header: 'Size', sortable: true, numeric: true, cell: (r) => r.size },
      ]}
    />
  )
}

const rowOf = (name: string) => screen.getByText(name).closest('tr')!

describe('DataTable', () => {
  it('exposes aria-sort and toggles direction from the keyboard', async () => {
    const user = userEvent.setup()
    const onSort = vi.fn()
    render(<Harness onSort={onSort} />)
    const name = screen.getByRole('columnheader', { name: /Name/ })
    expect(name).toHaveAttribute('aria-sort', 'ascending')
    expect(screen.getByRole('columnheader', { name: /Size/ })).toHaveAttribute('aria-sort', 'none')
    await user.click(within(name).getByRole('button'))
    expect(name).toHaveAttribute('aria-sort', 'descending')
    within(name).getByRole('button').focus()
    await user.keyboard('{Enter}')
    expect(onSort).toHaveBeenLastCalledWith({ columnId: 'name', direction: 'ascending' })
    await user.click(within(screen.getByRole('columnheader', { name: /Size/ })).getByRole('button'))
    expect(onSort).toHaveBeenLastCalledWith({ columnId: 'size', direction: 'ascending' })
  })

  it('selects rows with checkboxes, and shift-click selects a range', async () => {
    const user = userEvent.setup()
    render(<Harness />)
    await user.click(screen.getByRole('checkbox', { name: 'Select Bravo' }))
    expect(rowOf('Bravo')).toHaveAttribute('aria-selected', 'true')
    await user.keyboard('{Shift>}')
    await user.click(screen.getByRole('checkbox', { name: 'Select Delta' }))
    await user.keyboard('{/Shift}')
    for (const n of ['Bravo', 'Charlie', 'Delta']) expect(rowOf(n)).toHaveAttribute('aria-selected', 'true')
    expect(rowOf('Alpha')).toHaveAttribute('aria-selected', 'false')
    expect(rowOf('Echo')).toHaveAttribute('aria-selected', 'false')
  })

  it('select-all shows the mixed state and clears or fills', async () => {
    const user = userEvent.setup()
    render(<Harness />)
    const all = screen.getByRole('checkbox', { name: 'Select all' })
    await user.click(screen.getByRole('checkbox', { name: 'Select Alpha' }))
    expect(all).toHaveAttribute('aria-checked', 'mixed')
    expect(all).toHaveClass('is-mixed')
    await user.click(all) // mixed clears
    expect(all).not.toBeChecked()
    await user.click(all)
    expect(all).toBeChecked()
    expect(rowOf('Echo')).toHaveAttribute('aria-selected', 'true')
  })

  it('moves between rows with arrow keys, toggles with Space and activates with Enter', async () => {
    const user = userEvent.setup()
    const onActivate = vi.fn()
    render(<Harness onActivate={onActivate} />)
    act(() => rowOf('Alpha').focus())
    await user.keyboard('{ArrowDown}{ArrowDown}')
    expect(rowOf('Charlie')).toHaveFocus()
    expect(rowOf('Charlie')).toHaveAttribute('tabindex', '0')
    expect(rowOf('Alpha')).toHaveAttribute('tabindex', '-1')
    await user.keyboard(' ')
    expect(rowOf('Charlie')).toHaveAttribute('aria-selected', 'true')
    await user.keyboard('{Enter}')
    expect(onActivate).toHaveBeenCalledWith(expect.objectContaining({ id: 'charlie' }))
    await user.keyboard('{End}')
    expect(rowOf('Echo')).toHaveFocus()
    await user.keyboard('{Shift>}{ArrowUp}{/Shift}')
    // Range runs from the anchor (Charlie) to the focused row (Delta).
    expect(rowOf('Charlie')).toHaveAttribute('aria-selected', 'true')
    expect(rowOf('Delta')).toHaveAttribute('aria-selected', 'true')
    expect(rowOf('Echo')).toHaveAttribute('aria-selected', 'false')
  })
})
