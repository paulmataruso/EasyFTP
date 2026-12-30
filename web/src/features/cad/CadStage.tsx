// SPDX-License-Identifier: AGPL-3.0-only

import { Component, Suspense, type ComponentType, type ReactNode } from 'react'
import { Progress } from '../../components/ui'
import { canDownload, formatBytes, type Node } from '../files/format'
import { CadInfoCard } from './CadInfoCard'
import { sizeLimit, sourceUrl, type ViewerProps } from './source'
import { hasWebGL } from './webgl'
import './cad.css'

class CadBoundary extends Component<{ node: Node; children: ReactNode }, { error: Error | null }> {
  state: { error: Error | null } = { error: null }

  static getDerivedStateFromError(error: unknown) {
    return { error: error instanceof Error ? error : new Error(String(error)) }
  }

  render() {
    if (!this.state.error) return this.props.children
    return <CadInfoCard node={this.props.node} message="This file couldn’t be previewed. Download it to open it." detail={this.state.error.message} />
  }
}

/** Gates a viewer (permission, size, WebGL) and catches its failures. `view` is a lazy component. */
export function CadStage({ node, projectId, rev, view: View }: { node: Node; projectId: string; rev: string; view: ComponentType<ViewerProps> }) {
  if (!canDownload(node)) return <CadInfoCard node={node} message="You don’t have permission to open this file’s contents." />
  const limit = sizeLimit(node.name)
  if (limit !== undefined && (node.size_bytes ?? 0) > limit)
    return <CadInfoCard node={node} title="Too large to preview" message={`Files of this type preview up to ${formatBytes(limit)}. Download it instead.`} />
  if (!hasWebGL()) return <CadInfoCard node={node} message="This browser can’t show 3D or drawing graphics (WebGL is unavailable). Download the file to open it." />
  return (
    <CadBoundary key={`${node.id}:${rev}`} node={node}>
      <Suspense fallback={<Loading text="Loading viewer…" />}>
        <View node={node} projectId={projectId} url={sourceUrl(node.id, rev)} />
      </Suspense>
    </CadBoundary>
  )
}

export function Loading({ text }: { text: string }) {
  return (
    <div className="cad__loading" role="status">
      <Progress label={text} />
      <span>{text}</span>
    </div>
  )
}
