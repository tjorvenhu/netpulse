import { expect, expectClean, focusInside, settle, signIn, tabTo, test } from '@netpulse/ui/e2e';

import { dictionaries } from '../src/i18n/dictionaries';

/** The main flows of the website with the keyboard only. Labels come from the dictionary. */
const en = dictionaries.en;

test('the skip link is the first stop and moves on to the content', async ({ page, problems }) => {
  await page.goto('/');
  await settle(page);
  await page.keyboard.press('Tab');
  const skip = page.getByRole('link', { name: en.ui.nav.skipToContent });
  await expect(skip).toBeFocused();
  await expect(skip).toBeVisible();
  await page.keyboard.press('Enter');
  await expect(page).toHaveURL(/#content$/);
  // The next stop after the jump lies inside the main content, not in the navigation.
  await page.keyboard.press('Tab');
  expect(await focusInside(page.locator('main#content'))).toBe(true);
  expectClean(problems);
});

test('the main navigation works with Tab and Enter', async ({ page, problems }) => {
  await page.goto('/');
  await settle(page);
  const nav = page.getByRole('navigation', { name: en.ui.nav.main });
  const incidents = nav.getByRole('link', { name: en.nav.incidents, exact: true });
  await tabTo(page, incidents);
  await page.keyboard.press('Enter');
  await expect(page).toHaveURL(/\/incidents$/);
  await expect(incidents).toHaveAttribute('aria-current', 'page');
  expectClean(problems);
});

test.describe('small screen', () => {
  test.use({ viewport: { width: 375, height: 740 } });

  test('the menu opens, closes with Escape and gives the focus back', async ({
    page,
    problems,
  }) => {
    await page.goto('/');
    await settle(page);
    const toggle = page.getByRole('button', { name: en.ui.nav.openMenu });
    await tabTo(page, toggle);
    await page.keyboard.press('Enter');
    const menu = page.getByRole('navigation', { name: en.ui.nav.menu });
    await expect(menu).toBeVisible();
    const close = page.getByRole('button', { name: en.ui.nav.closeMenu });
    await expect(close).toHaveAttribute('aria-expanded', 'true');

    await tabTo(page, menu.getByRole('link', { name: en.nav.countries, exact: true }));
    await page.keyboard.press('Escape');
    await expect(menu).toBeHidden();
    await expect(page.getByRole('button', { name: en.ui.nav.openMenu })).toBeFocused();

    // Following a link closes the menu as well.
    await page.keyboard.press('Enter');
    await tabTo(page, menu.getByRole('link', { name: en.nav.networks, exact: true }));
    await page.keyboard.press('Enter');
    await expect(page).toHaveURL(/\/networks$/);
    await expect(menu).toBeHidden();
    expectClean(problems);
  });
});

test('a sortable table sorts from the keyboard', async ({ page, problems }) => {
  await page.goto('/countries');
  await settle(page);
  const header = page.getByRole('columnheader', { name: en.countries.columns.country });
  const sort = header.getByRole('button');
  await expect(sort).toHaveAttribute(
    'title',
    en.table.sortBy.replace('{column}', en.countries.columns.country),
  );
  const before = await header.getAttribute('aria-sort');
  await tabTo(page, sort, { max: 120 });
  await page.keyboard.press('Enter');
  await expect(header).not.toHaveAttribute('aria-sort', before ?? 'none');
  const after = await header.getAttribute('aria-sort');
  await page.keyboard.press('Enter');
  await expect(header).not.toHaveAttribute('aria-sort', after ?? 'none');
  expectClean(problems);
});

test('a form shows its validation message and marks the field', async ({ page, problems }) => {
  await page.goto('/about/measurements/report');
  await settle(page);
  await tabTo(page, page.getByRole('button', { name: en.report.submit }), { max: 120 });
  await page.keyboard.press('Enter');
  const message = page.getByRole('textbox', { name: en.report.message });
  await expect(message).toHaveAttribute('aria-invalid', 'true');
  await expect(page.getByText(en.report.needSubject)).toBeVisible();
  // The message is tied to the field, so a screen reader reads it with the field.
  const describedBy = (await message.getAttribute('aria-describedby')) ?? '';
  const described = await page.evaluate(
    (ids) =>
      ids
        .split(/\s+/)
        .map((id) => document.getElementById(id)?.textContent ?? '')
        .join(' '),
    describedBy,
  );
  expect(described).toContain(en.report.needSubject);

  // Typing into the field clears the message.
  await message.focus();
  await page.keyboard.type('Measurements against 192.0.2.1');
  await expect(page.getByText(en.report.needSubject)).toBeHidden();
  expectClean(problems);
});

test.describe('signed in', () => {
  test.beforeEach(async ({ context, baseURL }) => {
    await signIn(context, baseURL!, 'web');
  });

  test('a select opens, moves and chooses with the keyboard', async ({ page, problems }) => {
    await page.goto('/account/api-keys');
    await settle(page);
    const select = page.getByRole('button', { name: new RegExp(en.apiKeys.expires) });
    await tabTo(page, select, { max: 120 });
    const before = (await select.textContent()) ?? '';
    await page.keyboard.press('Enter');
    const listbox = page.getByRole('listbox');
    await expect(listbox).toBeVisible();
    await page.keyboard.press('Escape');
    await expect(listbox).toBeHidden();
    await expect(select).toBeFocused();
    await expect(select).toHaveText(before);

    await page.keyboard.press('ArrowDown');
    await expect(listbox).toBeVisible();
    await page.keyboard.press('ArrowDown');
    await page.keyboard.press('Enter');
    await expect(listbox).toBeHidden();
    await expect(select).not.toHaveText(before);
    expectClean(problems);
  });

  test('a dialog traps the focus, closes with Escape and gives the focus back', async ({
    page,
    problems,
  }) => {
    await page.goto('/account/api-keys');
    await settle(page);
    const revoke = page.getByRole('button', { name: en.apiKeys.revoke }).first();
    await tabTo(page, revoke, { max: 150 });
    await page.keyboard.press('Enter');
    const dialog = page.getByRole('alertdialog').or(page.getByRole('dialog'));
    await expect(dialog).toBeVisible();
    expect(await focusInside(dialog)).toBe(true);

    // Tab and Shift+Tab stay inside the dialog.
    for (let i = 0; i < 8; i += 1) {
      await page.keyboard.press('Tab');
      expect(await focusInside(dialog), `Tab ${i + 1} stays in the dialog`).toBe(true);
    }
    for (let i = 0; i < 8; i += 1) {
      await page.keyboard.press('Shift+Tab');
      expect(await focusInside(dialog), `Shift+Tab ${i + 1} stays in the dialog`).toBe(true);
    }

    await page.keyboard.press('Escape');
    await expect(dialog).toBeHidden();
    await expect(revoke).toBeFocused();
    expectClean(problems);
  });
});

test('the globe has keyboard controls and a text alternative', async ({ page, problems }) => {
  await page.goto('/');
  await expect(page.locator('[data-globe-ready="true"]').first()).toBeVisible({ timeout: 30_000 });

  // The map itself takes focus and explains its keys.
  const stage = page.locator('[data-globe-stage]').first();
  await tabTo(page, stage, { max: 80 });
  const describedBy = (await stage.getAttribute('aria-describedby')) ?? '';
  expect(describedBy).not.toBe('');
  const readout = page.locator('[data-globe-readout] dd').first();
  const before = await readout.textContent();
  await page.keyboard.press('ArrowLeft');
  await page.keyboard.press('ArrowLeft');
  await expect.poll(() => readout.textContent()).not.toBe(before);

  // Every control is a button reachable with Tab from the map.
  for (const name of [en.globe.zoomIn, en.globe.zoomOut, en.globe.resetView, en.globe.legend]) {
    const button = page.getByRole('button', { name, exact: true }).first();
    await stage.focus();
    await tabTo(page, button, { max: 20 });
    await page.keyboard.press('Enter');
  }
  const layers = page.getByRole('button', { name: en.globe.layers, exact: true }).first();
  await stage.focus();
  await tabTo(page, layers, { max: 20 });
  await page.keyboard.press('Enter');
  const panel = page.getByRole('dialog', { name: en.globe.layers });
  await expect(panel).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(panel).toBeHidden();
  await expect(layers).toBeFocused();

  // The content of the map is also there as text.
  const summary = page.locator('[data-globe-summary]').first();
  await expect(summary).toHaveAttribute('aria-label', en.globe.summaryTitle);
  expect(((await summary.textContent()) ?? '').trim()).not.toBe('');
  expectClean(problems);
});
