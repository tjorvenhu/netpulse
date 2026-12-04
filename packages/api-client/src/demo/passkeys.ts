/**
 * Demo handlers of passkeys and the factor overview (/auth/mfa, /auth/passkeys) on both sites.
 *
 * A passkey needs the browser to sign a challenge of a real server, so the demo cannot create or
 * check one: every begin route answers 503 with DEMO_PASSKEY_DETAIL, and the apps show it as a
 * demo note. The operations center lists one passkey of the demo operator that can be renamed
 * and deleted in memory, so the page has something to show.
 */

import type { MFAStatus, Passkey } from '../types-public';
import { DEMO_ADMIN_COOKIE, DEMO_WEB_COOKIE, DEMO_WEB_MFA_COOKIE } from './contract';
import {
  bodyObject,
  mfaRequired,
  notFound,
  param,
  passwordChangeRequired,
  problem,
  stringField,
  unauthenticated,
  validation,
  type Ctx,
  type DemoRoute,
  type Reply,
} from './http';
import type { World } from './model';
import { DAY, iso, rngFor } from './rng';
import { readSession, readSetup, setupSteps } from './session';

const PUBLIC = '/api/v1';
const ADMIN = '/api/admin/v1';

/** The site the demo names for its passkeys. */
export const DEMO_PASSKEY_SITE = 'demo.netpulse.example';

/** Detail of the 503 every passkey ceremony answers in the demo. */
export const DEMO_PASSKEY_DETAIL =
  'The demo cannot create or check passkeys: that needs a real server. On a live site your browser asks for the passkey here.';

const states = new WeakMap<World, { admin: Passkey[]; web: Passkey[] }>();

function stateOf(world: World): { admin: Passkey[]; web: Passkey[] } {
  let current = states.get(world);
  if (!current) {
    const rng = rngFor(world.seed, 'passkeys');
    current = {
      admin: [
        {
          id: rng.uuid(),
          name: 'Security key',
          site: DEMO_PASSKEY_SITE,
          usable_here: true,
          transports: ['usb', 'nfc'],
          synced: false,
          created_at: iso(world.dayStart - 40 * DAY),
          last_used_at: iso(world.dayStart - 2 * DAY),
          clone_warning_at: null,
        },
      ],
      web: [],
    };
    states.set(world, current);
  }
  return current;
}

type Site = 'admin' | 'web';

function session(ctx: Ctx, site: Site): 'mfa' | 'ok' {
  const state = readSession(ctx.options, site === 'admin' ? DEMO_ADMIN_COOKIE : DEMO_WEB_COOKIE);
  if (state === null) throw unauthenticated();
  return state;
}

function unavailable(): never {
  throw problem(503, 'unavailable', 'Unavailable', DEMO_PASSKEY_DETAIL);
}

function webTotp(ctx: Ctx): boolean {
  const header = ctx.options.getCookie
    ? ctx.options.getCookie()
    : typeof document === 'undefined'
      ? ''
      : document.cookie;
  return header.split(';').some((part) => part.trim() === `${DEMO_WEB_MFA_COOKIE}=on`);
}

/** The passkeys of the account. The first administrator of the demo has none. */
function keysOf(ctx: Ctx, site: Site): Passkey[] {
  if (site === 'admin' && readSetup(ctx.options) !== null) return [];
  return stateOf(ctx.world)[site];
}

const status =
  (site: Site) =>
  (ctx: Ctx): Reply<MFAStatus> => {
    session(ctx, site);
    const keys = keysOf(ctx, site);
    const totp = site === 'admin' ? !setupSteps(ctx.options).factor : webTotp(ctx);
    return {
      data: {
        totp,
        passkeys: keys.length,
        passkeys_here: keys.filter((k) => k.usable_here).length,
        recovery_codes: totp || keys.length > 0 ? 10 : 0,
        passkey_site: DEMO_PASSKEY_SITE,
        required: site === 'admin',
      },
    };
  };

const begin =
  (site: Site | null) =>
  (ctx: Ctx): Reply<never> => {
    if (site) session(ctx, site);
    return unavailable();
  };

const listKeys =
  (site: Site) =>
  (ctx: Ctx): Reply<Passkey[]> => {
    session(ctx, site);
    return { data: keysOf(ctx, site) };
  };

/**
 * Like the API, a passkey is added by a session without a pending code or password change.
 * Then the demo says why it cannot go on.
 */
const register =
  (site: Site) =>
  (ctx: Ctx): Reply<never> => {
    if (session(ctx, site) !== 'ok') throw mfaRequired();
    if (site === 'admin' && setupSteps(ctx.options).password) throw passwordChangeRequired();
    return unavailable();
  };

function managed(ctx: Ctx, site: Site): Passkey {
  if (session(ctx, site) !== 'ok') throw mfaRequired();
  const key = keysOf(ctx, site).find((k) => k.id === param(ctx, 'id'));
  if (!key) throw notFound('Passkey not found.');
  return key;
}

const rename =
  (site: Site) =>
  (ctx: Ctx): Reply<Passkey> => {
    const key = managed(ctx, site);
    const name = stringField(bodyObject(ctx), 'name');
    if (name === '' || name.length > 60) {
      throw validation(
        [{ field: 'name', message: 'must have 1 to 60 characters on one line' }],
        'The name is not valid.',
      );
    }
    key.name = name;
    return { data: key };
  };

const removeKey =
  (site: Site) =>
  (ctx: Ctx): Reply<undefined> => {
    const key = managed(ctx, site);
    const body = bodyObject(ctx);
    if (typeof body.password !== 'string' || body.password.length < 8) {
      throw validation(
        [{ field: 'password', message: 'does not match' }],
        'The password is wrong.',
      );
    }
    const state = stateOf(ctx.world);
    state[site] = state[site].filter((k) => k !== key);
    return { data: undefined };
  };

function routes(base: string, site: Site): DemoRoute[] {
  return [
    ['GET', `${base}/auth/mfa`, status(site)],
    ['POST', `${base}/auth/mfa/passkey/begin`, begin(site)],
    ['POST', `${base}/auth/mfa/passkey/verify`, begin(site)],
    ['POST', `${base}/auth/passkeys/login/begin`, begin(null)],
    ['POST', `${base}/auth/passkeys/login/finish`, begin(null)],
    ['GET', `${base}/auth/passkeys`, listKeys(site)],
    ['POST', `${base}/auth/passkeys/register/begin`, register(site)],
    ['POST', `${base}/auth/passkeys/register/finish`, register(site)],
    ['PATCH', `${base}/auth/passkeys/:id`, rename(site)],
    ['DELETE', `${base}/auth/passkeys/:id`, removeKey(site)],
  ];
}

export const PASSKEY_ROUTES: DemoRoute[] = [...routes(PUBLIC, 'web'), ...routes(ADMIN, 'admin')];

/** Admin paths of this module that work before the second factor: they belong to that step. */
export const PASSKEY_ADMIN_OPEN: readonly string[] = [
  `${ADMIN}/auth/mfa`,
  `${ADMIN}/auth/mfa/passkey/begin`,
  `${ADMIN}/auth/mfa/passkey/verify`,
  `${ADMIN}/auth/passkeys/login/begin`,
  `${ADMIN}/auth/passkeys/login/finish`,
  `${ADMIN}/auth/passkeys`,
  `${ADMIN}/auth/passkeys/register/begin`,
  `${ADMIN}/auth/passkeys/register/finish`,
];
