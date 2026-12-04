import AxeBuilder from '@axe-core/playwright';
import { expect, test, type Page } from '@playwright/test';

/** WCAG 2.2 A and AA plus axe best practices (landmarks, headings, regions). */
const TAGS = ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa', 'best-practice'];

/**
 * Best-practice rules that are only "moderate" for axe but that this project treats as failures:
 * a page needs one main landmark, one h1, and content inside landmarks.
 */
const ENFORCED_MODERATE = new Set([
  'landmark-one-main',
  'landmark-no-duplicate-main',
  'landmark-unique',
  'page-has-heading-one',
  'heading-order',
  'region',
  'empty-heading',
]);

/** A violation that is known, tracked elsewhere and reported instead of failing. */
export interface KnownIssue {
  rule: string;
  /** Matches the outer HTML of the offending element. */
  html: RegExp;
  reason: string;
}

export interface A11yOptions {
  /** CSS selectors axe leaves out. */
  exclude?: string[];
  /** Rules switched off for this page, each with a reason in the calling test. */
  disableRules?: string[];
  known?: readonly KnownIssue[];
}

/**
 * Violations inside @netpulse/globe. That package has its own owner and suite; the fix is
 * described in docs/implementation-plan.md (UI test section). Listed so that a new violation
 * in the globe still fails.
 */
export const GLOBE_KNOWN_ISSUES: readonly KnownIssue[] = [
  {
    rule: 'definition-list',
    html: /data-globe-readout/,
    reason: 'globe readout: status note and demo tag are a <div> with text inside the <dl>',
  },
  {
    rule: 'scrollable-region-focusable',
    html: /data-globe-legend/,
    reason: 'globe legend scrolls on short screens but cannot take focus',
  },
];

/**
 * Runs axe on the current page. Fails on every serious or critical violation and on the
 * enforced moderate rules; other findings are attached to the report as annotations.
 */
export async function expectAccessible(page: Page, options: A11yOptions = {}) {
  let builder = new AxeBuilder({ page }).withTags(TAGS);
  for (const selector of options.exclude ?? []) builder = builder.exclude(selector);
  if (options.disableRules?.length) builder = builder.disableRules(options.disableRules);
  const { violations: raw } = await builder.analyze();

  const known = options.known ?? [];
  const violations = raw
    .map((v) => {
      const nodes = v.nodes.filter((node) => {
        const issue = known.find((k) => k.rule === v.id && k.html.test(node.html));
        if (!issue) return true;
        test
          .info()
          .annotations.push({ type: 'a11y-known', description: `${v.id}: ${issue.reason}` });
        return false;
      });
      return { ...v, nodes };
    })
    .filter((v) => v.nodes.length > 0);

  const failing = violations.filter(
    (v) => v.impact === 'serious' || v.impact === 'critical' || ENFORCED_MODERATE.has(v.id),
  );
  for (const v of violations) {
    if (failing.includes(v)) continue;
    test.info().annotations.push({
      type: 'a11y',
      description: `${v.id} (${v.impact ?? 'n/a'}): ${v.nodes.length} element(s) on ${page.url()}`,
    });
  }

  const report = failing.map((v) => ({
    rule: v.id,
    impact: v.impact,
    help: v.help,
    targets: v.nodes.slice(0, 6).map((node) => ({
      target: node.target.join(' '),
      html: node.html.slice(0, 200),
      summary: node.failureSummary?.split('\n').slice(0, 3).join(' | '),
    })),
  }));
  expect(report, `accessibility violations on ${page.url()}`).toEqual([]);
}
