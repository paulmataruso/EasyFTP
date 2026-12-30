// SPDX-License-Identifier: AGPL-3.0-only

import type { ReactNode } from 'react'
import { Button, EmptyState } from '../../components/ui'
import { downloadFile } from '../files/actions'
import { canDownload, formatBytes, type Node } from '../files/format'
import { extensionOf } from './source'

/** Shown instead of a viewer when the file cannot be previewed. */
export function CadInfoCard({
  node,
  title = 'Preview unavailable',
  message,
  detail,
  action,
  children,
}: {
  node: Node
  title?: string
  message: string
  detail?: string
  /** An extra button, before Download. */
  action?: ReactNode
  /** Extra content under the message. */
  children?: ReactNode
}) {
  const ext = extensionOf(node.name)
  return (
    <EmptyState
      icon="file"
      title={title}
      actions={
        action || canDownload(node) ? (
          <>
            {action}
            {canDownload(node) && (
              <Button variant="primary" icon="download" onClick={() => downloadFile(node)}>
                Download
              </Button>
            )}
          </>
        ) : undefined
      }
    >
      <span className="cad-card__file">{node.name}</span>
      <span className="cad-card__meta">
        {ext ? `${ext.toUpperCase()} file` : 'File'} · {formatBytes(node.size_bytes)}
      </span>
      <span className="cad-card__meta">{message}</span>
      {detail && <span className="cad-card__meta cad-card__detail">{detail}</span>}
      {children}
    </EmptyState>
  )
}
