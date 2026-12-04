import type { Page } from '@playwright/test';

import {
  armInjectionSentinel,
  DEMO_LOGIN,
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
 * Hostile values through every form of the website whose text is shown again: names of
 * organizations, nodes, API keys and the contributor profile, and the text of an opt-out report.
 * The demo keeps what a form saves in the browser, so the views show the value right after.
 *
 * Checked on a phone-sized screen, where overflow shows first: no script runs, the text is shown
 * as text, the page does not scroll sideways.
 */
const en = dictionaries.en;

test.use({ viewport: { width: 375, height: 740 } });
// Eight values per form, each saved and checked.
test.describe.configure({ timeout: 240_000 });

test.beforeEach(async ({ page }) => {
  await armInjectionSentinel(page);
});

async function expectSafe(page: Page, value: string) {
  await settle(page);
  await expectNoInjection(page);
  await expectRenderedAsText(page, value);
  await expectNoHorizontalScroll(page);
}

test.describe('signed in', () => {
  test.beforeEach(async ({ context, baseURL }) => {
    await signIn(context, baseURL!, 'web');
  });

  test('organization names', async ({ page, problems }) => {
    await page.goto('/account/organizations');
    await settle(page);
    let index = 0;
    for (const { kind, value } of hostileValues(80)) {
      index += 1;
      await page.getByRole('textbox', { name: en.orgs.name, exact: true }).fill(value);
      await page.getByRole('textbox', { name: en.orgs.slug }).fill(`hostile-${index}`);
      await page.getByRole('button', { name: en.orgs.create }).click();
      // Creating opens the page of the new organization; the list shows the name as well.
      await page.waitForURL(/\/account\/organizations\/[^/]+$/);
      await test.step(`${kind} on its page`, () => expectSafe(page, value));
      await page.getByRole('link', { name: en.orgs.back }).click();
      await page.waitForURL(/\/account\/organizations$/);
      await test.step(`${kind} in the list`, () => expectSafe(page, value));
      // An account owns at most five organizations, so each one is deleted again. The
      // confirmation names it in its title. The demo keeps the new organization in memory
      // only, so the way back stays inside the app.
      await page.goBack();
      await page.waitForURL(/\/account\/organizations\/[^/]+$/);
      await settle(page);
      await page.getByRole('button', { name: en.orgs.delete }).click();
      // The toast of the creation is an alertdialog as well.
      const dialog = page.getByRole('alertdialog').filter({ hasText: en.orgs.deleteDialogText });
      await expect(dialog).toBeVisible();
      await test.step(`${kind} in the confirmation`, () => expectSafe(page, value));
      await dialog.getByLabel(en.orgs.password).fill(DEMO_LOGIN.password);
      await dialog.getByRole('button', { name: en.orgs.deleteConfirm }).click();
      await page.waitForURL(/\/account\/organizations$/);
      await settle(page);
    }
    expectClean(problems);
  });

  test('API key names', async ({ page, problems }) => {
    await page.goto('/account/api-keys');
    await settle(page);
    for (const { kind, value } of hostileValues(60)) {
      await page.getByRole('textbox', { name: en.apiKeys.name }).fill(value);
      await page.getByRole('button', { name: en.apiKeys.create }).click();
      const dialog = page.getByRole('dialog');
      await expect(dialog).toBeVisible();
      await page.keyboard.press('Escape');
      await expect(dialog).toBeHidden();
      await test.step(kind, () => expectSafe(page, value));
    }
    expectClean(problems);
  });

  test('node display names', async ({ page, problems }) => {
    const path = await resolvePath(page, { pattern: '/account/nodes/[id]', from: '/account' });
    await page.goto(path);
    await settle(page);
    for (const { kind, value } of hostileValues(60)) {
      await page.getByRole('textbox', { name: en.account.node.displayName }).fill(value);
      await page.getByRole('button', { name: en.account.node.save, exact: true }).click();
      await test.step(kind, async () => {
        await expectSafe(page, value);
        // The page title is the name the user chose.
        await expect(page.locator('h1').first()).toContainText(value.trim().slice(0, 8));
      });
    }
    expectClean(problems);
  });

  test('contributor profile name and text', async ({ page, problems }) => {
    await page.goto('/account/profile');
    await settle(page);
    for (const { kind, value } of hostileValues(60)) {
      await page.getByRole('textbox', { name: en.account.profile.displayName }).fill(value);
      await page.getByRole('textbox', { name: en.account.profile.bio }).fill(value.slice(0, 280));
      await page
        .getByRole('button', {
          name: new RegExp(`${en.account.profile.save}|${en.account.profile.create}`),
        })
        .click();
      await test.step(kind, () => expectSafe(page, value));
    }
    expectClean(problems);
  });
});

test('opt-out report text', async ({ page, problems }) => {
  await page.goto('/about/measurements/report');
  await settle(page);
  // The API takes five reports per hour from one address, the demo as well. These are sent,
  // the others only typed.
  const sent = new Set(['script', 'imgOnError', 'rtlOverride', 'emoji', 'long']);
  for (const { kind, value } of hostileValues()) {
    await page.getByRole('textbox', { name: en.report.subject }).fill(value.slice(0, 300));
    await page.getByRole('textbox', { name: en.report.message }).fill(value);
    await test.step(`${kind} typed`, () => expectSafe(page, value.slice(0, 300)));
    if (!sent.has(kind)) continue;
    await page.getByRole('button', { name: en.report.submit }).click();
    // Received, or refused with a message at a field: both without injection and overflow.
    const done = page.getByText(en.report.doneTitle);
    await expect(done.or(page.locator('[aria-invalid="true"]').first())).toBeVisible();
    await test.step(`${kind} sent`, async () => {
      await expectNoInjection(page);
      await expectNoHorizontalScroll(page);
    });
    if (await done.isVisible()) await page.getByRole('button', { name: en.report.another }).click();
  }
  expectClean(problems);
});
