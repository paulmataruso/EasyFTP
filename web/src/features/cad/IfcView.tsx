// SPDX-License-Identifier: AGPL-3.0-only

import { useCallback } from 'react'
import { buildGroup } from './build'
import { runMeshWorker } from './runWorker'
import { fetchBytes, type ViewerProps } from './source'
import { ThreeCanvas } from './ThreeCanvas'

export default function IfcView({ node, url }: ViewerProps) {
  const load = useCallback(
    async (signal: AbortSignal) => {
      const buffer = await fetchBytes(url, signal)
      const worker = new Worker(new URL('./ifc.worker.ts', import.meta.url), { type: 'module' })
      return buildGroup(await runMeshWorker(worker, { buffer }, signal))
    },
    [url],
  )
  return <ThreeCanvas label={`Building model ${node.name}`} loadingText="Reading building model… this can take a while." load={load} />
}
