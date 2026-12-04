import { generateKeyPairSync, randomBytes } from 'node:crypto';
import { readFileSync } from 'node:fs';

import {
  test as base,
  expect,
  type Browser,
  type BrowserContext,
  type CDPSession,
  type Page,
} from '@playwright/test';

import { login as adminLoginDe } from '../../apps/admin/src/messages/de/app';
import { login as adminLoginEn, shell as adminShellEn } from '../../apps/admin/src/messages/en/app';
import { security as adminSecurityEn } from '../../apps/admin/src/messages/en/security';
import { setup as adminSetupEn } from '../../apps/admin/src/messages/en/setup';
import { account as accountDe, auth as authDe } from '../../apps/web/src/messages/de/account';
import { account as accountEn, auth as authEn } from '../../apps/web/src/messages/en/account';
import { ui as uiDe } from '../../packages/i18n/src/messages/de/ui';
import { ui as uiEn } from '../../packages/i18n/src/messages/en/ui';

import { E2E, STAFF_PASSWORD } from './stack';

export { expect };

function required(name: string): string {
  const value = process.env[name];
  if (!value) throw new Error(`${name} is not set: the global setup did not start the stack`);
  return value;
}

/** Test password of the contributors in a throwaway database. */
const CONTRIBUTOR_PASSWORD = 'contributor passkey e2e 2026';

export const stack = {
  webUrl: () => required(E2E.webUrl),
  adminUrl: () => required(E2E.adminUrl),
  staff: () => ({ email: required(E2E.staffEmail), password: STAFF_PASSWORD }),
  /** The accounts the sign-up setup creates, one per language. */
  contributor: (locale: 'en' | 'de') => ({
    email: `${locale === 'en' ? 'contributor' : 'mitwirkende'}-${required(E2E.run)}@example.org`,
    password: CONTRIBUTOR_PASSWORD,
    name: locale === 'en' ? 'Passkey Tester' : 'Passkey Testerin',
  }),
};

/** The dictionaries of the apps, so that the tests find what a person reads. */
export const texts = {
  en: { ui: uiEn, auth: authEn, account: accountEn },
  de: { ui: uiDe, auth: authDe, account: accountDe },
  admin: {
    login: adminLoginEn,
    loginDe: adminLoginDe,
    shell: adminShellEn,
    security: adminSecurityEn,
    setup: adminSetupEn,
  },
};

/** Fills the simple {name} placeholders of a message. */
export function fill(message: string, values: Record<string, string>): string {
  return message.replace(/\{(\w+)\}/g, (all, key: string) => values[key] ?? all);
}

/** Uncaught exceptions of the pages of a test. The ceremonies must never crash a page. */
export interface Problems {
  uncaught: string[];
}

export function watch(page: Page, problems: Problems) {
  page.on('pageerror', (error) => problems.uncaught.push(String(error)));
}

/**
 * Skips every test when the global setup found no databases. A fixture, so that it applies to
 * serial groups and their beforeAll hooks as well.
 */
export const test = base.extend<{ stackReady: void }>({
  stackReady: [
    async ({}, use, testInfo) => {
      const skip = process.env[E2E.skip];
      testInfo.skip(Boolean(skip), skip);
      await use();
    },
    { auto: true },
  ],
});

/** True when the suite runs without a stack. For beforeAll hooks, which fixtures do not reach. */
export const skipped = () => Boolean(process.env[E2E.skip]);

/**
 * A browser context as one person: its own client address (the apps pass X-Forwarded-For on
 * to the server, which trusts them), so the sign-in limit per address of one test does not
 * slow down another.
 */
export async function personContext(
  browser: Browser,
  options: { locale?: string } = {},
): Promise<BrowserContext> {
  // A /64 of the documentation prefix 2001:db8::/32: the server counts IPv6 per /64, and two
  // contexts drawing the same network is practically impossible.
  const address = `2001:db8:${randomBytes(2).toString('hex')}:${randomBytes(2).toString('hex')}::1`;
  return browser.newContext({
    locale: options.locale ?? 'en-US',
    reducedMotion: 'reduce',
    extraHTTPHeaders: { 'X-Forwarded-For': address },
  });
}

type WebTexts = (typeof texts)['en'];

