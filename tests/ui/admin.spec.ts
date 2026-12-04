import { appUrl, expect, expectDemo, test } from './support';

// The demo accepts these. Source: packages/api-client/src/demo/contract.ts.
const EMAIL = 'operator@demo.example';
const PASSWORD = 'demo-password';
const CODE = '000000';

test.describe('operations center', () => {
  test('health check answers', async ({ request }) => {
    const response = await request.get(`${appUrl('admin')}/healthz`);
    expect(response.status()).toBe(200);
  });

  test('without a session the console sends to the sign-in', async ({ page }) => {
    await page.goto(`${appUrl('admin')}/nodes`);
    await expect(page).toHaveURL(/\/login(\?|$)/);
    await expect(page.locator('input[name="email"]')).toBeVisible();
  });

  test('sign-in with second factor leads to the overview, then nodes load', async ({
    page,
    problems,
  }) => {
    const base = appUrl('admin');
    await page.goto(`${base}/login`);
    await expectDemo(page);

    await page.locator('input[name="email"]').fill(EMAIL);
    await page.locator('input[name="password"]').fill(PASSWORD);
    await page.locator('form button[type="submit"]').click();

    const code = page.locator('input[name="code"]');
    await expect(code).toBeVisible();
    await code.fill(CODE);
    await page.locator('form button[type="submit"]').click();

    await expect(page).toHaveURL(`${base}/`);
    await expect(page.locator('h1').first()).toBeVisible();
    await expectDemo(page);

    const response = await page.goto(`${base}/nodes`);
    expect(response?.status()).toBe(200);
    await expect(page.locator('h1').first()).toBeVisible();
    await expect(page.getByRole('grid').first().getByRole('gridcell').first()).toBeVisible();

    expect(problems.uncaught).toEqual([]);
    // A prefetch that fails is a link to a page that does not exist yet. Reported, not fatal:
    // the operator sees nothing of it until the link is followed.
    const prefetch = problems.console.filter((text) => text.includes('?_rsc='));
    for (const text of prefetch) {
      test.info().annotations.push({ type: 'warning', description: text });
      console.warn(`warning: ${text}`);
    }
    expect(problems.console.filter((text) => !prefetch.includes(text))).toEqual([]);
  });
});
