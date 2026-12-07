// SPDX-License-Identifier: AGPL-3.0-only

import { Icon } from '../Icon'

export interface DropOverlayProps {
  /** Number of files being dragged, when known. */
  fileCount?: number
  /** The exact destination, e.g. "Riverside Clinic Expansion › 02 Drawings › Architectural". */
  destination: string
  /** Extra line, e.g. the versioning note. */
  note?: string
}

/** Place inside a `position: relative` content area. Names its destination for screen readers too. */
export function DropOverlay({ fileCount, destination, note }: DropOverlayProps) {
  const what = fileCount == null ? 'Drop files to upload to' : `Drop ${fileCount} ${fileCount === 1 ? 'file' : 'files'} to upload to`
  return (
    <div className="drop-overlay" role="status" aria-live="polite">
      <div className="drop-overlay__card">
        <Icon name="cloud-upload" />
        <span className="meta">{what}</span>
        <span className="dest">{destination}</span>
        {note && <span className="meta">{note}</span>}
      </div>
    </div>
  )
}
