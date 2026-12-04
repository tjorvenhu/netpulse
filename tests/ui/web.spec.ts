import { appUrl, expect, expectDemo, test } from './support';

test.describe('website', () => {
  test('health check answers', async ({ request }) => {
    const response = await request.get(`${appUrl('web')}/healthz`);
    expect(response.status()).toBe(200);
    expect(await response.json()).toEqual({ status: 'ok' });
  });

  test('home page loads without console errors', async ({ page, problems }) => {
    const response = await page.goto(`${appUrl('web')}/`);
    expect(response?.status()).toBe(200);
    await expectDemo(page);
    await expect(page.locator('main')).toBeVisible();
    await expect(page.locator('h1').first()).toBeVisible();
    // Let client components mount and their first requests settle.
    await page.waitForLoadState('networkidle').catch(() => undefined);
    expect(problems.uncaught).toEqual([]);
    expect(problems.console).toEqual([]);
  });

  const pages = [
    '/incidents',
    '/explore',
    '/networks',
    '/countries',
    '/services',
    '/ixps',
    '/dns',
    '/routing',
    '/coverage',
    '/community',
    '/status',
    '/about/measurements',
    '/about/measurements/report',
  ];
  for (const route of pages) {
    test(`${route} answers and renders`, async ({ page, problems }) => {
      const response = await page.goto(`${appUrl('web')}${route}`);
      expect(response?.status()).toBe(200);
      await expectDemo(page);
      await expect(page.locator('h1').first()).toBeVisible();
      expect(problems.uncaught).toEqual([]);
    });
  }

  test('an unknown path gives 404', async ({ page }) => {
    const response = await page.goto(`${appUrl('web')}/no-such-page`);
    expect(response?.status()).toBe(404);
  });
});
