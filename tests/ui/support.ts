import { test as base, expect, type Page } from '@playwright/test';

export { expect };

export function appUrl(app: 'web' | 'admin'): string {
  const url = process.env[app === 'web' ? 'NETPULSE_UI_WEB_URL' : 'NETPULSE_UI_ADMIN_URL'];
  if (!url) throw new Error('the global setup did not start the apps');
  return url;
}

/** Console errors and uncaught exceptions of a page, collected while a test runs. */
export interface Problems {
  console: string[];
  uncaught: string[];
}

function watch(page: Page): Problems {
  const problems: Problems = { console: [], uncaught: [] };
  page.on('console', (message) => {
    if (message.type() !== 'error') return;
    // "Failed to load resource" names no URL in its text.
    const { url } = message.location();
    problems.console.push(url ? `${message.text()} (${url})` : message.text());
  });
  page.on('pageerror', (error) => problems.uncaught.push(String(error)));
  return problems;
}

export const test = base.extend<{ problems: Problems }>({
  problems: async ({ page }, use) => {
    await use(watch(page));
  },
});

/** The demo banner proves that the app runs as a demo build and not against a real API. */
export async function expectDemo(page: Page) {
  await expect(page.locator('[data-demo-banner="true"]').first()).toBeVisible();
}
