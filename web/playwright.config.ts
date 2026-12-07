// SPDX-License-Identifier: AGPL-3.0-only

import { defineConfig } from '@playwright/test'

// Acceptance tests against a running stack: BASE_URL=http://127.0.0.1:PORT npm run e2e
export default defineConfig({
  testDir: './e2e',
  timeout: 120_000,
  expect: { timeout: 15_000 },
  fullyParallel: false,
  workers: 1,
  reporter: [['list']],
  use: {
    actionTimeout: 15_000,
    navigationTimeout: 30_000,
    baseURL: process.env.BASE_URL ?? 'http://127.0.0.1:8080',
    viewport: { width: 1280, height: 800 },
    // The new headless mode (full Chromium) is needed for the built-in PDF viewer to render.
    channel: 'chromium',
    acceptDownloads: true,
    // Only for the screenshot stack, whose HTTPS certificate comes from Caddy's internal CA.
    ignoreHTTPSErrors: process.env.PW_IGNORE_HTTPS_ERRORS === '1',
    trace: 'retain-on-failure',
    screenshot: 'only-on-failure',
  },
  outputDir: process.env.E2E_OUT ?? 'test-results',
})
