import { expect, mailToken, personContext, stack, test, texts } from './support';

/**
 * The contributor accounts of the website tests come from the real registration: the form, the
 * mail with the confirmation link (from the server log), the confirmation page. One account
 * registers in English, one in German.
 */
for (const locale of ['en', 'de'] as const) {
  test(`a contributor registers and confirms the address (${locale})`, async ({ browser }) => {
    const t = texts[locale];
    const person = stack.contributor(locale);
    const context = await personContext(browser, { locale: locale === 'en' ? 'en-US' : 'de-DE' });
    const page = await context.newPage();

    await page.goto(`${stack.webUrl()}/register`);
    await page.getByRole('textbox', { name: t.auth.register.name, exact: true }).fill(person.name);
    await page
      .getByRole('textbox', { name: t.auth.register.email, exact: true })
      .fill(person.email);
    await page
      .getByRole('textbox', { name: t.auth.register.password, exact: true })
      .fill(person.password);
    await page.getByRole('button', { name: t.auth.register.submit }).click();
    await expect(page.getByText(t.auth.register.doneTitle)).toBeVisible();

    const token = await mailToken(person.email, '/account/verify-email');
    await page.goto(`${stack.webUrl()}/account/verify-email?token=${token}`);
    await page.getByRole('button', { name: t.auth.verify.submit }).click();
    await expect(page.getByText(t.auth.verify.doneTitle)).toBeVisible();
    await context.close();
  });
}
