import { describe, expect, it } from 'vitest';

import { ApiError } from '../errors';
import {
  DEMO_ADMIN_SETUP_COOKIE,
  DEMO_LOGIN_EMAIL,
  DEMO_LOGIN_PASSWORD,
  DEMO_MFA_CODE,
  DEMO_SETUP_EMAIL,
} from './index';
import { createJar, demoClient } from './testkit';

const SEED = 43;
const NEW_PASSWORD = 'a new password';

async function problemOf(call: Promise<unknown>): Promise<ApiError> {
  const error = await call.then(
    () => null,
    (caught: unknown) => caught,
  );
  if (!(error instanceof ApiError)) throw new Error('expected an ApiError');
  return error;
}

describe('demo first sign-in of the operations center', () => {
  it('asks for a new password and a second factor before anything else', async () => {
    const jar = createJar();
    const client = demoClient(SEED, jar);

    const login = await client.admin.auth.login({ email: DEMO_SETUP_EMAIL, password: DEMO_LOGIN_PASSWORD });
    expect(login.data.user.email).toBe(DEMO_SETUP_EMAIL);
    expect(login.data.user.mfa_enabled).toBe(false);
    expect(login.data.password_change_required).toBe(true);
    expect(login.data.mfa_setup_required).toBe(true);
    expect(login.data.permissions).toEqual([]);

    // The session endpoint answers, everything else names the missing factor first, as the API does.
    const session = (await client.admin.auth.session()).data;
    expect(session.password_change_required).toBe(true);
    expect(session.mfa_setup_required).toBe(true);
    const blocked = await problemOf(client.admin.overview());
    expect(blocked.status).toBe(401);
    expect(blocked.code).toBe('mfa_required');
    const status = (await client.admin.auth.mfaStatus()).data;
    expect(status.totp).toBe(false);
    expect(status.passkeys).toBe(0);
    expect(status.required).toBe(true);
    expect((await client.admin.auth.passkeys.list()).data).toEqual([]);

    // A passkey needs the new password first.
    expect((await problemOf(client.admin.auth.passkeys.registerBegin(DEMO_LOGIN_PASSWORD))).code).toBe(
      'password_change_required',
    );

    const wrong = await problemOf(
      client.admin.auth.passwordChange({ current_password: 'short', new_password: NEW_PASSWORD }),
    );
    expect(wrong.fieldErrors).toHaveProperty('current_password');
    const weak = await problemOf(
      client.admin.auth.passwordChange({ current_password: DEMO_LOGIN_PASSWORD, new_password: 'short' }),
    );
    expect(weak.fieldErrors).toHaveProperty('new_password');
    const same = await problemOf(
      client.admin.auth.passwordChange({ current_password: NEW_PASSWORD, new_password: NEW_PASSWORD }),
    );
    expect(same.fieldErrors).toHaveProperty('new_password');

    const changed = await client.admin.auth.passwordChange({
      current_password: DEMO_LOGIN_PASSWORD,
      new_password: NEW_PASSWORD,
    });
    expect(changed.data.password_change_required).toBeUndefined();
    expect(changed.data.mfa_setup_required).toBe(true);
    expect(jar.values.get(DEMO_ADMIN_SETUP_COOKIE)).toBe('factor');
    expect((await problemOf(client.admin.overview())).code).toBe('mfa_required');
    // The demo cannot create passkeys: the step is open, the ceremony says so.
    expect((await problemOf(client.admin.auth.passkeys.registerBegin(NEW_PASSWORD))).status).toBe(503);

    const setup = (await client.admin.auth.mfaSetup()).data;
    expect(setup.secret).toMatch(/^[A-Z2-7]+$/);
    expect(setup.provisioning_uri).toContain(encodeURIComponent(DEMO_SETUP_EMAIL));
    expect((await problemOf(client.admin.auth.mfaEnable('111111'))).fieldErrors).toHaveProperty('code');

    const enabled = await client.admin.auth.mfaEnable(DEMO_MFA_CODE);
    expect(enabled.data.recovery_codes).toHaveLength(10);
    expect(enabled.data.session.mfa_setup_required).toBeUndefined();
    expect(enabled.data.session.mfa_verified).toBe(true);
    expect(enabled.data.session.permissions.length).toBeGreaterThan(0);
    expect((await problemOf(client.admin.auth.mfaSetup())).code).toBe('conflict');

    expect((await client.admin.overview()).data.nodes.total).toBeGreaterThan(0);
    expect((await client.admin.auth.session()).data.user.email).toBe(DEMO_SETUP_EMAIL);
    expect((await client.admin.auth.mfaStatus()).data.totp).toBe(true);
    expect((await client.admin.auth.mfaRecoveryCodes(DEMO_MFA_CODE)).data.recovery_codes).toHaveLength(10);

    await client.admin.auth.logout();
    expect(jar.values.has(DEMO_ADMIN_SETUP_COOKIE)).toBe(false);
  });

  it('allows the factor before the password, and the password is still required after it', async () => {
    const client = demoClient(SEED, createJar());
    await client.admin.auth.login({ email: DEMO_SETUP_EMAIL, password: DEMO_LOGIN_PASSWORD });
    await client.admin.auth.mfaSetup();
    const enabled = await client.admin.auth.mfaEnable(DEMO_MFA_CODE);
    expect(enabled.data.session.password_change_required).toBe(true);
    const blocked = await problemOf(client.admin.overview());
    expect(blocked.status).toBe(403);
    expect(blocked.code).toBe('password_change_required');
  });

  it('leaves the demo operator as it was', async () => {
    const jar = createJar();
    const client = demoClient(SEED, jar);
    await client.admin.auth.login({ email: DEMO_SETUP_EMAIL, password: DEMO_LOGIN_PASSWORD });
    const login = await client.admin.auth.login({ email: DEMO_LOGIN_EMAIL, password: DEMO_LOGIN_PASSWORD });
    expect(jar.values.has(DEMO_ADMIN_SETUP_COOKIE)).toBe(false);
    expect(login.data.user.mfa_enabled).toBe(true);
    expect(login.data.mfa_setup_required).toBeUndefined();
    await client.admin.auth.mfaVerify({ code: DEMO_MFA_CODE });
    expect((await problemOf(client.admin.auth.mfaSetup())).code).toBe('conflict');
    expect((await problemOf(client.admin.auth.mfaRecoveryCodes('111111'))).fieldErrors).toHaveProperty('code');
    expect((await client.admin.auth.mfaRecoveryCodes(DEMO_MFA_CODE)).data.recovery_codes).toHaveLength(10);
    const changed = await client.admin.auth.passwordChange({
      current_password: DEMO_LOGIN_PASSWORD,
      new_password: NEW_PASSWORD,
    });
    expect(changed.data.password_change_required).toBeUndefined();
    expect((await client.admin.auth.passkeys.list()).data).toHaveLength(1);
  });
});
