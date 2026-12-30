// SPDX-License-Identifier: AGPL-3.0-only

import { IconButton } from '../../components/ui'
import { TREE_ID } from './FolderTree'

export function TreeToggle({ open, onChange }: { open: boolean; onChange: (open: boolean) => void }) {
  return <IconButton icon="panel-left" aria-label="Folder tree" aria-controls={open ? TREE_ID : undefined} aria-expanded={open} aria-pressed={open} active={open} onClick={() => onChange(!open)} />
}
