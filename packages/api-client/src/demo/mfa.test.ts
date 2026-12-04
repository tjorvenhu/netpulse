import { describe, expect, it } from 'vitest';

import { ApiError } from '../errors';
import { DEMO_LOGIN_EMAIL, DEMO_LOGIN_PASSWORD, DEMO_MFA_CODE } from './index';
import { createJar, demoClient } from './testkit';

async function problemOf(call: Promise<unknown>): Promise<ApiError> {
  const error = await call.then(
    () => null,
    (reason: unknown) => reason,
  );
  if (!(error instanceof ApiError)) throw new Error('expected an ApiError');
  return error;
}

describe('demo second factor: renew recovery codes and turn off', () => {
  it('renews the codes with a code and turns the factor off with password and code', async () => {
    const client = demoClient(7, createJar());
    await client.public.auth.login({ email: DEMO_LOGIN_EMAIL, password: DEMO_LOGIN_PASSWORD });
    expect((await problemOf(client.public.auth.mfaRecoveryCodes(DEMO_MFA_CODE))).code).toBe('conflict');
    await client.public.auth.mfaSetup();
    await client.public.auth.mfaEnable(DEMO_MFA_CODE);

    expect((await problemOf(client.public.auth.mfaRecoveryCodes('111111'))).fieldErrors).toHaveProperty('code');
    expect((await client.public.auth.mfaRecoveryCodes(DEMO_MFA_CODE)).data.recovery_codes).toHaveLength(10);

    expect((await problemOf(client.public.auth.mfaDisable({ password: '', code: DEMO_MFA_CODE }))).fieldErrors).toHaveProperty('password');
    expect((await problemOf(client.public.auth.mfaDisable({ password: DEMO_LOGIN_PASSWORD, code: '111111' }))).fieldErrors).toHaveProperty('code');
    const off = await client.public.auth.mfaDisable({ password: DEMO_LOGIN_PASSWORD, code: DEMO_MFA_CODE });
    expect(off.data.user.mfa_enabled).toBe(false);

    await client.public.auth.logout();
    const again = await client.public.auth.login({ email: DEMO_LOGIN_EMAIL, password: DEMO_LOGIN_PASSWORD });
    expect(again.data.user.mfa_enabled).toBe(false);
    expect((await client.public.me.session()).data.user.mfa_enabled).toBe(false);
  });
});
