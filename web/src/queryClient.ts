import { QueryClient } from '@tanstack/react-query'

// One client for the app; route guards (beforeLoad) read the session through it.
export const queryClient = new QueryClient({
  defaultOptions: { queries: { retry: (n, err) => n < 2 && !(err instanceof Error && 'status' in err && (err as { status: number }).status < 500) } },
})
