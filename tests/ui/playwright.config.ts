import { defineConfig, devices } from '@playwright/test';

/**
 * Smoke tests of the website and the operations center in demo mode. The global setup builds
 * both apps with NEXT_PUBLIC_NETPULSE_DEMO=1 and starts them on free ports.
 *
 *   pnpm test:ui
 */
export default defineConfig({
  testDir: '.',
  testMatch: /.*\.spec\.ts/,
  globalSetup: './global-setup.ts',
  timeout: 60_000,
  expect: { timeout: 15_000 },
  fullyParallel: true,
  forbidOnly: Boolean(process.env['CI']),
  retries: process.env['CI'] ? 1 : 0,
  reporter: process.env['CI'] ? [['list'], ['html', { open: 'never' }]] : [['list']],
  use: {
    ...devices['Desktop Chrome'],
    locale: 'en-US',
    reducedMotion: 'reduce',
    trace: 'retain-on-failure',
  },
});
