/**
 * Demo sessions. The state lives in a cookie per app, so server components and the browser
 * agree on it without a server that remembers anything.
 */

import type { SessionInfo } from '../types';
import type {
  Export,
  MFAEnabledResponse,
  RecoveryCodesResponse,
  SessionView,
  StatusResponse,
  TOTPSetup,
} from '../types-public';
import {
  DEMO_ADMIN_COOKIE,
  DEMO_ADMIN_SETUP_COOKIE,
  DEMO_LOGIN_EMAIL,
  DEMO_MFA_CODE,
  DEMO_SETUP_EMAIL,
  DEMO_WEB_COOKIE,
  DEMO_WEB_MFA_COOKIE,
  type DemoOptions,
  type DemoSessionState,
  type DemoSetupState,
} from './contract';
import {
  bodyObject,
  conflict,
  mfaRequired,
  mfaSetupRequired,
  notFound,
  param,
  passwordChangeRequired,
  stringField,
  unauthenticated,
  validation,
  type Ctx,
  type Reply,
} from './http';
import { DAY, HOUR, iso, MINUTE, rngFor } from './rng';
import { userSavedViewsOf } from './user-saved-views';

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

/**
 * What a super administrator holds on top of ADMIN_PERMISSIONS. The first administrator of an
 * installation (DEMO_SETUP_EMAIL) is one, as backend/internal/auth/bootstrap.go creates it.
 */
export const SUPER_ADMIN_PERMISSIONS: readonly string[] = [
  'roles.write',
  'scheduler.emergency_reset',
  'keys.rotate',
  'system.update',
];

const WEB_PERMISSIONS: readonly string[] = ['me.read', 'me.write', 'nodes.own'];

function cookieHeader(options: DemoOptions): string {
  if (options.getCookie) return options.getCookie();
  return typeof document === 'undefined' ? '' : document.cookie;
}

function readCookie(options: DemoOptions, name: string): string | null {
  for (const part of cookieHeader(options).split(';')) {
    const separator = part.indexOf('=');
    if (separator < 0) continue;
    if (part.slice(0, separator).trim() !== name) continue;
    return part.slice(separator + 1).trim();
  }
  return null;
}

export function readSession(options: DemoOptions, name: string): DemoSessionState | null {
  const value = readCookie(options, name);
  return value === 'mfa' || value === 'ok' ? value : null;
}

function writeCookie(options: DemoOptions, name: string, value: string | null, maxAgeSec: number): void {
  const cookie =
    value === null
      ? `${name}=; Path=/; SameSite=Lax; Max-Age=0`
      : `${name}=${value}; Path=/; SameSite=Lax; Max-Age=${maxAgeSec}`;
  if (options.setCookie) options.setCookie(cookie);
  else if (typeof document !== 'undefined') document.cookie = cookie;
}

function writeSession(options: DemoOptions, name: string, value: DemoSessionState | null): void {
  writeCookie(options, name, value, MAX_AGE_SEC);
}

/** True once the demo contributor enabled the second factor on the website. */
function webMfaEnabled(options: DemoOptions): boolean {
  return readCookie(options, DEMO_WEB_MFA_COOKIE) === 'on';
}

/** The first sign-in of DEMO_SETUP_EMAIL, or null for the demo operator. */
export function readSetup(options: DemoOptions): DemoSetupState | null {
  const value = readCookie(options, DEMO_ADMIN_SETUP_COOKIE);
  return value === 'password-factor' || value === 'password' || value === 'factor' || value === 'done'
    ? value
    : null;
}

/** Steps the first sign-in still needs. */
export function setupSteps(options: DemoOptions): { password: boolean; factor: boolean } {
  const setup = readSetup(options);
  return {
    password: setup === 'password-factor' || setup === 'password',
    factor: setup === 'password-factor' || setup === 'factor',
  };
}

function writeSetup(options: DemoOptions, steps: { password: boolean; factor: boolean }): void {
  const value: DemoSetupState =
    steps.password && steps.factor
      ? 'password-factor'
      : steps.password
        ? 'password'
        : steps.factor
          ? 'factor'
          : 'done';
  writeCookie(options, DEMO_ADMIN_SETUP_COOKIE, value, MAX_AGE_SEC);
}

function endSetup(options: DemoOptions): void {
  if (readSetup(options) !== null) writeCookie(options, DEMO_ADMIN_SETUP_COOKIE, null, 0);
}

/**
 * Every admin endpoint except the session endpoints needs a session with a verified second
 * factor, and no step of a first sign-in left. Like the API, a missing factor comes first.
 */
