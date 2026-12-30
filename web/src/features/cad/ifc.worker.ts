// SPDX-License-Identifier: AGPL-3.0-only

// IFC parsing (web-ifc, MPL-2.0) off the main thread. Single-threaded: plain HTTP has no SharedArrayBuffer.
import { IfcAPI } from 'web-ifc'
import wasmUrl from 'web-ifc/web-ifc.wasm?url'
import { mergeByColor, type IfcPiece } from './mergeIfc'
import { geometryBudget, partBuffers } from './parts'

const scope = self as unknown as { onmessage: (e: MessageEvent) => void; postMessage(message: unknown, transfer?: ArrayBuffer[]): void }

scope.onmessage = async (e: MessageEvent<{ buffer: ArrayBuffer }>) => {
  try {
    const api = new IfcAPI()
    await api.Init(() => wasmUrl, true)
    const model = api.OpenModel(new Uint8Array(e.data.buffer), { COORDINATE_TO_ORIGIN: true })
    if (model < 0) throw new Error('The file could not be read as an IFC model.')
    const pieces: IfcPiece[] = []
    const spend = geometryBudget()
    api.StreamAllMeshes(model, (mesh) => {
      for (let i = 0; i < mesh.geometries.size(); i++) {
        const placed = mesh.geometries.get(i)
        const geometry = api.GetGeometry(model, placed.geometryExpressID)
        // Six floats per vertex. A throw ends the stream; the worker is then discarded.
        spend(geometry.GetVertexDataSize() / 6, geometry.GetIndexDataSize())
        const vertices = api.GetVertexArray(geometry.GetVertexData(), geometry.GetVertexDataSize())
        const indices = api.GetIndexArray(geometry.GetIndexData(), geometry.GetIndexDataSize())
        // Copies: the arrays above are views into the WebAssembly heap.
        pieces.push({ vertices: vertices.slice(), indices: indices.slice(), matrix: Array.from(placed.flatTransformation), color: placed.color })
        geometry.delete()
      }
    })
    api.CloseModel(model)
    const parts = mergeByColor(pieces)
    scope.postMessage({ parts }, partBuffers(parts))
  } catch (error) {
    scope.postMessage({ error: error instanceof Error ? error.message : String(error) })
  }
}
