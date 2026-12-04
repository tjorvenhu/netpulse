import { createApiClient } from '../client';
import { ApiError } from '../errors';
import {
  createDemoTransport,
  DEMO_ADMIN_COOKIE,
  DEMO_LOGIN_EMAIL,
  DEMO_LOGIN_PASSWORD,
  DEMO_MFA_CODE,
  DEMO_WEB_COOKIE,
} from './index';
import { createJar, demoClient } from './testkit';
import { OPS_PERMISSIONS } from './session';

const SEED = 41;

async function problemOf(call: Promise<unknown>): Promise<ApiError> {
  const error = await call.then(
    () => null,
    (caught: unknown) => caught,
  );
  expect(error).toBeInstanceOf(ApiError);
  return error as ApiError;
}

describe('admin session', () => {
  it('needs a session for everything except signing in', async () => {
    const client = demoClient(SEED, createJar());
    for (const call of [
      client.admin.auth.session(),
      client.admin.overview(),
      client.admin.nodes.list(),
      client.admin.records('users'),
      client.admin.document('settings'),
      client.admin.nodes.exportCsv(),
      client.admin.savedViews.create({ scope: 'admin.nodes', name: 'x', shared: false, query: {} }),
    ]) {
      const problem = await problemOf(call);
      expect(problem.status).toBe(401);
      expect(problem.code).toBe('unauthenticated');
    }
    // The public API stays open.
    expect((await client.public.overview()).meta.demo).toBe(true);
  });

  it('walks through login, second factor and logout', async () => {
    const jar = createJar();
    const client = demoClient(SEED, jar);

    const badEmail = await problemOf(client.admin.auth.login({ email: 'not-an-address', password: DEMO_LOGIN_PASSWORD }));
    expect(badEmail.status).toBe(400);
    expect(badEmail.code).toBe('validation');
    expect(badEmail.fieldErrors).toHaveProperty('email');
    const empty = await problemOf(client.admin.auth.login({ email: '', password: '' }));
    expect(Object.keys(empty.fieldErrors).sort()).toEqual(['email', 'password']);

    const shortPassword = await problemOf(client.admin.auth.login({ email: DEMO_LOGIN_EMAIL, password: 'short' }));
    expect(shortPassword.status).toBe(401);
    expect(shortPassword.code).toBe('unauthenticated');
    expect(shortPassword.detail).toBeTruthy();
    expect(jar.values.size).toBe(0);

    const login = await client.admin.auth.login({ email: DEMO_LOGIN_EMAIL, password: DEMO_LOGIN_PASSWORD });
    expect(login.data.mfa_verified).toBe(false);
    expect(login.data.permissions).toEqual([]);
    expect(jar.values.get(DEMO_ADMIN_COOKIE)).toBe('mfa');
    expect(jar.written.at(-1)).toBe(`${DEMO_ADMIN_COOKIE}=mfa; Path=/; SameSite=Lax; Max-Age=28800`);

    for (const call of [client.admin.auth.session(), client.admin.overview(), client.admin.records('users')]) {
      const problem = await problemOf(call);
      expect(problem.status).toBe(401);
      expect(problem.code).toBe('mfa_required');
    }

    const wrongCode = await problemOf(client.admin.auth.mfaVerify({ code: '123456' }));
    expect(wrongCode.status).toBe(401);
    expect(wrongCode.detail).toBeTruthy();
    expect(jar.values.get(DEMO_ADMIN_COOKIE)).toBe('mfa');

    const verified = await client.admin.auth.mfaVerify({ code: DEMO_MFA_CODE });
    expect(verified.data.mfa_verified).toBe(true);
    expect(jar.values.get(DEMO_ADMIN_COOKIE)).toBe('ok');
    expect(jar.written.at(-1)).toBe(`${DEMO_ADMIN_COOKIE}=ok; Path=/; SameSite=Lax; Max-Age=28800`);

    const session = (await client.admin.auth.session()).data;
    expect(session.user.email).toBe(DEMO_LOGIN_EMAIL);
    expect(session.user.role).toBe('administrator');
    expect(session.mfa_verified).toBe(true);
    expect(session.permissions).toEqual([
      'nodes.read',
      'nodes.write',
      'targets.read',
      'targets.review',
      'plans.read',
      'plans.write',
      'incidents.read',
      'incidents.write',
      'community.read',
      'community.write',
      'settings.read',
      'users.read',
      'audit.read',
      'releases.read',
      'system.read',
      ...OPS_PERMISSIONS,
    ]);
    expect(session.permissions).not.toContain('scheduler.emergency_reset');
    expect(session.permissions).not.toContain('settings.write');
    expect(session.permissions).not.toContain('users.write');
    expect(Date.parse(session.expires_at)).toBeGreaterThan(Date.parse('2026-12-04T10:30:00Z'));
    expect((await client.admin.overview()).data.nodes.total).toBe(5000);

    // The web app has its own cookie.
    expect((await problemOf(client.public.me.session())).code).toBe('unauthenticated');

    await client.admin.auth.logout();
    expect(jar.values.has(DEMO_ADMIN_COOKIE)).toBe(false);
    expect(jar.written.at(-1)).toBe(`${DEMO_ADMIN_COOKIE}=; Path=/; SameSite=Lax; Max-Age=0`);
    expect((await problemOf(client.admin.auth.session())).code).toBe('unauthenticated');
  });

  it('asks for a session before the second factor', async () => {
    const client = demoClient(SEED, createJar());
    const problem = await problemOf(client.admin.auth.mfaVerify({ code: DEMO_MFA_CODE }));
    expect(problem.code).toBe('unauthenticated');
  });
});

