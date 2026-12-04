import { expect, type Page } from '@playwright/test';

/**
 * Values a user can type into a name or a free text. Each one is checked for: no script runs,
 * the text is shown escaped, the page does not scroll sideways.
 *
 * Markup payloads set window.__npInjected when they run. The Content-Security-Policy would block
 * most of them anyway, so the checks also look for elements that should never exist.
 */
export const HOSTILE = {
  longWord: `Unbreakable${'X'.repeat(300)}End`,
  rtlOverride: 'Normal ‮gnp.exe‬ name ⁧isolated⁩',
  script: '<script>window.__npInjected=1</script>',
  imgOnError: '<img src=x data-np-injected onerror="window.__npInjected=1">',
  entities: '&lt;b&gt;not bold&lt;/b&gt; &amp; &quot;quoted&quot; &#x27;',
  emoji: 'Node \u{1F680}\u{1F9D1}‍\u{1F4BB}\u{1F1E9}\u{1F1EA} family \u{1F468}‍\u{1F469}‍\u{1F467}',
  zeroWidth: 'Zero​width‌‍join﻿ers',
  long: `${'Long text without end '.repeat(455)}`.slice(0, 10_000),
} as const;

export type HostileKind = keyof typeof HOSTILE;

/** Values that fit a field with the given maximum length. Longer ones are cut, as typing would. */
export function hostileValues(maxLength = 10_000): { kind: HostileKind; value: string }[] {
  return (Object.keys(HOSTILE) as HostileKind[]).map((kind) => ({
    kind,
    value: HOSTILE[kind].slice(0, maxLength),
  }));
}

/** Installs the sentinel before any script of the page runs. */
export async function armInjectionSentinel(page: Page) {
  await page.addInitScript(() => {
    (window as unknown as { __npInjected?: number }).__npInjected = 0;
    document.addEventListener('securitypolicyviolation', (event) => {
      const w = window as unknown as { __npCspViolations?: string[] };
      (w.__npCspViolations ??= []).push(`${event.violatedDirective}: ${event.blockedURI}`);
    });
  });
}

/** No payload ran, no payload became an element, the CSP had nothing to block. */
export async function expectNoInjection(page: Page) {
  const state = await page.evaluate(() => {
    const w = window as unknown as { __npInjected?: number; __npCspViolations?: string[] };
    return {
      ran: w.__npInjected ?? 0,
      elements: document.querySelectorAll('[data-np-injected], img[src="x"]').length,
      scripts: Array.from(document.querySelectorAll('script')).filter((s) =>
        (s.textContent ?? '').includes('__npInjected'),
      ).length,
      csp: w.__npCspViolations ?? [],
    };
  });
  expect(state).toEqual({ ran: 0, elements: 0, scripts: 0, csp: [] });
}

/**
 * The value is on the page as text: either visible or in a title, an accessible name or an input
 * value. Whitespace, zero-width and direction characters are compared without: the browser may
 * drop the invisible ones from innerText, and names are saved on one line with single spaces
 * (JavaScript counts U+FEFF as a space).
 */
export async function expectRenderedAsText(page: Page, value: string, probe = 40) {
  const strip = (text: string) =>
    text.replace(/[\s\u200B-\u200D\u2060\uFEFF\u202A-\u202E\u2066-\u2069]/g, '');
  const needle = strip(value).slice(0, probe);
  const found = await page.evaluate((needle) => {
    const clean = (text: string) =>
      text.replace(/[\s\u200B-\u200D\u2060\uFEFF\u202A-\u202E\u2066-\u2069]/g, '');
    if (clean(document.body.innerText).includes(needle)) return 'text';
    for (const element of Array.from(document.querySelectorAll('[title], [aria-label]'))) {
      const attrs = [element.getAttribute('title'), element.getAttribute('aria-label')];
      if (attrs.some((attr) => attr !== null && clean(attr).includes(needle))) return 'attribute';
    }
    for (const input of Array.from(document.querySelectorAll('input, textarea'))) {
      if (clean((input as HTMLInputElement).value).includes(needle)) return 'value';
    }
    return null;
  }, needle);
  expect(found, `"${needle.slice(0, 30)}" rendered as text`).not.toBeNull();
}
