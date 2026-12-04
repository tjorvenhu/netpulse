import {
  expect,
  expectClean,
  expectNoHorizontalScroll,
  resolvePath,
  settle,
  signIn,
  test,
} from '@netpulse/ui/e2e';

import { ADMIN_ROUTES } from './routes';

/**
 * A small phone. The page itself never scrolls sideways; the data tables of the console scroll
 * inside their own box.
 */
test.use({ viewport: { width: 375, height: 740 }, isMobile: true, hasTouch: true });

for (const route of ADMIN_ROUTES) {
  test(`375 px: ${route.pattern}`, async ({ page, context, baseURL, problems }) => {
    if (route.signedIn) await signIn(context, baseURL!, 'admin');
    const target = await resolvePath(page, route);
    const response = await page.goto(target);
    expect(response?.status()).toBe(200);
    await settle(page);
    await expect(page.locator('h1').first()).toBeVisible();
    await expectNoHorizontalScroll(page);
    expectClean(problems);
  });
}
