import type { BrowserContext, Page } from '@playwright/test';

import {
  Authenticator,
  expect,
  fill,
  foreignCredential,
  personContext,
  skipped,
  stack,
  test,
  texts,
  watch,
  type Problems,
  signInWithPassword,
  signOut,
  type StoredCredential,
} from './support';

/**
 * One contributor on the website, one browser tab, one platform authenticator: the passkey is
 * added, used alone and as second factor, met by a foreign passkey, and deleted. The steps
 * build on each other, so they run in order.
 */
test.describe.configure({ mode: 'serial' });

const t = texts.en;
const PASSKEY = 'Virtual authenticator';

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

const person = () => stack.contributor('en');
const signedIn = () =>
  expect(page.getByText(fill(t.account.signedInAs, { name: person().name }))).toBeVisible();

test('add a passkey on the security page, then sign in with it alone', async () => {
  await page.goto(`${stack.webUrl()}/account`);
  await expect(page.locator('[data-demo-banner="true"]')).toHaveCount(0);
  await signInWithPassword(page, t, person());
  await signedIn();

  await page.goto(`${stack.webUrl()}/account/security`);
  await page.getByRole('button', { name: t.account.passkeys.add }).click();
  const dialog = page.getByRole('dialog');
  await dialog
    .getByRole('textbox', { name: t.account.security.current, exact: true })
    .fill(person().password);
  await dialog.getByRole('button', { name: t.account.passkeys.continue }).click();
  await dialog.getByRole('textbox', { name: t.account.passkeys.name, exact: true }).fill(PASSKEY);
  await dialog.getByRole('button', { name: t.account.passkeys.create }).click();

  // The first passkey is the first second factor: recovery codes, shown once.
  const codes = page.getByRole('dialog', { name: t.account.security.recoveryTitle });
  await expect(codes.getByText(t.account.passkeys.addedFirst)).toBeVisible();
  await expect(codes.getByRole('listitem')).toHaveCount(10);
  await codes.getByRole('button', { name: t.account.security.recoveryDone }).click();

  const list = page.getByRole('list', { name: t.account.passkeys.listLabel });
  await expect(list.getByText(PASSKEY)).toBeVisible();
  await expect(list.getByText('localhost', { exact: true })).toBeVisible();
  const stored = await authenticator.credentials();
  expect(stored).toHaveLength(1);
  expect(stored[0]?.rpId).toBe('localhost');
  expect(stored[0]?.isResidentCredential).toBe(true);

  await signOut(page, t);
  await page.getByRole('button', { name: t.ui.signIn.passkey }).click();
  await signedIn();
  expect((await authenticator.credentials())[0]?.signCount).toBeGreaterThan(
    stored[0]?.signCount ?? 0,
  );
});

test('a passkey replaces the code after the password', async () => {
  await signOut(page, t);
  await signInWithPassword(page, t, person());
  // The account has recovery codes, so the code field stays next to the passkey.
  await expect(page.getByRole('textbox', { name: t.ui.signIn.code, exact: true })).toBeVisible();
  await page.getByRole('button', { name: t.ui.signIn.usePasskey }).click();
  await signedIn();
});

test('a passkey the server does not know is refused with a message, the page goes on', async () => {
  await signOut(page, t);
  const own = await authenticator.credentials();
  await authenticator.remove();

  // A device that holds a passkey for this site, but of an account that does not exist here.
  const stranger = await authenticator.replace(page);
  await stranger.add(foreignCredential('localhost'));
  await page.getByRole('button', { name: t.ui.signIn.passkey }).click();
  await expect(page.getByText(t.auth.signIn.passkeyRejected)).toBeVisible();
  await expect(page.getByRole('button', { name: t.ui.signIn.submit, exact: true })).toBeEnabled();

  // A device without any passkey: the browser reports a cancelled ceremony, which is no error.
  await stranger.remove();
  const empty = await authenticator.replace(page);
  await page.getByRole('button', { name: t.ui.signIn.passkey }).click();
  await expect(page.getByRole('button', { name: t.ui.signIn.passkey })).toBeEnabled();
  await expect(page.getByText(t.auth.signIn.passkeyRejected)).toHaveCount(0);
  await expect(page.getByText(t.account.passkeys.failed)).toHaveCount(0);

  // The own device again: the failed attempts changed nothing for the account.
  await empty.remove();
  authenticator = await authenticator.replace(page);
  for (const credential of own) await authenticator.add(credential as StoredCredential);
  await page.getByRole('button', { name: t.ui.signIn.passkey }).click();
  await signedIn();
});

test('after deleting the passkey it no longer signs in', async () => {
  await page.goto(`${stack.webUrl()}/account/security`);
  const list = page.getByRole('list', { name: t.account.passkeys.listLabel });
  await list.getByRole('button', { name: t.account.passkeys.remove, exact: true }).click();
  const dialog = page.getByRole('alertdialog', {
    name: fill(t.account.passkeys.removeTitle, { name: PASSKEY }),
  });
  await dialog
    .getByRole('textbox', { name: t.account.security.current, exact: true })
    .fill(person().password);
  await dialog.getByRole('button', { name: t.account.passkeys.removeConfirm }).click();
  await expect(page.getByText(t.account.passkeys.removed)).toBeVisible();
  await expect(page.getByText(t.account.passkeys.empty)).toBeVisible();

  await signOut(page, t);
  // The device still holds the passkey: the server refuses it.
  expect(await authenticator.credentials()).toHaveLength(1);
  await page.getByRole('button', { name: t.ui.signIn.passkey }).click();
  await expect(page.getByText(t.auth.signIn.passkeyRejected)).toBeVisible();

  // Without a second factor the password alone signs in again.
  await signInWithPassword(page, t, person());
  await signedIn();
});
