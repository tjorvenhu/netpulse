import {
  expect,
  expectClean,
  expectNoHorizontalScroll,
  resolvePath,
  settle,
  signIn,
  test,
} from '@netpulse/ui/e2e';

import { WEB_ROUTES } from './routes';

/** A small phone. Nothing on the website may scroll sideways, wide tables scroll in their box. */
test.use({ viewport: { width: 375, height: 740 }, isMobile: true, hasTouch: true });

for (const route of WEB_ROUTES) {
  test(`375 px: ${route.pattern}`, async ({ page, context, baseURL, problems }) => {
    if (route.signedIn) await signIn(context, baseURL!, 'web');
    const target = await resolvePath(page, route);
    const response = await page.goto(target);
    expect(response?.status()).toBe(200);
    await settle(page);
    await expect(page.locator('h1').first()).toBeVisible();
    await expectNoHorizontalScroll(page);
    expectClean(problems);
  });
}
