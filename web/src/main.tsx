// SPDX-License-Identifier: AGPL-3.0-only

import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { QueryClientProvider } from '@tanstack/react-query'
import { RouterProvider } from '@tanstack/react-router'
import './styles/tokens.css'
import './styles/app.css'
import './styles/screens.css'
import './styles/panes.css'
import { initTheme } from './theme'
import { queryClient } from './queryClient'
import { router } from './router'
import { ToastProvider } from './components/ui'

initTheme()


createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <ToastProvider>
        <RouterProvider router={router} />
      </ToastProvider>
    </QueryClientProvider>
  </StrictMode>,
)
