import type { Page } from '@playwright/test';

import {
  armInjectionSentinel,
  expect,
  expectClean,
  expectNoHorizontalScroll,
  expectNoInjection,
  expectRenderedAsText,
  hostileValues,
  resolvePath,
  settle,
  signIn,
  test,
} from '@netpulse/ui/e2e';

import { dictionaries } from '../src/i18n/dictionaries';

/**
 * Hostile values through the console forms whose text is shown again: target names and incident
 * notes. The demo keeps what a form saves in the browser, so the views show the value right
 * after. Checked on a phone-sized screen: no script runs, the text is shown as text, the page
 * does not scroll sideways (tables scroll inside their own box).
 */
const en = dictionaries.en;

test.use({ viewport: { width: 375, height: 740 } });
// Eight values per form, each saved and checked.
test.describe.configure({ timeout: 240_000 });

test.beforeEach(async ({ page, context, baseURL }) => {
  await armInjectionSentinel(page);
  await signIn(context, baseURL!, 'admin');
});

async function expectSafe(page: Page, value: string) {
  await settle(page);
  await expectNoInjection(page);
  await expectRenderedAsText(page, value);
  await expectNoHorizontalScroll(page);
}

test('target names', async ({ page, problems }) => {
  await page.goto('/targets');
  await settle(page);
  const search = page
    .getByRole('searchbox', { name: en.opsTargets.list.search })
    .or(page.getByPlaceholder(en.opsTargets.list.search))
    .first();
  let index = 0;
  for (const { kind, value } of hostileValues(120)) {
    index += 1;
    await page.getByRole('button', { name: en.opsTargets.list.add }).click();
    const dialog = page.getByRole('dialog', { name: en.opsTargets.form.createTitle });
    await expect(dialog).toBeVisible();
    await dialog.getByRole('textbox', { name: en.opsTargets.form.name, exact: true }).fill(value);
    const host = `hostile-${index}.example.net`;
    await dialog.getByRole('textbox', { name: en.opsTargets.form.host, exact: true }).fill(host);
    await dialog.getByRole('button', { name: en.opsTargets.form.create }).click();
    // Saving opens the page of the new target. The demo keeps it in the browser only, so the
    // page loads it there (DemoDetail) after the server answered 404.
    await page.waitForURL(/\/targets\/[^/?]+$/);
    await settle(page);
    await test.step(`${kind}, detail page`, async () => {
      await expect(page.getByText(host).first()).toBeVisible();
      await expectSafe(page, value);
    });
    await page.goBack();
    await page.waitForURL(/\/targets(\?.*)?$/);
    await settle(page);
    await test.step(kind, async () => {
      // Found by its host, so the search field does not hold the name.
      await search.fill(host);
      await expect(page.getByRole('row').filter({ hasText: host })).toBeVisible();
      await expectSafe(page, value);
    });
    await search.fill('');
  }
  expectClean(problems);
});

test('incident notes', async ({ page, problems }) => {
  const path = await resolvePath(page, { pattern: '/incidents/[id]', from: '/incidents' });
  await page.goto(path);
  await settle(page);
  for (const { kind, value } of hostileValues(4000)) {
    await page.getByRole('button', { name: en.intel.incident.actions.note }).first().click();
    const dialog = page.getByRole('dialog', { name: en.intel.incident.noteTitle });
    await expect(dialog).toBeVisible();
    await dialog.getByRole('textbox', { name: en.work.note }).fill(value);
    await dialog.getByRole('button', { name: en.intel.incident.actions.note }).click();
    await expect(dialog).toBeHidden();
    await test.step(kind, () => expectSafe(page, value));
  }
  expectClean(problems);
});
