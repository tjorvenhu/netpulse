import {
  englishOnlyRuns,
  expect,
  expectClean,
  inspectText,
  messageKeys,
  readableText,
  resolvePath,
  setLocale,
  settle,
  signIn,
  test,
} from '@netpulse/ui/e2e';

import { dictionaries } from '../src/i18n/dictionaries';

import { WEB_ROUTES } from './routes';

/**
 * Every page in German: no English message text, no raw message key, no value that leaked from
 * code ("undefined", "NaN", "null"), no console error.
 */
const englishRuns = englishOnlyRuns(dictionaries.en, dictionaries.de);
const keys = messageKeys(dictionaries.en);

/**
 * Text that is right where it stands although it matches a check. It comes from data, not from
 * the dictionary: license names of /meta attributions, target names, names the user gave.
 */
const EVERYWHERE: readonly RegExp[] = [/^Public domain$/];
const ALLOW: Record<string, readonly RegExp[]> = {
  '/api-docs': [/\bnull\b/],
  // The target "NTP Pool North America".
  '/services': [/^North America$/],
  // analysis.explanation has no key form in the API contract yet: the rule names stay English.
  '/incidents/[id]': [/^origin change$/],
  // Demo notification rule named "DNS resolver outages" by the contributor.
  '/account/notifications': [/^DNS resolver( outage)?$/],
};

test('the check knows English text to look for', () => {
  expect(englishRuns.length).toBeGreaterThan(200);
  expect(englishRuns).toContain('Join network');
});

for (const route of WEB_ROUTES) {
  test(`de: ${route.pattern}`, async ({ page, context, baseURL, problems }) => {
    await setLocale(context, baseURL!, 'de');
    if (route.signedIn) await signIn(context, baseURL!, 'web');
    const target = await resolvePath(page, route);
    const response = await page.goto(target);
    expect(response?.status()).toBe(200);
    await settle(page);
    await expect(page.locator('html')).toHaveAttribute('lang', 'de');

    const findings = inspectText(await readableText(page), {
      englishRuns,
      keys,
      allow: [...EVERYWHERE, ...(ALLOW[route.pattern] ?? [])],
    });
    expect(findings, `text problems on ${target}`).toEqual({
      english: [],
      rawKeys: [],
      leakedValues: [],
    });
    expectClean(problems);
  });
}
