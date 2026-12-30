// SPDX-License-Identifier: AGPL-3.0-only

import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { fetchPdfBytes } from './api'
import { openPdf, type PdfDocument } from './pdf'

/** Downloads and opens a PDF; the document is released when the component goes away. */
export function usePdf(url: string) {
  const [attempt, setAttempt] = useState(0)
  const key = `${attempt}:${url}`
  const [state, setState] = useState<{ key: string; doc?: PdfDocument; error?: unknown }>({ key })
  useEffect(() => {
    const abort = new AbortController()
    let opened: PdfDocument | undefined
    fetchPdfBytes(url, abort.signal)
      .then(openPdf)
      .then((doc) => {
        if (abort.signal.aborted) return doc.destroy()
        opened = doc
        setState({ key, doc })
      })
      .catch((error: unknown) => {
        if (!abort.signal.aborted) setState({ key, error })
      })
    return () => {
      abort.abort()
      opened?.destroy()
    }
  }, [url, key])
  const retry = useCallback(() => setAttempt((n) => n + 1), [])
  const current = state.key === key ? state : undefined
  return { doc: current?.doc, error: current?.error, retry }
}

/** One page at the width of its container, drawn when it comes near the screen. Children overlay the page. */
export function PdfPage({ doc, page, children }: { doc: PdfDocument; page: number; children?: ReactNode }) {
  const host = useRef<HTMLDivElement>(null)
  const canvasHost = useRef<HTMLDivElement>(null)
  const [near, setNear] = useState(typeof IntersectionObserver === 'undefined')
  const [failed, setFailed] = useState(false)
  const size = doc.pages[page - 1]!

  useEffect(() => {
    const el = host.current
    if (!el || near || typeof IntersectionObserver === 'undefined') return
    const io = new IntersectionObserver((entries) => entries.some((e) => e.isIntersecting) && setNear(true), { rootMargin: '600px' })
    io.observe(el)
    return () => io.disconnect()
  }, [near])

  useEffect(() => {
    const target = canvasHost.current
    if (!near || !target) return
    // A fresh canvas each time: pdf.js refuses two renders into one.
    const canvas = document.createElement('canvas')
    let live = true
    const width = (target.clientWidth || 800) * Math.min(window.devicePixelRatio || 1, 2)
    const task = doc.render(page, canvas, width)
    task.done
      .then(() => {
        if (!live) return
        setFailed(false)
        target.replaceChildren(canvas)
      })
      .catch(() => live && setFailed(true))
    return () => {
      live = false
      task.cancel()
    }
  }, [near, doc, page])

  return (
    <div ref={host} className="pdfpage" style={{ aspectRatio: `${size.width} / ${size.height}`, '--page-ratio': size.width / size.height } as React.CSSProperties} role="group" aria-label={`Page ${page} of ${doc.pages.length}`}>
      <div ref={canvasHost} className="pdfpage__canvas" />
      {failed && <p className="pdfpage__error">This page could not be shown.</p>}
      {children}
    </div>
  )
}
