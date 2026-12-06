import { useToast, type ToastApi } from '../../components/ui'

const silent: ToastApi = { show: () => 0, dismiss: () => undefined }

/** Toast API that degrades to a no-op when no ToastProvider is mounted (for example in isolated tests). */
export function useNotify(): ToastApi {
  try {
    return useToast()
  } catch {
    return silent
  }
}