export function requireAdmin(options: DemoOptions): void {
  requireAdminSession(options);
  const steps = setupSteps(options);
  if (steps.factor) throw mfaSetupRequired();
  if (steps.password) throw passwordChangeRequired();
}

/** A session of the operations center that is not waiting for the code of its second factor. */
export function requireAdminSession(options: DemoOptions): void {
  const state = readSession(options, DEMO_ADMIN_COOKIE);
  if (state === null) throw unauthenticated();
  if (state === 'mfa') throw mfaRequired();
}

/** /me and everything below it: a session, and the second factor if the account has one. */
export function requireWeb(options: DemoOptions): void {
  const state = readSession(options, DEMO_WEB_COOKIE);
  if (state === null) throw unauthenticated();
  if (state === 'mfa') throw mfaRequired();
}

function sessionInfo(ctx: Ctx, surface: 'admin' | 'web', mfaVerified: boolean): SessionInfo {
  const admin = surface === 'admin';
  const first = admin && readSetup(ctx.options) !== null;
  const steps = admin ? setupSteps(ctx.options) : { password: false, factor: false };
  const ready = mfaVerified && !steps.password && !steps.factor;
  const info: SessionInfo = {
    user: {
      id: admin
        ? rngFor(ctx.world.seed, first ? 'first-admin' : 'operator').uuid()
        : ctx.world.community.me.user_id,
      email: first ? DEMO_SETUP_EMAIL : DEMO_LOGIN_EMAIL,
      display_name: admin
        ? first
          ? 'Demo Administrator'
          : 'Demo Operator'
        : ctx.world.community.me.profile.display_name,
      role: admin ? (first ? 'super_administrator' : 'administrator') : 'contributor',
      locale: 'en',
      mfa_enabled: admin ? !steps.factor : webMfaEnabled(ctx.options),
    },
    mfa_verified: mfaVerified,
    permissions: admin
      ? ready
        ? [...ADMIN_PERMISSIONS, ...(first ? SUPER_ADMIN_PERMISSIONS : [])]
        : []
      : [...WEB_PERMISSIONS],
    expires_at: iso(ctx.now + 8 * HOUR),
  };
  if (steps.password) info.password_change_required = true;
  if (steps.factor) info.mfa_setup_required = true;
  return info;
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
  if (stringField(bodyObject(ctx), 'email').toLowerCase() === DEMO_SETUP_EMAIL) {
    // Without a factor there is no code to ask for: the session may only finish the setup.
    writeSession(ctx.options, DEMO_ADMIN_COOKIE, 'ok');
    writeSetup(ctx.options, { password: true, factor: true });
    return { data: sessionInfo(ctx, 'admin', false) };
  }
  endSetup(ctx.options);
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
  endSetup(ctx.options);
  return { data: undefined };
}

export function adminSession(ctx: Ctx): Reply<SessionInfo> {
  requireAdminSession(ctx.options);
  return { data: sessionInfo(ctx, 'admin', !setupSteps(ctx.options).factor) };
}

/** Like the API: also the way out of a first sign-in. The new password must differ from the old. */
export function adminPasswordChange(ctx: Ctx): Reply<SessionInfo> {
  requireAdminSession(ctx.options);
  checkPasswordChange(ctx);
  const steps = setupSteps(ctx.options);
  if (steps.password) writeSetup(ctx.options, { ...steps, password: false });
  return { data: sessionInfo(ctx, 'admin', !steps.factor) };
}

/** Only the first administrator has no authenticator app yet. The demo operator has one. */
export function adminMfaSetup(ctx: Ctx): Reply<TOTPSetup> {
  requireAdminSession(ctx.options);
  if (!setupSteps(ctx.options).factor) {
    throw conflict('An authenticator app is already enabled for this account.');
  }
  return { data: totpSetup(DEMO_SETUP_EMAIL) };
}

export function adminMfaEnable(ctx: Ctx): Reply<MFAEnabledResponse> {
  requireAdminSession(ctx.options);
  const steps = setupSteps(ctx.options);
  if (!steps.factor) throw conflict('An authenticator app is already enabled for this account.');
  enableCode(ctx);
  writeSetup(ctx.options, { ...steps, factor: false });
  return { data: { recovery_codes: recoveryCodes(ctx), session: sessionInfo(ctx, 'admin', true) } };
}

/** A TOTP code replaces all recovery codes. The guard of the transport checked the session. */
export function adminMfaRecoveryCodes(ctx: Ctx): Reply<RecoveryCodesResponse> {
  demoCode(ctx);
  return { data: { recovery_codes: recoveryCodes(ctx) } };
}

