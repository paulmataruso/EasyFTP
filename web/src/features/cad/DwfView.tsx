// SPDX-License-Identifier: AGPL-3.0-only

import 'dwf-viewer/styles.css'
import { useEffect, useRef, useState } from 'react'
import { Badge, Banner } from '../../components/ui'
import { CadInfoCard } from './CadInfoCard'
import { Loading } from './CadStage'
import { checkDwfBudget, DwfTooLargeError, inflateBudget, limitInflation } from './dwfBudget'
import { createDwfViewer } from './dwfViewerHandle'
import { fetchBytes, type ViewerProps } from './source'

const LABELS = { page: 'Page', fit: 'Fit', warnings: 'warnings', parsing: 'Reading file…', open: 'No file', failed: 'Could not draw the page', model: 'Model structure', nodes: 'nodes' }

/** DWF and DWFx (dwf-viewer, AGPL-3.0), on the main thread and without its WebAssembly rasteriser. */
export default function DwfView({ node, url }: ViewerProps) {
  const host = useRef<HTMLDivElement>(null)
  const [state, setState] = useState<{ url: string; problems?: string[]; error?: unknown } | null>(null)

  useEffect(() => {
    const el = host.current!
    const abort = new AbortController()
    let handle: ReturnType<typeof createDwfViewer> | null = null
    const run = async () => {
      const buffer = await fetchBytes(url, abort.signal)
      // Before the viewer sees the file: it has no limit of its own.
      await checkDwfBudget(new Uint8Array(buffer))
      if (abort.signal.aborted) return
      handle = createDwfViewer(el, { preferWasm: false, labels: LABELS })
      const { viewer } = handle
      viewer.pageSelect.setAttribute('aria-label', 'Page')
      for (const button of viewer.root.querySelectorAll('button')) {
        if (button.textContent === '+') button.setAttribute('aria-label', 'Zoom in')
        if (button.textContent === '−') button.setAttribute('aria-label', 'Zoom out')
      }
      // Still limited while loading: models hold further compressed streams that only the viewer finds.
      const budget = inflateBudget()
      const restore = limitInflation(budget)
      try {
        await viewer.load(buffer, { fileName: node.name })
      } finally {
        restore()
        // The viewer swallows some inflate errors, and keeps going after an unmount.
        if (abort.signal.aborted) handle.release()
      }
      if (abort.signal.aborted) return
      if (budget.exceeded) throw new DwfTooLargeError()
      const doc = viewer.getDocument()
      const found = [...(doc?.diagnostics ?? []), ...(doc?.pageData.flatMap((p) => p.diagnostics) ?? [])].filter((d) => d.level !== 'info').map((d) => d.message)
      // An unrecognised file still yields an empty placeholder page.
      if (!doc?.pageData.length || doc.kind === 'unknown') throw new Error(found[0] ?? 'No pages could be read from this file.')
      setState({ url, problems: [...new Set(found)] })
    }
    run().catch((error: unknown) => {
      if (!abort.signal.aborted) setState({ url, error })
    })
    return () => {
      abort.abort()
      handle?.release()
      el.replaceChildren()
    }
  }, [url, node.name])

  const current = state?.url === url ? state : null
  if (current?.error instanceof DwfTooLargeError) return <CadInfoCard node={node} title="Too large to preview" message={`${current.error.message} Download it instead.`} />
  if (current?.error) throw current.error instanceof Error ? current.error : new Error(String(current.error))
  const problems = current?.problems ?? []

  return (
    <div className="cad">
      <div className="cad__toolbar">
        <Badge>Experimental</Badge>
        <span className="cad__hint">DWF preview is experimental and may not draw everything. Download the file for the exact original.</span>
      </div>
      {problems.length > 0 && (
        <Banner tone="warning" bar>
          <details>
            <summary>
              {problems.length} {problems.length === 1 ? 'problem' : 'problems'} reading this file
            </summary>
            <ul className="cad__problems">
              {problems.slice(0, 20).map((p) => (
                <li key={p}>{p}</li>
              ))}
            </ul>
          </details>
        </Banner>
      )}
      <div className="cad__view">
        <div ref={host} className="cad__host cad__dwf" role="group" aria-label={`Drawing ${node.name}`} tabIndex={0} />
        {!current && <Loading text="Loading drawing…" />}
      </div>
    </div>
  )
}
