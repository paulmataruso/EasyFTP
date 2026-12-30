// SPDX-License-Identifier: AGPL-3.0-only

// DXF fetch, parse and geometry building (dxf-viewer, MPL-2.0) off the main thread. This is what
// DxfViewer.SetupWorker() does, imported directly so the worker does not also carry the renderer.
import { DxfWorker } from 'dxf-viewer/src/DxfWorker.js'

new DxfWorker(self, true)
