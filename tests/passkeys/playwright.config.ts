import { defineConfig, devices } from '@playwright/test';

/**
 * Passkey ceremonies in a real browser: Chromium's virtual authenticator against the real
 * server and both apps (global-setup.ts starts them on free ports).
 *
 *   pnpm --filter @netpulse/passkey-e2e e2e
 *
 * Needs the development databases (docker compose -p netpulse-dev -f
 * infrastructure/docker/compose.dev.yml up -d) and Go; skips itself without the databases.
 * The logs of server and apps land in logs/.
 */
export default defineConfig({
  testDir: '.',
  globalSetup: './global-setup.ts',
  timeout: 60_000,
  expect: { timeout: 15_000 },
  forbidOnly: Boolean(process.env['CI']),
  retries: 0,
  workers: 3,
  reporter: process.env['CI'] ? [['list'], ['html', { open: 'never' }]] : [['list']],
  use: {
    ...devices['Desktop Chrome'],
    trace: 'retain-on-failure',
  },
  projects: [
    // Creates the contributor accounts through the registration of the website.
    { name: 'signup', testMatch: /signup\.setup\.ts/ },
    { name: 'website', testMatch: /website\.spec\.ts/, dependencies: ['signup'] },
    { name: 'german', testMatch: /german\.spec\.ts/, dependencies: ['signup'] },
    { name: 'operations-center', testMatch: /admin\.spec\.ts/ },
  ],
});
