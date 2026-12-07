// SPDX-License-Identifier: AGPL-3.0-only

import type { ReactNode } from 'react'
import { Icon } from './Icon'

export function EmptyState({ icon, title, children }: { icon: string; title: string; children?: ReactNode }) {
  return (
    <div className="empty empty--tight">
      <Icon name={icon} />
      <h2>{title}</h2>
      {children && <p>{children}</p>}
    </div>
  )
}
