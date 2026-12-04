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

import { ADMIN_ROUTES } from './routes';

/**
 * Every console page in German: no English message text, no raw message key, no value that
 * leaked from code ("undefined", "NaN", "null"), no console error.
 */
const englishRuns = englishOnlyRuns(dictionaries.en, dictionaries.de);
const keys = messageKeys(dictionaries.en);

/**
 * Text that is right where it stands although it matches a check. All of it comes from the API
 * as free text without a key form in the contract (records, notes, log lines, names), not from
 * the dictionary. Sources named per entry; each one is a candidate for a `*_text` field.
 */
const ALLOW: Record<string, readonly RegExp[]> = {
  // Plan names of the demo ("Cloud region baseline").
  '/plans': [/^Cloud region$/],
  // Plan descriptions are written by operators ("TCP connections between platform anchors").
  '/plans/[id]': [/^TCP connections$/],
  // Source names and the subjects of their last signals.
  '/sources': [/^DNS resolution( time)?$/, /^Packet loss to$/],
  // Server notes are English free text and name the missing fields ("rejected_1h is null").
  '/pipeline': [/is null/],
  // Log lines are English free text.
  '/logs': [/^not available$/, /^Clock offset$/, /^Status changed$/],
  // Reserved handles include the words "null" and "undefined" on purpose.
  '/community': [/reserviertes Wort/],
  // Node names of platform anchors.
  '/registrations': [/^Platform anchor$/],
  // Score components arrive as label and explanation in English.
  '/contributors/[id]': [/^Contribution score$/],
};

/**
 * Sentences of the API in English, as the server words them (namespace `texts`). Shown in English
 * where the contract has no key form next to them: the incident title in an alert of the
 * overview (AdminAlert has no title_text), evidence summaries and analysis.explanation. The demo
 * of the console also leaves out summary_text of an incident, which the server sends.
 */
const API_SENTENCES = new Set(
  englishOnlyRuns({ texts: dictionaries.en.texts }, { texts: dictionaries.de.texts }),
);
const SENTENCES_SHOWN = new Set(['/', '/incidents/[id]']);

/** The component reference renders English fixtures on purpose; it is not translated. */
const SKIP = new Set(['/dev/ui']);

test('the check knows English text to look for', () => {
  expect(englishRuns.length).toBeGreaterThan(200);
});

for (const route of ADMIN_ROUTES.filter((entry) => !SKIP.has(entry.pattern))) {
  test(`de: ${route.pattern}`, async ({ page, context, baseURL, problems }) => {
    await setLocale(context, baseURL!, 'de');
    if (route.signedIn) await signIn(context, baseURL!, 'admin');
    const target = await resolvePath(page, route);
    const response = await page.goto(target);
    expect(response?.status()).toBe(200);
    await settle(page);
    await expect(page.locator('html')).toHaveAttribute('lang', 'de');

    const findings = inspectText(await readableText(page), {
      englishRuns,
      keys,
      allow: ALLOW[route.pattern] ?? [],
      ...(SENTENCES_SHOWN.has(route.pattern) ? { allowRuns: API_SENTENCES } : {}),
    });
    expect(findings, `text problems on ${target}`).toEqual({
      english: [],
      rawKeys: [],
      leakedValues: [],
    });
    expectClean(problems);
  });
}