export function webLogin(ctx: Ctx): Reply<SessionInfo> {
  checkCredentials(ctx);
  writeSession(ctx.options, DEMO_WEB_COOKIE, webMfaEnabled(ctx.options) ? 'mfa' : 'ok');
  return { data: sessionInfo(ctx, 'web', false) };
}

const PASSWORD_MIN = 10;
const PASSWORD_MAX = 128;
const EMAIL = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;

function passwordProblem(field: string, password: string): { field: string; message: string } | null {
  if (password.length < PASSWORD_MIN) return { field, message: `must have at least ${PASSWORD_MIN} characters` };
  if (password.length > PASSWORD_MAX) return { field, message: `must have at most ${PASSWORD_MAX} characters` };
  return null;
}

/**
 * Like the API: the account waits for the confirmation of its address, nobody is signed in, and
 * the answer is the same for an address that is already registered.
 */
export function webRegister(ctx: Ctx): Reply<StatusResponse> {
  const body = bodyObject(ctx);
  const password = typeof body.password === 'string' ? body.password : '';
  const errors: { field: string; message: string }[] = [];
  if (stringField(body, 'display_name') === '') errors.push({ field: 'display_name', message: 'Enter a name.' });
  if (!EMAIL.test(stringField(body, 'email'))) errors.push({ field: 'email', message: 'The email address is not valid.' });
  const weak = passwordProblem('password', password);
  if (weak) errors.push(weak);
  if (errors.length > 0) throw validation(errors);
  return { data: { status: 'verification_sent' } };
}

/** Mailed tokens of the demo: any token of at least 8 characters works, "expired" never does. */
function checkToken(body: Record<string, unknown>): void {
  const token = stringField(body, 'token');
  if (token.length < 8 || token === 'expired') {
    throw validation(
      [{ field: 'token', message: 'is invalid or expired' }],
      'The link is not valid or has expired. Request a new one.',
    );
  }
}

export function webVerifyEmail(ctx: Ctx): Reply<undefined> {
  checkToken(bodyObject(ctx));
  return { data: undefined };
}

export function webPasswordForgot(ctx: Ctx): Reply<StatusResponse> {
  if (!EMAIL.test(stringField(bodyObject(ctx), 'email'))) {
    throw validation([{ field: 'email', message: 'The email address is not valid.' }]);
  }
  return { data: { status: 'sent_if_registered' } };
}

export function webPasswordReset(ctx: Ctx): Reply<undefined> {
  const body = bodyObject(ctx);
  checkToken(body);
  const weak = passwordProblem('new_password', typeof body.new_password === 'string' ? body.new_password : '');
  if (weak) throw validation([weak]);
  return { data: undefined };
}

/** The checks of the API: the current password, the length of the new one, and a new value. */
function checkPasswordChange(ctx: Ctx): void {
  const body = bodyObject(ctx);
  const current = typeof body.current_password === 'string' ? body.current_password : '';
  const next = typeof body.new_password === 'string' ? body.new_password : '';
  if (current.length < 8) {
    throw validation([{ field: 'current_password', message: 'does not match' }], 'The current password is wrong.');
  }
  const weak = passwordProblem('new_password', next);
  if (weak) throw validation([weak]);
  if (next === current) {
    throw validation(
      [{ field: 'new_password', message: 'must be different' }],
      'The new password must differ from the current one.',
    );
  }
}

export function webPasswordChange(ctx: Ctx): Reply<SessionInfo> {
  requireWeb(ctx.options);
  checkPasswordChange(ctx);
  return { data: sessionInfo(ctx, 'web', webMfaEnabled(ctx.options)) };
}

/** A fixed secret: the demo accepts only DEMO_MFA_CODE anyway. */
const DEMO_TOTP_SECRET = 'JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP';

function totpSetup(account: string): TOTPSetup {
  const issuer = 'NetPulse Demo';
  const label = encodeURIComponent(`${issuer}:${account}`);
  return {
    secret: DEMO_TOTP_SECRET,
    provisioning_uri: `otpauth://totp/${label}?secret=${DEMO_TOTP_SECRET}&issuer=${encodeURIComponent(issuer)}&algorithm=SHA1&digits=6&period=30`,
  };
}

/** The first code of a new authenticator app. */
function enableCode(ctx: Ctx): void {
  const code = stringField(bodyObject(ctx), 'code');
  if (code === '') throw validation([{ field: 'code', message: 'Enter the 6 digit code.' }]);
  if (code !== DEMO_MFA_CODE) throw validation([{ field: 'code', message: 'is not valid' }], 'The code is not valid.');
}

