import {
  test as base,
  expect,
  type BrowserContext,
  type Locator,
  type Page,
} from '@playwright/test';

import { URL_ENV } from './harness';

export { expect };

/** Console errors, uncaught exceptions and blocked requests of a page while a test runs. */
export interface Problems {
  console: string[];
  uncaught: string[];
  /** Requests that tried to leave the machine. The suites run without Internet. */
  external: string[];
}

function isLocal(url: URL): boolean {
  if (url.protocol === 'data:' || url.protocol === 'blob:') return true;
  return url.hostname === '127.0.0.1' || url.hostname === 'localhost';
}

async function blockInternet(context: BrowserContext, problems: Problems) {
  await context.route(
    (url) => !isLocal(url),
    (route) => {
      problems.external.push(route.request().url());
      return route.abort('blockedbyclient');
    },
  );
}

function watch(page: Page, problems: Problems) {
  page.on('console', (message) => {
    if (message.type() !== 'error') return;
    const { url } = message.location();
    problems.console.push(url ? `${message.text()} (${url})` : message.text());
  });
  page.on('pageerror', (error) => problems.uncaught.push(String(error)));
}

// Playwright reads the fixtures a fixture needs from the destructured first argument, so a
// fixture without any needs an empty pattern. The second argument is not a React hook.
export const test = base.extend<{ problems: Problems }>({
  // eslint-disable-next-line no-empty-pattern
  baseURL: async ({}, provide) => {
    const url = process.env[URL_ENV];
    if (!url) throw new Error('the global setup did not start the app');
    await provide(url);
  },
  problems: async ({ context, page }, provide) => {
    const problems: Problems = { console: [], uncaught: [], external: [] };
    await blockInternet(context, problems);
    watch(page, problems);
    await provide(problems);
  },
});

/**
 * Prefetches of links whose page fails are logged by the browser as failed resources with
 * "?_rsc=". The visitor sees nothing of it until the link is followed, and the route suites
 * visit every page directly, so these are not counted here.
 */
export function realConsoleErrors(problems: Problems): string[] {
  return problems.console.filter((text) => !text.includes('?_rsc='));
}

/** No uncaught exception, no console error, no request to the Internet. */
export function expectClean(problems: Problems) {
  expect(problems.uncaught, 'uncaught exceptions').toEqual([]);
  expect(realConsoleErrors(problems), 'console errors').toEqual([]);
  expect(problems.external, 'requests to the Internet').toEqual([]);
}

/** The demo banner proves that the app runs as a demo build and not against a real API. */
export async function expectDemo(page: Page) {
  await expect(page.locator('[data-demo-banner="true"]').first()).toBeVisible();
}

/** Demo session cookies. Source: packages/api-client/src/demo/contract.ts. */
export const DEMO_COOKIES = { web: 'np_demo_web', admin: 'np_demo_admin' } as const;
export const DEMO_LOGIN = {
  email: 'operator@demo.example',
  password: 'demo-password',
  code: '000000',
} as const;

/** Signs the browser context in, as the demo does after email, password and second factor. */
export async function signIn(context: BrowserContext, baseURL: string, app: 'web' | 'admin') {
  await context.addCookies([{ name: DEMO_COOKIES[app], value: 'ok', url: baseURL }]);
}

/** Sets the interface language the way the locale switch does. */
export async function setLocale(context: BrowserContext, baseURL: string, locale: 'en' | 'de') {
  await context.addCookies([{ name: 'np_locale', value: locale, url: baseURL }]);
}

/**
 * Waits until the page has rendered its data: no skeletons or busy regions left, and the network
 * quiet. Pages with a live stream never become idle, so the wait is bounded.
 */
export async function settle(page: Page) {
  await page.waitForLoadState('networkidle', { timeout: 5_000 }).catch(() => undefined);
  await page
    .waitForFunction(
      () =>
        document.querySelectorAll('[aria-busy="true"], [data-skeleton], [class*="skeleton" i]')
          .length === 0,
      undefined,
      { timeout: 10_000 },
    )
    .catch(() => undefined);
}

/** Visible text of the page, the way a reader sees it. */
export function visibleText(page: Page): Promise<string> {
  return page.evaluate(() => document.body.innerText);
}

/**
 * Everything a reader or a screen reader gets as text: the visible text, the document title, and
 * the names, descriptions and placeholders in attributes. One entry per line.
 */
export function readableText(page: Page): Promise<string> {
  return page.evaluate(() => {
    const parts = [document.title, document.body.innerText];
    for (const element of Array.from(
      document.body.querySelectorAll('[aria-label], [title], [placeholder], img[alt]'),
    )) {
      for (const name of ['aria-label', 'title', 'placeholder', 'alt']) {
        const value = element.getAttribute(name);
        if (value) parts.push(value);
      }
    }
    return parts.join('\n');
  });
}

