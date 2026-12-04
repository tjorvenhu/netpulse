import { defineConfig, devices } from '@playwright/test';

/**
 * Browser suites of the operations center in demo mode: accessibility, keyboard, German texts,
 * hostile input, motion and small screens. The global setup builds the app with
 * NEXT_PUBLIC_NETPULSE_DEMO=1 and starts it on a free port. No backend, no Internet.
 *
 *   pnpm --filter @netpulse/admin test:e2e
 *   NETPULSE_E2E_SKIP_BUILD=1 pnpm --filter @netpulse/admin test:e2e   # reuse a demo build
 */
export default defineConfig({
  testDir: './e2e',
  testMatch: /.*\.e2e\.ts/,
  globalSetup: './e2e/global-setup.ts',
  timeout: 90_000,
  expect: { timeout: 15_000 },
  fullyParallel: true,
  forbidOnly: Boolean(process.env['CI']),
  retries: process.env['CI'] ? 1 : 0,
  reporter: process.env['CI'] ? [['list'], ['html', { open: 'never' }]] : [['list']],
  use: {
    ...devices['Desktop Chrome'],
    locale: 'en-US',
    timezoneId: 'UTC',
    reducedMotion: 'reduce',
    trace: 'retain-on-failure',
  },
});
