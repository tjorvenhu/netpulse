import { endlessAnimations, expect, expectClean, settle, signIn, test } from '@netpulse/ui/e2e';

/** prefers-reduced-motion turns every loop off in the console, live pages included. */
test.use({ reducedMotion: 'reduce' });

for (const path of ['/', '/nodes', '/health', '/scheduler', '/queues', '/logs']) {
  test(`no endless animation on ${path}`, async ({ page, context, baseURL, problems }) => {
    await signIn(context, baseURL!, 'admin');
    await page.goto(path);
    await settle(page);
    expect(await endlessAnimations(page)).toEqual([]);
    expectClean(problems);
  });
}

test('the console keeps its dark scheme under a light preference', async ({
  page,
  context,
  baseURL,
}) => {
  await signIn(context, baseURL!, 'admin');
  await page.emulateMedia({ colorScheme: 'light' });
  await page.goto('/');
  await settle(page);
  const applied = await page.evaluate(() => getComputedStyle(document.documentElement).colorScheme);
  expect(applied).toBe('dark');
});
