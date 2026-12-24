// SPDX-License-Identifier: AGPL-3.0-only

import { defineConfig, devices } from '@playwright/test';

// The tests start the binary that `make build` writes, one server per test.
export default defineConfig({
  testDir: 'e2e',
  globalSetup: './e2e/global-setup.ts',
  // One at a time, so the performance tests measure on an idle machine.
  workers: 1,
  timeout: 60_000,
  forbidOnly: !!process.env.CI,
  reporter: process.env.CI ? [['list'], ['html', { open: 'never' }]] : 'list',
  use: {
    trace: 'retain-on-failure',
    // Locally the installed Chrome, so nothing is downloaded; CI installs Chromium.
    ...devices['Desktop Chrome'],
    channel: process.env.PW_CHANNEL ?? (process.env.CI ? undefined : 'chrome'),
  },
});
