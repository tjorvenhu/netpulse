import path from 'node:path';
import { fileURLToPath } from 'node:url';

import type { AppRoute } from '@netpulse/ui/e2e';

/** The app directory of the website. a11y.e2e.ts fails when a page.tsx is missing below. */
export const APP_DIR = path.resolve(
  path.dirname(fileURLToPath(import.meta.url)),
  '..',
  'src',
  'app',
);

/** Every page of the website. */
export const WEB_ROUTES: readonly AppRoute[] = [
  { pattern: '/' },
  { pattern: '/incidents' },
  { pattern: '/incidents/[id]', from: '/incidents' },
  { pattern: '/countries' },
  { pattern: '/countries/[code]', from: '/countries' },
  { pattern: '/networks' },
  { pattern: '/networks/[asn]', from: '/networks' },
  { pattern: '/dns' },
  { pattern: '/dns/[slug]', from: '/dns' },
  { pattern: '/cloud' },
  { pattern: '/services' },
  { pattern: '/targets/[slug]', from: '/services' },
  { pattern: '/ixps' },
  { pattern: '/ixps/[slug]', from: '/ixps' },
  { pattern: '/routing' },
  { pattern: '/explore' },
  { pattern: '/coverage' },
  { pattern: '/status' },
  { pattern: '/community' },
  { pattern: '/community/leaderboard' },
  { pattern: '/community/achievements' },
  { pattern: '/community/contributors/[handle]', from: '/community/leaderboard' },
  { pattern: '/about/measurements' },
  { pattern: '/about/measurements/report' },
  { pattern: '/data-sources' },
  { pattern: '/privacy' },
  { pattern: '/api-docs' },
  { pattern: '/join' },
  { pattern: '/claim' },
  { pattern: '/login' },
  { pattern: '/register' },
  { pattern: '/account/forgot-password' },
  { pattern: '/account/reset-password' },
  { pattern: '/account/verify-email' },
  { pattern: '/account/cancel-deletion' },
  { pattern: '/account', signedIn: true },
  { pattern: '/account/profile', signedIn: true },
  { pattern: '/account/security', signedIn: true },
  { pattern: '/account/notifications', signedIn: true },
  { pattern: '/account/api-keys', signedIn: true },
  { pattern: '/account/data', signedIn: true },
  { pattern: '/account/organizations', signedIn: true },
  { pattern: '/account/organizations/[id]', signedIn: true, from: '/account/organizations' },
  { pattern: '/account/nodes/[id]', signedIn: true, from: '/account' },
];
