/**
 * Takes screenshots of running apps for visual review.
 *
 *   node tooling/screenshots.mjs --out <dir> [--web http://localhost:3410] [--admin http://localhost:3411]
 *                                [--only <substring>] [--sizes 1440x900,390x844] [--final]
 *
 * Both apps must run in demo mode (NEXT_PUBLIC_NETPULSE_DEMO=1). --final writes compressed
 * WebP files (for docs/design/screenshots), otherwise PNG.
 */
import { mkdir } from 'node:fs/promises';
import path from 'node:path';

import { chromium } from '@playwright/test';
import sharp from 'sharp';

const args = process.argv.slice(2);
const option = (name, fallback) => {
  const index = args.indexOf(`--${name}`);
  return index === -1 ? fallback : args[index + 1];
};
const flag = (name) => args.includes(`--${name}`);

const out = option('out');
if (!out) throw new Error('--out <dir> is required');
const web = option('web', '');
const admin = option('admin', '');
const only = option('only', '');
const final = flag('final');

const SIZES = (option('sizes', '1920x1080,1440x900,1280x800,820x1180,390x844') ?? '')
  .split(',')
  .map((size) => size.split('x').map(Number));

/** [name, app, path, needs admin session] */
const SHOTS = [
  ['web-overview', 'web', '/', false],
  ['web-incidents', 'web', '/incidents', false],
  ['web-community', 'web', '/community', false],
  ['web-coverage', 'web', '/coverage', false],
  ['admin-login', 'admin', '/login', false],
  ['admin-overview', 'admin', '/', true],
  ['admin-nodes', 'admin', '/nodes', true],
  ['admin-health', 'admin', '/health', true],
  ['admin-dev-ui', 'admin', '/dev/ui', true],
].filter(([name]) => name.includes(only));

await mkdir(out, { recursive: true });
const browser = await chromium.launch();
try {
  for (const [width, height] of SIZES) {
    const context = await browser.newContext({
      viewport: { width, height },
      deviceScaleFactor: 1,
      reducedMotion: 'reduce',
      colorScheme: 'dark',
    });
    const page = await context.newPage();
    const problems = [];
    page.on('console', (message) => {
      if (message.type() === 'error') problems.push(message.text());
    });
    page.on('pageerror', (error) => problems.push(String(error)));

    for (const [name, app, route, session] of SHOTS) {
      const base = app === 'web' ? web : admin;
      if (!base) continue;
      const host = new URL(base).hostname;
      if (session) {
        await context.addCookies([{ name: 'np_demo_admin', value: 'ok', domain: host, path: '/' }]);
      } else {
        await context.clearCookies({ name: 'np_demo_admin' });
      }
      problems.length = 0;
      await page.goto(base + route, { waitUntil: 'networkidle' });
      await page.waitForTimeout(600);
      const file = path.join(out, `${name}-${width}x${height}.${final ? 'webp' : 'png'}`);
      // The reference page is long: capture all of it. Other pages: the first screen plus a
      // full-page capture at the two sizes used for layout review.
      const fullPage = name === 'admin-dev-ui';
      const buffer = await page.screenshot({ fullPage, type: 'png' });
      if (final) {
        // WebP stops at 16383 px. The long reference page is cut there.
        const { width: shotWidth = width, height: shotHeight = height } = await sharp(buffer).metadata();
        const image = sharp(buffer);
        if (shotHeight > 16383) image.extract({ left: 0, top: 0, width: shotWidth, height: 16383 });
        await image.webp({ quality: 72, effort: 6 }).toFile(file);
      } else {
        await sharp(buffer).toFile(file);
      }
      console.log(`${file}${problems.length ? `  [${problems.length} console errors]` : ''}`);
      for (const problem of problems.slice(0, 5)) console.log(`    ${problem.slice(0, 300)}`);
    }
    await context.close();
  }
} finally {
  await browser.close();
}
