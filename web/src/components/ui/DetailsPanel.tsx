// SPDX-License-Identifier: AGPL-3.0-only

import type { ReactNode } from 'react'
import { Icon } from '../Icon'
import { IconButton } from './Button'
import { Tabs, TabPanel, type TabDef } from './Tabs'

export interface KeyValueItem {
  key: string
  value: ReactNode
}

export function KeyValue({ items, wide }: { items: KeyValueItem[]; wide?: boolean }) {
  return (
    <dl className={wide ? 'kv kv--wide' : 'kv'}>
      {items.map((it) => (
        <div key={it.key} style={{ display: 'contents' }}>
          <dt>{it.key}</dt>
          <dd>{it.value}</dd>
        </div>
      ))}
    </dl>
  )
}

export interface DetailsTab extends TabDef {
  content: ReactNode
}

export interface DetailsPanelProps {
  id?: string
  title: string
  /** Icon id and optional file-type class (e.g. "ft-pdf"). */
  icon?: string
  iconClassName?: string
  onClose?: () => void
  preview?: ReactNode
  /** Buttons shown under the preview. */
  actions?: ReactNode
  tabs: DetailsTab[]
  activeTab: string
  onTabChange: (id: string) => void
}

export function DetailsPanel({
  id,
  title,
  icon,
  iconClassName,
  onClose,
  preview,
  actions,
  tabs,
  activeTab,
  onTabChange,
}: DetailsPanelProps) {
  const prefix = `${id ?? 'details'}-tabs`
  return (
    <aside className="details" id={id} aria-label={`Details for ${title}`}>
      <div className="details__head">
        {icon && <Icon name={icon} size="lg" className={iconClassName} />}
        <h2>{title}</h2>
        {onClose && <IconButton icon="x" size="sm" aria-label="Close details" onClick={onClose} />}
      </div>
      {preview && <div className="details__preview">{preview}</div>}
      {actions && <div className="details__actions">{actions}</div>}
      <Tabs variant="inset" label="Details sections" tabs={tabs} value={activeTab} onChange={onTabChange} idPrefix={prefix} />
      <div className="details__body">
        {tabs.map((t) => (
          <TabPanel key={t.id} idPrefix={prefix} tabId={t.id} value={activeTab}>
            {t.content}
          </TabPanel>
        ))}
      </div>
    </aside>
  )
}
