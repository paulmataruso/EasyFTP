// SPDX-License-Identifier: AGPL-3.0-only

// IFC parsing (web-ifc, MPL-2.0) off the main thread. Single-threaded: plain HTTP has no SharedArrayBuffer.
import { IfcAPI } from 'web-ifc'
import wasmUrl from 'web-ifc/web-ifc.wasm?url'
import { parseModel } from './ifcParse'
import { groupBuffers } from './mergeIfc'

const scope = self as unknown as { onmessage: (e: MessageEvent) => void; postMessage(message: unknown, transfer?: ArrayBuffer[]): void }

scope.onmessage = async (e: MessageEvent<{ buffer: ArrayBuffer }>) => {
  try {
    scope.postMessage({ progress: 'Opening building model…' })
    const api = new IfcAPI()
    await api.Init(() => wasmUrl, true)
    const model = api.OpenModel(new Uint8Array(e.data.buffer), { COORDINATE_TO_ORIGIN: true })
    if (model < 0) throw new Error('The file could not be read as an IFC model.')
    const data = parseModel(api, model, (done, total) => scope.postMessage({ progress: `Building geometry… ${done.toLocaleString()} of ${total.toLocaleString()} elements` }))
    api.CloseModel(model)
    scope.postMessage({ model: data }, groupBuffers(data.groups))
  } catch (error) {
    scope.postMessage({ error: error instanceof Error ? error.message : String(error) })
  }
}
