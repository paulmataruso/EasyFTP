// SPDX-License-Identifier: AGPL-3.0-only

/// <reference types="vitest/config" />
import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import { cadLicenses, cadWorker } from './vite.cad.js'
import { pdfjsAssets } from './vite.pdfjs.js'

export default defineConfig({
  plugins: [react(), pdfjsAssets(), cadLicenses()],
  // CAD viewer workers and their .wasm go to /assets/cad-wasm/ (see vite.cad.js).
  worker: cadWorker,
  // The viewer libraries each depend on three; bundle one copy.
  resolve: { dedupe: ['three'] },
  // Dev server only: occt-import-js is CommonJS, so it must be pre-bundled for the module worker.
  optimizeDeps: { include: ['occt-import-js'] },
  server: { proxy: { '/api': 'http://127.0.0.1:8080' } },
  build: { outDir: 'dist' },
  test: {
    environment: 'jsdom',
    globals: true,
    setupFiles: ['./src/test/setup.ts'],
    css: false,
    exclude: ['e2e/**', 'node_modules/**', 'dist/**'],
  },
})
