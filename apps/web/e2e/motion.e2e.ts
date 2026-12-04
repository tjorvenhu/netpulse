import type { Page } from '@playwright/test';

import {
  endlessAnimations,
  expect,
  expectAccessible,
  expectClean,
  GLOBE_KNOWN_ISSUES,
  settle,
  test,
} from '@netpulse/ui/e2e';

/**
 * prefers-reduced-motion turns every loop off and stops the idle rotation of the globe. The
 * site has one color scheme (dark); a light preference must not produce a half-light page.
 */

const PAGES = ['/', '/incidents', '/countries', '/status', '/community', '/explore'];

/** Position readout of the globe, bottom left. It changes when the camera moves. */
async function globePosition(page: Page): Promise<string> {
  return (await page.locator('[data-globe-readout] dd').first().textContent()) ?? '';
}

async function waitForGlobe(page: Page) {
  await expect(page.locator('[data-globe-ready="true"]').first()).toBeVisible({ timeout: 30_000 });
}

test.describe('reduced motion', () => {
  test.use({ reducedMotion: 'reduce' });

  for (const path of PAGES) {
    test(`no endless animation on ${path}`, async ({ page, problems }) => {
      await page.goto(path);
      await settle(page);
      expect(await endlessAnimations(page)).toEqual([]);
      expectClean(problems);
    });
  }

  test('the globe does not turn by itself', async ({ page }) => {
    await page.goto('/');
    await waitForGlobe(page);
    const before = await globePosition(page);
    await page.waitForTimeout(1_500);
    expect(await globePosition(page)).toBe(before);
  });
});

test.describe('motion allowed', () => {
  test.use({ reducedMotion: 'no-preference' });

  // Proves that the check above can fail: without the preference the idle globe turns.
  test('the idle globe turns', async ({ page }) => {
    await page.goto('/');
    await waitForGlobe(page);
    test.skip(
      (await page.locator('[data-globe-mode="3d"]').count()) === 0,
      'no WebGL here: the 2D map has no idle rotation',
    );
    const before = await globePosition(page);
    await expect.poll(() => globePosition(page), { timeout: 10_000 }).not.toBe(before);
  });
});

test.describe('color scheme', () => {
  for (const scheme of ['light', 'dark'] as const) {
    test(`a ${scheme} preference keeps the dark design readable`, async ({ page }) => {
      await page.emulateMedia({ colorScheme: scheme });
      await page.goto('/');
      await settle(page);
      const applied = await page.evaluate(
        () => getComputedStyle(document.documentElement).colorScheme,
      );
      expect(applied).toBe('dark');
      await expectAccessible(page, { known: GLOBE_KNOWN_ISSUES });
    });
  }
});