describe('web session', () => {
  it('signs in with one step and protects /me', async () => {
    const jar = createJar();
    const client = demoClient(SEED, jar);

    for (const call of [client.public.me.session(), client.public.contributor.dashboard(), client.public.contributor.nodes.list()]) {
      expect((await problemOf(call)).code).toBe('unauthenticated');
    }
    expect((await problemOf(client.public.auth.login({ email: 'a@b', password: DEMO_LOGIN_PASSWORD }))).code).toBe('validation');

    await client.public.auth.login({ email: DEMO_LOGIN_EMAIL, password: DEMO_LOGIN_PASSWORD });
    expect(jar.values.get(DEMO_WEB_COOKIE)).toBe('ok');
    expect(jar.written.at(-1)).toBe(`${DEMO_WEB_COOKIE}=ok; Path=/; SameSite=Lax; Max-Age=28800`);

    const session = (await client.public.me.session()).data;
    expect(session.user.role).toBe('contributor');
    expect((await client.public.contributor.dashboard()).data.nodes).toHaveLength(4);
    // A web session opens nothing in the operations center.
    expect((await problemOf(client.admin.overview())).code).toBe('unauthenticated');

    await client.public.auth.logout();
    expect(jar.values.has(DEMO_WEB_COOKIE)).toBe(false);
    expect((await problemOf(client.public.me.session())).code).toBe('unauthenticated');
  });

  it('registers and signs in', async () => {
    const jar = createJar();
    const client = demoClient(SEED, jar);
    const missing = await problemOf(client.public.auth.register({ email: DEMO_LOGIN_EMAIL, password: DEMO_LOGIN_PASSWORD, display_name: '' }));
    expect(missing.fieldErrors).toHaveProperty('display_name');
    await client.public.auth.register({ email: 'new@example.org', password: DEMO_LOGIN_PASSWORD, display_name: 'New' });
    expect(jar.values.get(DEMO_WEB_COOKIE)).toBe('ok');
  });

  it('reads document.cookie when no jar is given', async () => {
    const client = createApiClient(createDemoTransport({ seed: SEED, now: () => Date.UTC(2026, 11, 4, 10, 30) }));
    expect((await problemOf(client.public.me.session())).code).toBe('unauthenticated');
    await client.public.auth.login({ email: DEMO_LOGIN_EMAIL, password: DEMO_LOGIN_PASSWORD });
    expect(document.cookie).toContain(`${DEMO_WEB_COOKIE}=ok`);
    expect((await client.public.me.session()).data.user.role).toBe('contributor');
    await client.public.auth.logout();
    expect(document.cookie).not.toContain(DEMO_WEB_COOKIE);
  });
});