/** Email and password in the sign-in form of the website (or of the operations center). */
export async function signInWithPassword(
  page: Page,
  t: Pick<WebTexts, 'ui'>,
  person: { email: string; password: string },
) {
  await page.getByRole('textbox', { name: t.ui.signIn.email, exact: true }).fill(person.email);
  await page
    .getByRole('textbox', { name: t.ui.signIn.password, exact: true })
    .fill(person.password);
  await page.getByRole('button', { name: t.ui.signIn.submit, exact: true }).click();
}

/** Signs out of the website and waits for the sign-in form. */
export async function signOut(page: Page, t: WebTexts) {
  await page.getByRole('button', { name: t.account.signOut }).click();
  await expect(page.getByRole('button', { name: t.ui.signIn.passkey })).toBeVisible();
}

// ---------------------------------------------------------------------------
// Chromium's virtual authenticator (CDP WebAuthn domain)
// ---------------------------------------------------------------------------

export interface StoredCredential {
  credentialId: string;
  isResidentCredential: boolean;
  rpId?: string;
  privateKey: string;
  userHandle?: string;
  signCount: number;
}

/**
 * A platform authenticator with user verification, as a phone or laptop with a fingerprint
 * reader. Presence and verification are answered automatically, without a browser dialog.
 */
export class Authenticator {
  private constructor(
    private readonly cdp: CDPSession,
    readonly id: string,
  ) {}

  static async attach(page: Page, cdp?: CDPSession): Promise<Authenticator> {
    const session = cdp ?? (await page.context().newCDPSession(page));
    if (!cdp) await session.send('WebAuthn.enable', { enableUI: false });
    const { authenticatorId } = await session.send('WebAuthn.addVirtualAuthenticator', {
      options: {
        protocol: 'ctap2',
        transport: 'internal',
        hasResidentKey: true,
        hasUserVerification: true,
        isUserVerified: true,
        automaticPresenceSimulation: true,
      },
    });
    return new Authenticator(session, authenticatorId);
  }

  /** A second authenticator in the same page, after this one was removed. */
  replace(page: Page): Promise<Authenticator> {
    return Authenticator.attach(page, this.cdp);
  }

  async credentials(): Promise<StoredCredential[]> {
    const { credentials } = await this.cdp.send('WebAuthn.getCredentials', {
      authenticatorId: this.id,
    });
    return credentials;
  }

  async add(credential: StoredCredential) {
    await this.cdp.send('WebAuthn.addCredential', { authenticatorId: this.id, credential });
  }

  async remove() {
    await this.cdp.send('WebAuthn.removeVirtualAuthenticator', { authenticatorId: this.id });
  }
}

/** A discoverable passkey for rpId that no server has ever seen: a key of another account. */
export function foreignCredential(rpId: string): StoredCredential {
  const { privateKey } = generateKeyPairSync('ec', { namedCurve: 'P-256' });
  return {
    credentialId: randomBytes(32).toString('base64'),
    isResidentCredential: true,
    rpId,
    privateKey: privateKey.export({ format: 'der', type: 'pkcs8' }).toString('base64'),
    userHandle: randomBytes(16).toString('base64'),
    signCount: 0,
  };
}

// ---------------------------------------------------------------------------
// Mail
// ---------------------------------------------------------------------------

/**
 * The token of the last mail to `to` whose link points at `path`. Without SMTP the server
 * writes mails to its log (auth.LogMailer); the global setup keeps that log in a file.
 */
export async function mailToken(to: string, path: string): Promise<string> {
  const file = required(E2E.serverLog);
  const pattern = new RegExp(`${path.replace(/[/.]/g, '\\$&')}\\?token=([A-Za-z0-9_-]+)`);
  let token: string | undefined;
  await expect
    .poll(
      () => {
        for (const line of readFileSync(file, 'utf8').split('\n')) {
          if (!line.includes('mail not sent')) continue;
          const entry = JSON.parse(line) as { to?: string; text?: string };
          const match = entry.to === to ? entry.text?.match(pattern) : null;
          if (match?.[1]) token = match[1];
        }
        return token;
      },
      { message: `mail to ${to} with a link to ${path}`, timeout: 15_000 },
    )
    .toBeTruthy();
  return token ?? '';
}
