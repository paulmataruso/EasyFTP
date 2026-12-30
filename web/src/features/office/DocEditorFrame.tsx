// SPDX-License-Identifier: AGPL-3.0-only

// Loads the Document Server's api.js and mounts DocsAPI.DocEditor. The editor replaces
// the element it is given with an iframe, so that element is made here and not by React.

import { useEffect, useRef, useState, type ReactNode } from 'react'
import { Banner, Button } from '../../components/ui'
import type { OfficeSession } from './api'

interface DocEditorInstance {
  destroyEditor: () => void
}
interface DocsApi {
  DocEditor: new (placeholderId: string, config: Record<string, unknown>) => DocEditorInstance
}
declare global {
  interface Window {
    DocsAPI?: DocsApi
  }
}

let seq = 0

interface Props {
  session: OfficeSession
  title: string
  onClose: () => void
  /** Open a new session: the document changed or loading failed. */
  onReload: () => void
  /** Another way to see the file, offered when the editor fails. */
  fallback?: ReactNode
}

export function DocEditorFrame({ session, title, onClose, onReload, fallback }: Props) {
  const host = useRef<HTMLDivElement>(null)
  const [ready, setReady] = useState(false)
  const [failed, setFailed] = useState(false)
  const [problem, setProblem] = useState<string | null>(null)
  const callbacks = useRef({ onClose, onReload })
  useEffect(() => {
    callbacks.current = { onClose, onReload }
  })

  useEffect(() => {
    const box = host.current
    if (!box) return
    let editor: DocEditorInstance | undefined
    let live = true
    const holder = document.createElement('div')
    holder.id = `office-editor-${++seq}`
    box.appendChild(holder)
    const script = document.createElement('script')
    script.src = session.api_script_url
    script.onload = () => {
      if (!live) return
      if (!window.DocsAPI) return setFailed(true)
      try {
        editor = new window.DocsAPI.DocEditor(holder.id, {
          ...session.config,
          width: '100%',
          height: '100%',
          events: {
            onAppReady: () => live && setReady(true),
            onDocumentReady: () => live && setReady(true),
            onError: (e: { data?: { errorDescription?: string } }) => {
              if (!live) return
              setReady(true)
              setProblem(e?.data?.errorDescription || 'Something went wrong in the editor.')
            },
            onRequestClose: () => callbacks.current.onClose(),
            onOutdatedVersion: () => callbacks.current.onReload(),
          },
        })
      } catch {
        setFailed(true)
      }
    }
    script.onerror = () => live && setFailed(true)
    document.head.appendChild(script)
    return () => {
      live = false
      try {
        editor?.destroyEditor()
      } catch {
        /* already gone */
      }
      script.remove()
      box.replaceChildren()
    }
  }, [session])

  return (
    <>
      {problem && (
        <Banner tone="warning" bar actions={fallback}>
          {problem}
        </Banner>
      )}
      <div className="office__stage">
        <div ref={host} className="office__host" role="region" aria-label={`Editor for ${title}`} />
        {!ready && !failed && (
          <div className="office__cover" role="status">
            Opening the editor{'…'}
          </div>
        )}
        {failed && (
          <div className="office__cover">
            <Banner
              tone="danger"
              actions={
                <>
                  <Button size="sm" onClick={onReload}>
                    Try again
                  </Button>
                  {fallback}
                </>
              }
            >
              The editor couldn{'’'}t be loaded. Check your connection and try again.
            </Banner>
          </div>
        )}
      </div>
    </>
  )
}
