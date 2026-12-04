import type { Page } from '@playwright/test';

import {
  DEMO_LOGIN,
  expect,
  expectClean,
  focusInside,
  settle,
  signIn,
  tabTo,
  test,
} from '@netpulse/ui/e2e';

import { dictionaries } from '../src/i18n/dictionaries';

/** The main flows of the operations center with the keyboard only. */
const en = dictionaries.en;

test('sign-in with email, password and second factor by keyboard', async ({ page, problems }) => {
  await page.goto('/login');
  await settle(page);
  const email = page.locator('input[name="email"]');
  await tabTo(page, email);
  await page.keyboard.type(DEMO_LOGIN.email);
  await page.keyboard.press('Tab');
  await expect(page.locator('input[name="password"]')).toBeFocused();
  await page.keyboard.type(DEMO_LOGIN.password);
  await page.keyboard.press('Enter');
  const code = page.locator('input[name="code"]');
  await expect(code).toBeVisible();
  await code.focus();
  await page.keyboard.type(DEMO_LOGIN.code);
  await page.keyboard.press('Enter');
  await expect(page).toHaveURL(/\/$/);
  await expect(page.locator('h1').first()).toBeVisible();
  expectClean(problems);
});

test.describe('signed in', () => {
  test.beforeEach(async ({ context, baseURL }) => {
    await signIn(context, baseURL!, 'admin');
  });

  test('the skip link jumps over the sidebar', async ({ page, problems }) => {
    await page.goto('/nodes');
    await settle(page);
    const skip = page.getByRole('link', { name: en.ui.nav.skipToContent });
    await tabTo(page, skip, { max: 5 });
    await expect(skip).toBeVisible();
    await page.keyboard.press('Enter');
    await page.keyboard.press('Tab');
    expect(await focusInside(page.locator('main#content'))).toBe(true);
    expectClean(problems);
  });

  test('the sidebar navigates with Tab and Enter', async ({ page, problems }) => {
    await page.goto('/');
    await settle(page);
    const link = page.getByRole('link', { name: en.routes.targets.title, exact: true }).first();
    await tabTo(page, link, { max: 80 });
    await page.keyboard.press('Enter');
    await expect(page).toHaveURL(/\/targets$/);
    await expect(link).toHaveAttribute('aria-current', 'page');
    expectClean(problems);
  });

  test('the command palette opens with Ctrl+K and jumps to a page', async ({ page, problems }) => {
    await page.goto('/');
    await settle(page);
    const search = page.getByRole('button', { name: en.shell.searchHint });
    await search.focus();
    await page.keyboard.press('Control+k');
    const dialog = page.getByRole('dialog');
    await expect(dialog).toBeVisible();
    expect(await focusInside(dialog)).toBe(true);
    await page.keyboard.press('Escape');
    await expect(dialog).toBeHidden();
    await expect(search).toBeFocused();

    await page.keyboard.press('Control+k');
    await expect(dialog).toBeVisible();
    await page.keyboard.type(en.routes.incidents.title);
    await expect(dialog.getByRole('menuitem').first()).toBeVisible();
    await page.keyboard.press('Enter');
    await expect(page).toHaveURL(/\/incidents$/);
    expectClean(problems);
  });

  test('a table sorts from the keyboard', async ({ page, problems }) => {
    await page.goto('/nodes');
    await settle(page);
    const header = page.locator('[role="columnheader"]:has(button[title])').first();
    const sort = header.locator('button[title]');
    await tabTo(page, sort, { max: 120 });
    const before = (await header.getAttribute('aria-sort')) ?? 'none';
    await page.keyboard.press('Enter');
    await expect(header).not.toHaveAttribute('aria-sort', before);
    expectClean(problems);
  });

  async function openAddTarget(page: Page) {
    await page.goto('/targets');
    await settle(page);
    const add = page.getByRole('button', { name: en.opsTargets.list.add });
    await tabTo(page, add, { max: 80 });
    await page.keyboard.press('Enter');
    const dialog = page.getByRole('dialog', { name: en.opsTargets.form.createTitle });
    await expect(dialog).toBeVisible();
    return { add, dialog };
  }

  test('a dialog traps the focus, closes with Escape and gives the focus back', async ({
    page,
    problems,
  }) => {
    const { add, dialog } = await openAddTarget(page);
    expect(await focusInside(dialog)).toBe(true);
    for (let i = 0; i < 25; i += 1) {
      await page.keyboard.press('Tab');
      expect(await focusInside(dialog), `Tab ${i + 1} stays in the dialog`).toBe(true);
    }
    for (let i = 0; i < 25; i += 1) {
      await page.keyboard.press('Shift+Tab');
      expect(await focusInside(dialog), `Shift+Tab ${i + 1} stays in the dialog`).toBe(true);
    }
    await page.keyboard.press('Escape');
    await expect(dialog).toBeHidden();
    await expect(add).toBeFocused();
    expectClean(problems);
  });

  test('a select in a form chooses with the arrow keys', async ({ page, problems }) => {
    const { dialog } = await openAddTarget(page);
    const select = dialog.getByRole('button', { name: new RegExp(en.opsTargets.form.category) });
    await tabTo(page, select, { max: 30 });
    const before = (await select.textContent()) ?? '';
    await page.keyboard.press('ArrowDown');
    const listbox = page.getByRole('listbox');
    await expect(listbox).toBeVisible();
    await page.keyboard.press('ArrowDown');
    await page.keyboard.press('Enter');
    await expect(listbox).toBeHidden();
    await expect(select).toBeFocused();
    await expect(select).not.toHaveText(before);
    // Escape closes the list, not the dialog.
    await page.keyboard.press('Enter');
    await expect(listbox).toBeVisible();
    await page.keyboard.press('Escape');
    await expect(listbox).toBeHidden();
    await expect(dialog).toBeVisible();
    expectClean(problems);
  });

  test('a form shows validation messages at the fields', async ({ page, problems }) => {
    const { dialog } = await openAddTarget(page);
    await dialog.getByRole('button', { name: en.opsTargets.form.create }).focus();
    await page.keyboard.press('Enter');
    const name = dialog.getByRole('textbox', { name: en.opsTargets.form.name, exact: true });
    await expect(name).toHaveAttribute('aria-invalid', 'true');
    const describedBy = (await name.getAttribute('aria-describedby')) ?? '';
    const described = await page.evaluate(
      (ids) =>
        ids
          .split(/\s+/)
          .map((id) => document.getElementById(id)?.textContent ?? '')
          .join(''),
      describedBy,
    );
    expect(described.trim()).not.toBe('');
    await expect(dialog).toBeVisible();
    expectClean(problems);
  });

  test('an access token for AI assistants is created, shown once and revoked by keyboard', async ({
    page,
    problems,
  }) => {
    const tokens = en.security.tokens;
    await page.goto('/security');
    await settle(page);
    const create = page.getByRole('button', { name: tokens.create, exact: true });
    await create.focus();
    await page.keyboard.press('Enter');
    const form = page.getByRole('dialog', { name: tokens.createTitle });
    await expect(form).toBeVisible();
    await form.getByRole('textbox', { name: tokens.name }).focus();
    await page.keyboard.type('Keyboard token');
    await page.keyboard.press('Enter');

    const shown = page.getByRole('dialog', {
      name: tokens.secretTitle.replace('{name}', 'Keyboard token'),
    });
    await expect(shown).toBeVisible();
    await expect(shown.getByLabel(tokens.secretLabel, { exact: true })).toHaveText(
      /^npo_demo\d{4}_demo-/,
    );
    await expect(shown.getByLabel(tokens.commandLabel, { exact: true })).toHaveText(
      /^claude mcp add --transport http netpulse \S+\/api\/admin\/v1\/mcp --header "Authorization: Bearer npo_demo\d{4}_/,
    );
    await shown.getByRole('button', { name: tokens.secretDone }).focus();
    await page.keyboard.press('Enter');
    await expect(shown).toBeHidden();

    const revoke = page.getByRole('button', {
      name: tokens.revoke.replace('{name}', 'Keyboard token'),
    });
    await revoke.focus();
    await page.keyboard.press('Enter');
    const confirm = page.getByRole('alertdialog').or(page.getByRole('dialog'));
    await confirm.getByRole('button', { name: tokens.revokeSubmit, exact: true }).focus();
    await page.keyboard.press('Enter');
    await expect(revoke).toBeHidden();
    expectClean(problems);
  });

  test.describe('small screen', () => {
    test.use({ viewport: { width: 375, height: 740 } });

    test('the menu drawer traps the focus and gives it back', async ({ page, problems }) => {
      await page.goto('/');
      await settle(page);
      const menu = page.getByRole('button', { name: en.ui.nav.openMenu });
      await tabTo(page, menu, { max: 10 });
      await page.keyboard.press('Enter');
      const drawer = page.getByRole('dialog', { name: en.ui.nav.menu });
      await expect(drawer).toBeVisible();
      expect(await focusInside(drawer)).toBe(true);
      for (let i = 0; i < 6; i += 1) {
        await page.keyboard.press('Shift+Tab');
        expect(await focusInside(drawer)).toBe(true);
      }
      await page.keyboard.press('Escape');
      await expect(drawer).toBeHidden();
      await expect(menu).toBeFocused();
      expectClean(problems);
    });
  });
});
