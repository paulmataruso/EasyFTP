// SPDX-License-Identifier: AGPL-3.0-only

// The only module that touches pdf.js. The library (legacy build: signers may use any
// browser) and its worker are separate, same-origin chunks fetched on first use.
import workerUrl from 'pdfjs-dist/legacy/build/pdf.worker.min.mjs?url'

export interface PdfDocument {
  /** Size of each page at scale 1, after crop box and rotation. */
  pages: { width: number; height: number }[]
  /** Draws a 1-based page into the canvas, about pixelWidth wide. */
  render(page: number, canvas: HTMLCanvasElement, pixelWidth: number): { done: Promise<void>; cancel: () => void }
  destroy(): void
}

const MAX_WIDTH = 2000
const MAX_PIXELS = 8_000_000

export async function openPdf(data: ArrayBuffer): Promise<PdfDocument> {
  const pdfjs = await import('pdfjs-dist/legacy/build/pdf.mjs')
  pdfjs.GlobalWorkerOptions.workerSrc = workerUrl
  const base = new URL('/pdfjs/', window.location.origin).href
  const task = pdfjs.getDocument({
    data: new Uint8Array(data),
    cMapUrl: `${base}cmaps/`,
    cMapPacked: true,
    standardFontDataUrl: `${base}standard_fonts/`,
    iccUrl: `${base}iccs/`,
    wasmUrl: `${base}wasm/`,
    // The content security policy does not allow WebAssembly; use the script decoders.
    useWasm: false,
  })
  const doc = await task.promise
  const pages: PdfDocument['pages'] = []
  for (let n = 1; n <= doc.numPages; n++) {
    const { width, height } = (await doc.getPage(n)).getViewport({ scale: 1 })
    pages.push({ width, height })
  }
  return {
    pages,
    render(n, canvas, pixelWidth) {
      let cancelled = false
      let render: { cancel: () => void; promise: Promise<void> } | undefined
      const done = doc.getPage(n).then(async (page) => {
        if (cancelled) return
        const one = page.getViewport({ scale: 1 })
        const scale = Math.min(Math.min(pixelWidth, MAX_WIDTH) / one.width, Math.sqrt(MAX_PIXELS / (one.width * one.height)))
        const viewport = page.getViewport({ scale })
        canvas.width = Math.floor(viewport.width)
        canvas.height = Math.floor(viewport.height)
        render = page.render({ canvas, viewport })
        await render.promise
      })
      return {
        done,
        cancel() {
          cancelled = true
          render?.cancel()
        },
      }
    },
    destroy: () => void task.destroy(),
  }
}
