import {
  appRoutes,
  expect,
  expectAccessible,
  expectClean,
  expectDemo,
  GLOBE_KNOWN_ISSUES,
  resolvePath,
  settle,
  signIn,
  test,
} from '@netpulse/ui/e2e';

import { APP_DIR, WEB_ROUTES } from './routes';

test('every page of the app directory is in the route list', () => {
  const listed = new Set(WEB_ROUTES.map((route) => route.pattern));
  expect(appRoutes(APP_DIR).filter((route) => !listed.has(route))).toEqual([]);
});

for (const route of WEB_ROUTES) {
  test(`axe: ${route.pattern}`, async ({ page, context, baseURL, problems }) => {
    if (route.signedIn) await signIn(context, baseURL!, 'web');
    const target = await resolvePath(page, route);
    const response = await page.goto(target);
    expect(response?.status()).toBe(200);
    await expectDemo(page);
    await settle(page);
    await expect(page.locator('h1').first()).toBeVisible();
    await expectAccessible(page, { known: GLOBE_KNOWN_ISSUES });
    expectClean(problems);
  });
}
