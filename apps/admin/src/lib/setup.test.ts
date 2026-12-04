import { describe, expect, it } from 'vitest';

import type { Problem, SessionInfo, Settled } from '@netpulse/api-client';

import { consoleGate, needsSetup, setupGate } from './setup';

function info(over: Partial<SessionInfo> = {}, mfaEnabled = true): SessionInfo {
  return {
    user: {
      id: 'u',
      email: 'admin@example.org',
      display_name: 'Admin',
      role: 'administrator',
      locale: 'en',
      mfa_enabled: mfaEnabled,
    },
    mfa_verified: true,
    permissions: ['nodes.read'],
    expires_at: '2026-12-04T18:00:00Z',
    ...over,
  };
}

const ok = (data: SessionInfo): Settled<SessionInfo> => ({
  ok: true,
  envelope: { data, meta: { generated_at: '2026-12-04T10:00:00Z' } },
});

const failed = (status: number, code: string): Settled<SessionInfo> => {
  const problem: Problem = { type: 'about:blank', title: code, status, code };
  return { ok: false, problem };
};

const fresh = info(
  { mfa_verified: false, permissions: [], password_change_required: true, mfa_setup_required: true },
  false,
);
const passwordOnly = info({ password_change_required: true });
const factorOnly = info({ mfa_verified: false, permissions: [], mfa_setup_required: true }, false);

describe('consoleGate', () => {
  it.each([
    ['no session', failed(401, 'unauthenticated'), '/login'],
    ['pending code as problem', failed(401, 'mfa_required'), '/login?step=mfa'],
    ['password change as problem', failed(403, 'password_change_required'), '/setup'],
    ['server error renders in place', failed(503, 'unavailable'), null],
    ['pending code', ok(info({ mfa_verified: false })), '/login?step=mfa'],
    ['first sign-in', ok(fresh), '/setup'],
    ['password only (role without factor)', ok(passwordOnly), '/setup'],
    ['factor only', ok(factorOnly), '/setup'],
    ['complete session', ok(info()), null],
  ] as const)('%s', (_name, session, want) => {
    expect(consoleGate(session)).toBe(want);
  });
});

describe('setupGate', () => {
  it.each([
    ['no session', failed(401, 'unauthenticated'), '/login'],
    ['pending code as problem', failed(401, 'mfa_required'), '/login?step=mfa'],
    ['pending code', ok(info({ mfa_verified: false })), '/login?step=mfa'],
    ['first sign-in', ok(fresh), null],
    ['factor only', ok(factorOnly), null],
    ['nothing left', ok(info()), '/'],
  ] as const)('%s', (_name, session, want) => {
    expect(setupGate(session)).toBe(want);
  });

  it('reads both flags', () => {
    expect(needsSetup(fresh)).toBe(true);
    expect(needsSetup(info())).toBe(false);
  });
});
