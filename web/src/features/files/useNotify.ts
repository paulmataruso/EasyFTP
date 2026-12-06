import { ToastProvider, useToast, type ToastApi } from '../../components/ui'
import { createElement, type ReactNode } from 'react'

const silent: ToastApi = { show: () => 0, dismiss: () => undefined }

/** Toast API that degrades to a no-op when no ToastProvider is mounted. */
export function useNotify(): ToastApi {
  try {
    return useToast()
  } catch {
    return silent
  }
}

/** Gives a screen its own toast region (the shell does not mount one). */
export function Toasts({ children }: { children: ReactNode }) {
  return createElement(ToastProvider, null, children)
}
