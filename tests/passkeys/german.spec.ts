import {
  Authenticator,
  expect,
  fill,
  foreignCredential,
  personContext,
  signInWithPassword,
  signOut,
  stack,
  test,
  texts,
  watch,
  type Problems,
} from './support';

/**
 * The website in German (Accept-Language de): the second contributor adds a passkey, signs in
 * with it, and gets the German message for a passkey the server does not know.
 */
test('German: add a passkey, sign in with it, a foreign passkey is refused in German', async ({
  browser,
}) => {
  const t = texts.de;
  const person = stack.contributor('de');
  const context = await personContext(browser, { locale: 'de-DE' });
  const page = await context.newPage();
  const problems: Problems = { uncaught: [] };
  watch(page, problems);
  let authenticator = await Authenticator.attach(page);
  const signedIn = () =>
    expect(page.getByText(fill(t.account.signedInAs, { name: person.name }))).toBeVisible();

  await page.goto(`${stack.webUrl()}/account`);
  await expect(page.locator('html')).toHaveAttribute('lang', 'de');
  await signInWithPassword(page, t, person);
  await signedIn();

  await page.goto(`${stack.webUrl()}/account/security`);
  await page.getByRole('button', { name: t.account.passkeys.add }).click();
  const dialog = page.getByRole('dialog');
  await dialog
    .getByRole('textbox', { name: t.account.security.current, exact: true })
    .fill(person.password);
  await dialog.getByRole('button', { name: t.account.passkeys.continue }).click();
  await dialog.getByRole('textbox', { name: t.account.passkeys.name, exact: true }).fill('Laptop');
  await dialog.getByRole('button', { name: t.account.passkeys.create }).click();
  const codes = page.getByRole('dialog', { name: t.account.security.recoveryTitle });
  await expect(codes.getByText(t.account.passkeys.addedFirst)).toBeVisible();
  await codes.getByRole('button', { name: t.account.security.recoveryDone }).click();
  await expect(
    page.getByRole('list', { name: t.account.passkeys.listLabel }).getByText('Laptop'),
  ).toBeVisible();

  await signOut(page, t);
  await page.getByRole('button', { name: t.ui.signIn.passkey }).click();
  await signedIn();

  await signOut(page, t);
  await authenticator.remove();
  authenticator = await authenticator.replace(page);
  await authenticator.add(foreignCredential('localhost'));
  await page.getByRole('button', { name: t.ui.signIn.passkey }).click();
  await expect(page.getByText(t.auth.signIn.passkeyRejected)).toBeVisible();

  expect(problems.uncaught, 'uncaught exceptions in the page').toEqual([]);
  await context.close();
});
