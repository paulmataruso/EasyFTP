// SPDX-License-Identifier: AGPL-3.0-only

declare module 'occt-import-js' {
  interface OcctMesh {
    color?: [number, number, number]
    attributes: { position: { array: number[] }; normal?: { array: number[] } }
    index: { array: number[] }
  }
  interface Occt {
    ReadStepFile(content: Uint8Array, params: null): { success: boolean; meshes: OcctMesh[] }
    ReadIgesFile(content: Uint8Array, params: null): { success: boolean; meshes: OcctMesh[] }
  }
  export default function occtimportjs(options?: { locateFile?: (path: string) => string }): Promise<Occt>
}

declare module 'dxf-viewer/src/DxfWorker.js' {
  export class DxfWorker {
    constructor(worker: unknown, isWorker: boolean)
  }
}
