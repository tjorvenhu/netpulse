import type { BrowserContext, Page } from '@playwright/test';

import {
  Authenticator,
  expect,
  fill,
  foreignCredential,
  personContext,
  signInWithPassword,
  skipped,
  stack,
  test,
  texts,
  watch,
  type Problems,
} from './support';

/**
 * The first administrator in the operations center. Website and operations center run on the
 * same host (localhost, other ports), so by the rule of passkeys.go both use the relying party
 * id "localhost": a passkey made here also works on the website. Both sessions live in the
 * same browser side by side (np_session, np_admin_session).
 */
test.describe.configure({ mode: 'serial' });

const ui = texts.en.ui;
const { login, shell, security, setup } = texts.admin;
const PASSKEY = 'Staff laptop';

let context: BrowserContext;
let page: Page;
let authenticator: Authenticator;
const problems: Problems = { uncaught: [] };

test.beforeAll(async ({ browser }) => {
  if (skipped()) return;
  context = await personContext(browser);
  page = await context.newPage();
  watch(page, problems);
  authenticator = await Authenticator.attach(page);
});

test.afterAll(async () => {
  await context?.close();
});

test.afterEach(() => {
  expect(problems.uncaught, 'uncaught exceptions in the page').toEqual([]);
});

const inConsole = async () => {
  await expect(page).not.toHaveURL(/\/login/);
  await expect(page.getByRole('button', { name: shell.account })).toBeVisible();
};

const signOut = async () => {
  await page.getByRole('button', { name: shell.account }).click();
  await page.getByRole('menuitem', { name: shell.signOut }).click();
  await expect(page).toHaveURL(/\/login/);
  await expect(page.getByRole('button', { name: ui.signIn.passkey })).toBeVisible();
};

test('staff adds a passkey in the operations center and signs in with it alone', async () => {
  await page.goto(`${stack.adminUrl()}/login`);
  await expect(page.locator('[data-demo-banner="true"]')).toHaveCount(0);
  await signInWithPassword(page, { ui }, stack.staff());
  // The administrator has a new password (set through the API in the setup) but no second
  // factor yet: the role requires one, so the first sign-in ends on /setup.
  await expect(page).toHaveURL(/\/setup$/);
  await expect(page.getByRole('heading', { name: setup.factor.title })).toBeVisible();
  await page
    .getByRole('radio', { name: setup.factor.passkey })
    .or(page.getByRole('button', { name: setup.factor.passkey, exact: true }))
    .click();
  await page.getByRole('button', { name: setup.factor.passkeyStart }).click();
  const dialog = page.getByRole('dialog', { name: security.passkeys.addTitle });
  await dialog.getByRole('textbox', { name: security.passkeys.name, exact: true }).fill(PASSKEY);
  await dialog
    .getByRole('textbox', { name: security.password, exact: true })
    .fill(stack.staff().password);
  await dialog.getByRole('button', { name: security.passkeys.addSubmit }).click();

  await expect(page.getByRole('heading', { name: setup.codes.title })).toBeVisible();
  await page.getByRole('button', { name: setup.codes.done }).click();
  await inConsole();

  await page.goto(`${stack.adminUrl()}/security`);
  await expect(
    page.getByText(fill(security.passkeys.siteText, { site: 'localhost' })),
  ).toBeVisible();

  const row = page.getByRole('row').filter({ hasText: PASSKEY });
  await expect(row).toContainText('localhost');
  await expect(row).toContainText(security.passkeys.here);
  const stored = await authenticator.credentials();
  expect(stored).toHaveLength(1);
  expect(stored[0]?.rpId).toBe('localhost');

  await signOut();
  await page.getByRole('button', { name: ui.signIn.passkey }).click();
  await inConsole();
});

test('staff confirms the password sign-in with the passkey', async () => {
  await signOut();
  await signInWithPassword(page, { ui }, stack.staff());
  await expect(page.getByRole('heading', { name: login.mfaTitle })).toBeVisible();
  await expect(page.getByText(login.mfaEitherText)).toBeVisible();
  await page.getByRole('button', { name: ui.signIn.usePasskey }).click();
  await inConsole();
});

test('the passkey of the operations center also signs in on the website', async () => {
  await page.goto(`${stack.webUrl()}/account`);
  await page.getByRole('button', { name: ui.signIn.passkey }).click();
  await expect(
    page.getByText(fill(texts.en.account.signedInAs, { name: 'Administrator' })),
  ).toBeVisible();
});

test('a foreign passkey is refused in the operations center with a message', async () => {
  await page.goto(`${stack.adminUrl()}/`);
  await signOut();
  await authenticator.remove();
  authenticator = await authenticator.replace(page);
  await authenticator.add(foreignCredential('localhost'));
  await page.getByRole('button', { name: ui.signIn.passkey }).click();
  await expect(page.getByText(login.passkeyFailedTitle)).toBeVisible();
  await expect(page.getByText(login.passkeyRejected)).toBeVisible();
  await expect(page.getByRole('button', { name: ui.signIn.submit, exact: true })).toBeEnabled();
});

test('German: a foreign passkey is refused in German', async ({ browser }) => {
  const german = await personContext(browser, { locale: 'de-DE' });
  const tab = await german.newPage();
  const stranger = await Authenticator.attach(tab);
  await stranger.add(foreignCredential('localhost'));
  await tab.goto(`${stack.adminUrl()}/login`);
  await tab.getByRole('button', { name: texts.de.ui.signIn.passkey }).click();
  await expect(tab.getByText(texts.admin.loginDe.passkeyRejected)).toBeVisible();
  await german.close();
});
