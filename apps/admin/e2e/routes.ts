import path from 'node:path';
import { fileURLToPath } from 'node:url';

import type { AppRoute } from '@netpulse/ui/e2e';

import { ROUTES } from '../src/routes';

/** The app directory of the operations center. a11y.e2e.ts fails when a page.tsx is missing. */
export const APP_DIR = path.resolve(
  path.dirname(fileURLToPath(import.meta.url)),
  '..',
  'src',
  'app',
);

/** Detail pages and where the first link to each is found. */
const DETAILS: readonly AppRoute[] = [
  { pattern: '/nodes/[id]', from: '/nodes' },
  { pattern: '/plans/[id]', from: '/plans' },
  { pattern: '/campaigns/[id]', from: '/campaigns' },
  // The sidebar links /targets/pending, which matches the pattern as well.
  { pattern: '/targets/[id]', from: '/targets', param: /^(?!pending$)/ },
  { pattern: '/providers/[id]', from: '/providers' },
  { pattern: '/incidents/[id]', from: '/incidents' },
  { pattern: '/contributors/[id]', from: '/contributors' },
];

/**
 * Every page of the console: the route table of the sidebar, the detail pages, and the pages
 * outside the console frame. /community/contributors/[id] only redirects to /contributors/[id].
 */
export const ADMIN_ROUTES: readonly AppRoute[] = [
  ...ROUTES.map((route) => ({ pattern: route.href, signedIn: true })),
  ...DETAILS.map((route) => ({ ...route, signedIn: true })),
  { pattern: '/login' },
  // The component reference. The suite starts the app with NETPULSE_DEV_UI=1.
  { pattern: '/dev/ui', signedIn: true },
];

/** Routes of the app directory that are no page of their own. */
export const REDIRECT_ONLY = new Set(['/community/contributors/[id]']);

/**
 * Pages the route loop cannot reach with the demo operator: /setup sends a finished account to
 * the console. a11y.e2e.ts checks it with the first sign-in of the demo.
 */
export const OWN_TEST = new Set(['/setup']);
