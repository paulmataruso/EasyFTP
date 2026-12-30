// SPDX-License-Identifier: AGPL-3.0-only

// STEP and IGES tessellation (OpenCascade, LGPL-2.1) off the main thread.
import occtimportjs from 'occt-import-js'
import wasmUrl from 'occt-import-js/dist/occt-import-js.wasm?url'
import { geometryBudget, partBuffers, type MeshPart } from './parts'

const scope = self as unknown as { onmessage: (e: MessageEvent) => void; postMessage(message: unknown, transfer?: ArrayBuffer[]): void }

scope.onmessage = async (e: MessageEvent<{ buffer: ArrayBuffer; format: 'step' | 'iges' }>) => {
  try {
    const occt = await occtimportjs({ locateFile: () => wasmUrl })
    const bytes = new Uint8Array(e.data.buffer)
    const result = e.data.format === 'iges' ? occt.ReadIgesFile(bytes, null) : occt.ReadStepFile(bytes, null)
    if (!result.success) throw new Error('The file could not be read as a CAD model.')
    const spend = geometryBudget()
    for (const m of result.meshes) spend(m.attributes.position.array.length / 3, m.index.array.length)
    const parts: MeshPart[] = result.meshes.map((m) => ({
      positions: Float32Array.from(m.attributes.position.array),
      normals: m.attributes.normal ? Float32Array.from(m.attributes.normal.array) : undefined,
      indices: Uint32Array.from(m.index.array),
      // Pure black is what a file without colours yields (common in IGES); use the default instead.
      color: m.color?.some((c) => c > 0) ? m.color : undefined,
    }))
    scope.postMessage({ parts }, partBuffers(parts))
  } catch (error) {
    scope.postMessage({ error: error instanceof Error ? error.message : String(error) })
  }
}
