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

import { ADMIN_ROUTES, APP_DIR, REDIRECT_ONLY } from './routes';

test('every page of the app directory is in the route list', () => {
  const listed = new Set(ADMIN_ROUTES.map((route) => route.pattern));
  const missing = appRoutes(APP_DIR).filter(
    (route) => !listed.has(route) && !REDIRECT_ONLY.has(route),
  );
  expect(missing).toEqual([]);
});

for (const route of ADMIN_ROUTES) {
  test(`axe: ${route.pattern}`, async ({ page, context, baseURL, problems }) => {
    if (route.signedIn) await signIn(context, baseURL!, 'admin');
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
