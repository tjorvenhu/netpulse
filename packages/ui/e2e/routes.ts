import { readdirSync } from 'node:fs';
import path from 'node:path';

import { expect, type Page } from '@playwright/test';

import { settle } from './fixtures';

/**
 * A page of an app. A detail page names the list it is reached from: the suite opens the list
 * and follows the first link, so it always gets an ID the demo world knows.
 */
export interface AppRoute {
  /** Pattern as in the app directory, "/countries/[code]". */
  pattern: string;
  /** Needs the demo session. */
  signedIn?: boolean;
  /** Where the first link to the detail page is found. */
  from?: string;
  /** What the value of the dynamic segment has to look like, when other links share the prefix. */
  param?: RegExp;
}

/** Page routes of a Next.js app directory. Route groups "(name)" do not appear in the URL. */
export function appRoutes(dir: string, prefix = ''): string[] {
  const found: string[] = [];
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    if (entry.isFile() && entry.name === 'page.tsx') found.push(prefix === '' ? '/' : prefix);
    if (!entry.isDirectory()) continue;
    const segment = /^\(.*\)$/.test(entry.name) ? '' : `/${entry.name}`;
    found.push(...appRoutes(path.join(dir, entry.name), `${prefix}${segment}`));
  }
  return found;
}

function linkPattern(pattern: string): RegExp {
  const escaped = pattern
    .split('/')
    .map((part) =>
      /^\[.+\]$/.test(part) ? '[^/?#]+' : part.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'),
    )
    .join('/');
  return new RegExp(`^${escaped}$`);
}

/** The concrete path of a route: the pattern itself, or the first matching link on its list. */
export async function resolvePath(page: Page, route: AppRoute): Promise<string> {
  if (!route.from) return route.pattern;
  await page.goto(route.from);
  await settle(page);
  const pattern = linkPattern(route.pattern);
  const fits = (path: string) =>
    pattern.test(path) && (!route.param || route.param.test(path.split('/').pop() ?? ''));
  const firstLink = async () => {
    const hrefs = await page
      .locator('a[href]')
      .evaluateAll((links) => links.map((link) => link.getAttribute('href') ?? ''));
    return hrefs.find((candidate) => fits(candidate.split(/[?#]/)[0] ?? '')) ?? null;
  };
  await expect
    .poll(firstLink, { message: `a link to ${route.pattern} on ${route.from}` })
    .not.toBeNull();
  return (await firstLink())!;
}