export function webMfaSetup(ctx: Ctx): Reply<TOTPSetup> {
  requireWeb(ctx.options);
  if (webMfaEnabled(ctx.options)) throw conflict('A second factor is already enabled for this account.');
  return { data: totpSetup(DEMO_LOGIN_EMAIL) };
}

export function webMfaEnable(ctx: Ctx): Reply<MFAEnabledResponse> {
  requireWeb(ctx.options);
  if (webMfaEnabled(ctx.options)) throw conflict('A second factor is already enabled for this account.');
  enableCode(ctx);
  writeCookie(ctx.options, DEMO_WEB_MFA_COOKIE, 'on', 30 * 24 * 3600);
  return { data: { recovery_codes: recoveryCodes(ctx), session: sessionInfo(ctx, 'web', true) } };
}

function recoveryCodes(ctx: Ctx): string[] {
  const rng = rngFor(ctx.world.seed, 'recovery-codes', ctx.now);
  const alphabet = 'abcdefghjkmnpqrstuvwxyz23456789';
  const part = () => Array.from({ length: 5 }, () => alphabet.charAt(rng.int(0, alphabet.length - 1))).join('');
  return Array.from({ length: 10 }, () => `${part()}-${part()}`);
}

function demoCode(ctx: Ctx): void {
  const code = stringField(bodyObject(ctx), 'code');
  if (code === '') throw validation([{ field: 'code', message: 'Enter the 6 digit code.' }]);
  if (code !== DEMO_MFA_CODE) throw validation([{ field: 'code', message: 'is wrong or was already used' }], 'The code is not valid.');
}

/** Like the API: a TOTP code (in the demo always DEMO_MFA_CODE) replaces all recovery codes. */
export function webMfaRecoveryCodes(ctx: Ctx): Reply<RecoveryCodesResponse> {
  requireWeb(ctx.options);
  if (!webMfaEnabled(ctx.options)) throw conflict('No second factor is enabled for this account.');
  demoCode(ctx);
  return { data: { recovery_codes: recoveryCodes(ctx) } };
}

/** Password and code turn the factor off. The demo contributor has a role that may do so. */
export function webMfaDisable(ctx: Ctx): Reply<SessionInfo> {
  requireWeb(ctx.options);
  if (!webMfaEnabled(ctx.options)) throw conflict('No second factor is enabled for this account.');
  const password = typeof bodyObject(ctx).password === 'string' ? (bodyObject(ctx).password as string) : '';
  if (password.length < 8) throw validation([{ field: 'password', message: 'does not match' }], 'The password is wrong.');
  demoCode(ctx);
  writeCookie(ctx.options, DEMO_WEB_MFA_COOKIE, null, 0);
  writeSession(ctx.options, DEMO_WEB_COOKIE, 'ok');
  const info = sessionInfo(ctx, 'web', false);
  return { data: { ...info, user: { ...info.user, mfa_enabled: false } } };
}

/** With a second factor the code is checked. Without one the endpoint answers the session it has. */
export function webMfaVerify(ctx: Ctx): Reply<SessionInfo> {
  const state = readSession(ctx.options, DEMO_WEB_COOKIE);
  if (state === null) throw unauthenticated();
  if (state === 'ok') return { data: sessionInfo(ctx, 'web', webMfaEnabled(ctx.options)) };
  const code = stringField(bodyObject(ctx), 'code');
  if (code === '') throw validation([{ field: 'code', message: 'Enter the 6 digit code.' }]);
  if (code !== DEMO_MFA_CODE) throw unauthenticated('The code is not valid.');
  writeSession(ctx.options, DEMO_WEB_COOKIE, 'ok');
  return { data: sessionInfo(ctx, 'web', true) };
}

export function webLogout(ctx: Ctx): Reply<undefined> {
  writeSession(ctx.options, DEMO_WEB_COOKIE, null);
  return { data: undefined };
}

export function webSession(ctx: Ctx): Reply<SessionInfo> {
  requireWeb(ctx.options);
  return { data: sessionInfo(ctx, 'web', webMfaEnabled(ctx.options)) };
}

// ---------------------------------------------------------------------------
// Sessions, export, deletion
// ---------------------------------------------------------------------------

/** Sessions the demo contributor ended in this process, per seed. */
const endedSessions = new Map<number, Set<string>>();

