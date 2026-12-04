/**
 * Demo sessions. The state lives in a cookie per app, so server components and the browser
 * agree on it without a server that remembers anything.
 */

import type { SessionInfo } from '../types';
import {
  DEMO_ADMIN_COOKIE,
  DEMO_LOGIN_EMAIL,
  DEMO_MFA_CODE,
  DEMO_WEB_COOKIE,
  type DemoOptions,
  type DemoSessionState,
} from './contract';
import { bodyObject, mfaRequired, stringField, unauthenticated, validation, type Ctx, type Reply } from './http';
import { HOUR, iso, rngFor } from './rng';

const MAX_AGE_SEC = 8 * 3600;

/** The permissions of the role administrator, as backend/internal/auth/rbac.go grants them. */
export const ADMIN_PERMISSIONS: readonly string[] = [
  'nodes.read',
  'nodes.write',
  'groups.write',
  'targets.read',
  'targets.write',
  'targets.review',
  'blocklist.write',
  'plans.read',
  'plans.write',
  'measurements.read',
  'scheduler.run',
  'scheduler.emergency_stop',
  'jobs.write',
  'campaigns.write',
  'incidents.read',
  'incidents.write',
  'routing.read',
  'routing.write',
  'coverage.read',
  'discovery.sync',
  'reports.write',
  'community.read',
  'community.write',
  'settings.read',
  'settings.write',
  'users.read',
  'users.write',
  'audit.read',
  'releases.read',
  'releases.write',
  'notifications.read',
  'notifications.write',
  'apikeys.read',
  'apikeys.write',
  'enrollment.read',
  'enrollment.write',
  'policies.write',
  'storage.write',
  'views.write',
  'system.read',
];

const WEB_PERMISSIONS: readonly string[] = ['me.read', 'me.write', 'nodes.own'];

function cookieHeader(options: DemoOptions): string {
  if (options.getCookie) return options.getCookie();
  return typeof document === 'undefined' ? '' : document.cookie;
}

export function readSession(options: DemoOptions, name: string): DemoSessionState | null {
  for (const part of cookieHeader(options).split(';')) {
    const separator = part.indexOf('=');
    if (separator < 0) continue;
    if (part.slice(0, separator).trim() !== name) continue;
    const value = part.slice(separator + 1).trim();
    return value === 'mfa' || value === 'ok' ? value : null;
  }
  return null;
}

function writeSession(options: DemoOptions, name: string, value: DemoSessionState | null): void {
  const cookie =
    value === null
      ? `${name}=; Path=/; SameSite=Lax; Max-Age=0`
      : `${name}=${value}; Path=/; SameSite=Lax; Max-Age=${MAX_AGE_SEC}`;
  if (options.setCookie) options.setCookie(cookie);
  else if (typeof document !== 'undefined') document.cookie = cookie;
}

/** Every admin endpoint except the session endpoints needs a session with a verified second factor. */
export function requireAdmin(options: DemoOptions): void {
  const state = readSession(options, DEMO_ADMIN_COOKIE);
  if (state === null) throw unauthenticated();
  if (state === 'mfa') throw mfaRequired();
}

export function requireWeb(options: DemoOptions): void {
  if (readSession(options, DEMO_WEB_COOKIE) !== 'ok') throw unauthenticated();
}

function sessionInfo(ctx: Ctx, surface: 'admin' | 'web', mfaVerified: boolean): SessionInfo {
  const admin = surface === 'admin';
  return {
    user: {
      id: admin ? rngFor(ctx.world.seed, 'operator').uuid() : ctx.world.community.me.user_id,
      email: DEMO_LOGIN_EMAIL,
      display_name: admin ? 'Demo Operator' : ctx.world.community.me.profile.display_name,
      role: admin ? 'administrator' : 'contributor',
      locale: 'en',
      mfa_enabled: admin,
    },
    mfa_verified: mfaVerified,
    permissions: admin ? (mfaVerified ? [...ADMIN_PERMISSIONS] : []) : [...WEB_PERMISSIONS],
    expires_at: iso(ctx.now + 8 * HOUR),
  };
}

function checkCredentials(ctx: Ctx): void {
  const body = bodyObject(ctx);
  const email = stringField(body, 'email');
  const password = typeof body.password === 'string' ? body.password : '';
  const errors: { field: string; message: string }[] = [];
  if (email === '') errors.push({ field: 'email', message: 'Enter an email address.' });
  else if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email)) {
    errors.push({ field: 'email', message: 'The email address is not valid.' });
  }
  if (password === '') errors.push({ field: 'password', message: 'Enter a password.' });
  if (errors.length > 0) throw validation(errors);
  if (password.length < 8) throw unauthenticated('Email address or password is wrong.');
}

export function adminLogin(ctx: Ctx): Reply<SessionInfo> {
  checkCredentials(ctx);
  writeSession(ctx.options, DEMO_ADMIN_COOKIE, 'mfa');
  return { data: sessionInfo(ctx, 'admin', false) };
}

export function adminMfaVerify(ctx: Ctx): Reply<SessionInfo> {
  if (readSession(ctx.options, DEMO_ADMIN_COOKIE) === null) throw unauthenticated();
  const code = stringField(bodyObject(ctx), 'code');
  if (code === '') throw validation([{ field: 'code', message: 'Enter the 6 digit code.' }]);
  if (code !== DEMO_MFA_CODE) throw unauthenticated('The code is not valid.');
  writeSession(ctx.options, DEMO_ADMIN_COOKIE, 'ok');
  return { data: sessionInfo(ctx, 'admin', true) };
}

export function adminLogout(ctx: Ctx): Reply<undefined> {
  writeSession(ctx.options, DEMO_ADMIN_COOKIE, null);
  return { data: undefined };
}

export function adminSession(ctx: Ctx): Reply<SessionInfo> {
  requireAdmin(ctx.options);
  return { data: sessionInfo(ctx, 'admin', true) };
}

export function webLogin(ctx: Ctx): Reply<SessionInfo> {
  checkCredentials(ctx);
  writeSession(ctx.options, DEMO_WEB_COOKIE, 'ok');
  return { data: sessionInfo(ctx, 'web', false) };
}

export function webRegister(ctx: Ctx): Reply<SessionInfo> {
  const body = bodyObject(ctx);
  if (stringField(body, 'display_name') === '') {
    throw validation([{ field: 'display_name', message: 'Enter a name.' }]);
  }
  return webLogin(ctx);
}

/** The demo contributor has no second factor. The endpoint answers the session it already has. */
export function webMfaVerify(ctx: Ctx): Reply<SessionInfo> {
  requireWeb(ctx.options);
  return { data: sessionInfo(ctx, 'web', false) };
}

export function webLogout(ctx: Ctx): Reply<undefined> {
  writeSession(ctx.options, DEMO_WEB_COOKIE, null);
  return { data: undefined };
}

export function webSession(ctx: Ctx): Reply<SessionInfo> {
  requireWeb(ctx.options);
  return { data: sessionInfo(ctx, 'web', false) };
}