/**
 * Presses Tab (or Shift+Tab) until the target has focus. Fails when it is not reached within
 * `max` presses: then it cannot be reached by keyboard in a reasonable way.
 */
export async function tabTo(
  page: Page,
  target: Locator,
  { max = 60, backwards = false }: { max?: number; backwards?: boolean } = {},
) {
  await expect(target).toBeAttached();
  for (let i = 0; i < max; i += 1) {
    if (await target.evaluate((element) => element === document.activeElement)) return;
    await page.keyboard.press(backwards ? 'Shift+Tab' : 'Tab');
  }
  await expect(target, `reached by ${max} presses of Tab`).toBeFocused();
}

/** True when the focus is inside the element. */
export function focusInside(target: Locator): Promise<boolean> {
  return target.evaluate((element) => element.contains(document.activeElement));
}

/** Running CSS animations and transitions that repeat without end, named by animation and element. */
export function endlessAnimations(page: Page): Promise<string[]> {
  return page.evaluate(() =>
    document
      .getAnimations()
      .filter((animation) => {
        const timing = animation.effect?.getComputedTiming();
        return (
          animation.playState === 'running' &&
          timing !== undefined &&
          timing.iterations === Infinity &&
          Number(timing.duration) > 0
        );
      })
      .map((animation) => {
        const target = (animation.effect as KeyframeEffect | null)?.target;
        const name = 'animationName' in animation ? String(animation.animationName) : animation.id;
        const where = target
          ? `${target.tagName.toLowerCase()}.${String(target.className).split(' ')[0] ?? ''}`
          : '?';
        return `${name} on ${where}`;
      }),
  );
}

/** Fails when the page can be scrolled sideways. Wide tables scroll inside their own box. */
export async function expectNoHorizontalScroll(page: Page) {
  const overflow = await page.evaluate(() => {
    const root = document.scrollingElement ?? document.documentElement;
    const excess = root.scrollWidth - root.clientWidth;
    if (excess <= 1) return null;
    // Name the widest elements that stick out, so a failure says where to look.
    const width = root.clientWidth;
    // A scroll box clips what it contains, except absolute elements whose containing block lies
    // outside it (a hidden label in a table cell): those widen the page from inside the box.
    const clipped = (element: Element) => {
      const position = getComputedStyle(element).position;
      const free = position === 'absolute' || position === 'fixed';
      const block = element instanceof HTMLElement ? element.offsetParent : null;
      let insideBlock = !free;
      for (let up = element.parentElement; up && up !== document.body; up = up.parentElement) {
        if (up === block) insideBlock = true;
        if (!insideBlock) continue;
        const overflow = getComputedStyle(up).overflowX;
        if (overflow !== 'visible' && up.getBoundingClientRect().right <= width + 1) return true;
      }
      return false;
    };
    const culprits: string[] = [];
    for (const element of Array.from(document.body.querySelectorAll('*'))) {
      const rect = element.getBoundingClientRect();
      if (rect.right <= width + 1 || rect.width === 0 || clipped(element)) continue;
      const parent = element.parentElement;
      if (parent && parent.getBoundingClientRect().right > width + 1 && !clipped(parent)) continue;
      const name =
        element.tagName.toLowerCase() +
        (element.id ? `#${element.id}` : '') +
        (typeof element.className === 'string' && element.className
          ? `.${element.className.trim().split(/\s+/).slice(0, 2).join('.')}`
          : '');
      culprits.push(`${name} (right ${Math.round(rect.right)} > ${width})`);
      if (culprits.length >= 5) break;
    }
    // Text that runs out of its own box: the box fits, its content does not.
    for (const element of Array.from(document.body.querySelectorAll('*'))) {
      if (culprits.length >= 8) break;
      if (!(element instanceof HTMLElement) || clipped(element)) continue;
      if (getComputedStyle(element).overflowX !== 'visible') continue;
      const rect = element.getBoundingClientRect();
      const spill = element.scrollWidth - element.clientWidth;
      if (spill <= 1 || rect.left + element.scrollWidth <= width + 1) continue;
      if (Array.from(element.children).some((child) => child.scrollWidth > child.clientWidth + 1)) {
        continue;
      }
      const text = (element.textContent ?? '').trim().slice(0, 30);
      culprits.push(
        `${element.tagName.toLowerCase()} "${text}" (content ${element.scrollWidth}px wide)`,
      );
    }
    return { excess, culprits };
  });
  expect(overflow, 'horizontal scroll of the page').toBeNull();
}