function demoSessions(ctx: Ctx): SessionView[] {
  const rng = rngFor(ctx.world.seed, 'web-sessions');
  const ended = endedSessions.get(ctx.world.seed) ?? new Set<string>();
  const all: SessionView[] = [
    {
      id: rng.uuid(),
      current: true,
      scope: 'web',
      created_at: iso(ctx.now - 2 * HOUR),
      last_seen_at: iso(ctx.now),
      expires_at: iso(ctx.now + 14 * DAY),
      // Documentation ranges (RFC 5737, RFC 3849).
      ip: '198.51.100.24',
      user_agent: 'Mozilla/5.0 (X11; Linux x86_64; rv:151.0) Gecko/20100101 Firefox/151.0',
      mfa_verified: webMfaEnabled(ctx.options),
    },
    {
      id: rng.uuid(),
      current: false,
      scope: 'web',
      created_at: iso(ctx.now - 6 * DAY),
      last_seen_at: iso(ctx.now - 9 * HOUR - 14 * MINUTE),
      expires_at: iso(ctx.now + 8 * DAY),
      ip: '2001:db8:4f2::17',
      user_agent: 'Mozilla/5.0 (iPhone; CPU iPhone OS 19_2 like Mac OS X) AppleWebKit/605.1.15 Mobile/15E148 Safari/604.1',
      mfa_verified: false,
    },
  ];
  return all.filter((entry) => !ended.has(entry.id));
}

export function webSessionList(ctx: Ctx): Reply<SessionView[]> {
  requireWeb(ctx.options);
  return { data: demoSessions(ctx) };
}

export function webSessionRevoke(ctx: Ctx): Reply<undefined> {
  requireWeb(ctx.options);
  const id = param(ctx, 'id');
  const found = demoSessions(ctx).find((entry) => entry.id === id);
  if (!found) throw notFound('There is no such session.');
  if (found.current) {
    writeSession(ctx.options, DEMO_WEB_COOKIE, null);
    return { data: undefined };
  }
  const ended = endedSessions.get(ctx.world.seed) ?? new Set<string>();
  ended.add(id);
  endedSessions.set(ctx.world.seed, ended);
  return { data: undefined };
}

export function webExport(ctx: Ctx): Reply<Export> {
  const { world } = ctx;
  const { community } = world;
  const me = community.me;
  const nodes = me.nodes.flatMap((index) => world.nodes[index] ?? []);
  const joined = iso(ctx.now - me.joinedDaysAgo * DAY);
  return {
    data: {
      exported_at: iso(ctx.now),
      profile: {
        id: me.user_id,
        email: DEMO_LOGIN_EMAIL,
        display_name: me.profile.display_name,
        role: 'contributor',
        status: 'active',
        locale: 'en',
        email_verified_at: joined,
        mfa_enabled: webMfaEnabled(ctx.options),
        public_profile: me.profile.is_public && !community.profileRemoved,
        public_handle: community.profileRemoved ? null : me.profile.handle,
        last_login_at: iso(ctx.now - 2 * HOUR),
        password_changed_at: null,
        created_at: joined,
        updated_at: iso(ctx.now - DAY),
      },
      organizations: [],
      passkeys: [],
      sessions: demoSessions(ctx).map((entry) => ({ ...entry, revoked_at: null })),
      api_keys: [],
      nodes: nodes.map((node) => ({
        id: node.id,
        public_id: node.public_id,
        name: node.name,
        display_name: node.display_name,
        status: node.status,
        status_reason: node.status_reason,
        health: node.health,
        ownership: node.ownership,
        role: node.role,
        trust_level: node.trust_level,
        trust_score: node.trust_score,
        paused: node.paused,
        paused_reason: node.paused ? 'Paused by the owner.' : '',
        public_visibility: community.nodeSettings.get(node.id)?.public_visibility ?? 'aggregate',
        profile: node.profile,
        tags: node.tags,
        country: node.country,
        region_name: node.region_name,
        city: node.city,
        latitude: node.latitude,
        longitude: node.longitude,
        asn: node.asn,
        as_name: node.as_name,
        isp: node.isp,
        network_type: node.network_type,
        ipv4: node.ipv4,
        ipv6: node.ipv6,
        agent_version: node.agent_version,
        agent_channel: 'stable',
        agent_auto_update: true,
        agent_os: 'linux',
        agent_arch: 'arm64',
        registered_at: node.registered_at,
        approved_at: node.registered_at,
        last_heartbeat_at: node.last_heartbeat_at,
        last_result_at: node.last_heartbeat_at,
        retired_at: null,
      })),
      notification_channels: [],
      notification_rules: [],
      saved_views: [],
      website_saved_views: userSavedViewsOf(ctx.world),
      audit_log: [],
      audit_log_truncated: false,
    },
  };
}

/** Signs the demo contributor out, as a scheduled or completed account deletion does. */
export function endWebSession(options: DemoOptions): void {
  writeSession(options, DEMO_WEB_COOKIE, null);
  writeCookie(options, DEMO_WEB_MFA_COOKIE, null, 0);
}
