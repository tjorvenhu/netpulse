import type { SessionInfo, Settled } from '@netpulse/api-client';

/** Where a request goes instead of the page it asked for, or null to render the page. */
export type Gate = '/login' | '/login?step=mfa' | '/setup' | '/' | null;

/** The steps of a first sign-in the session still has to complete. */
export function setupSteps(info: SessionInfo): { password: boolean; factor: boolean } {
  return {
    password: info.password_change_required === true,
    factor: info.mfa_setup_required === true,
  };
}

export function needsSetup(info: SessionInfo): boolean {
  const steps = setupSteps(info);
  return steps.password || steps.factor;
}

/** A second factor exists but was not presented in this session. */
function pendingCode(info: SessionInfo): boolean {
  return info.user.mfa_enabled && !info.mfa_verified;
}

/**
 * The console: without a session to the sign-in, with a pending code to its step, with an
 * unfinished first sign-in to /setup. Other problems render in place (returns null).
 */
export function consoleGate(session: Settled<SessionInfo>): Gate {
  if (!session.ok) {
    const { status, code } = session.problem;
    if (code === 'mfa_required') return '/login?step=mfa';
    if (code === 'password_change_required') return '/setup';
    if (status === 401 || code === 'unauthenticated') return '/login';
    return null;
  }
  const info = session.envelope.data;
  if (pendingCode(info)) return '/login?step=mfa';
  if (needsSetup(info)) return '/setup';
  return null;
}

/** /setup: only for a session that has something left to set up. */
export function setupGate(session: Settled<SessionInfo>): Gate {
  if (!session.ok) {
    const { status, code } = session.problem;
    if (code === 'mfa_required') return '/login?step=mfa';
    if (status === 401 || code === 'unauthenticated') return '/login';
    return null;
  }
  const info = session.envelope.data;
  if (pendingCode(info)) return '/login?step=mfa';
  return needsSetup(info) ? null : '/';
}
