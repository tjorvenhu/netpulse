'use client';

import { useState, useSyncExternalStore } from 'react';

import {
  PasskeyError,
  passkeysSupported,
  toApiError,
  type ApiClient,
  type ApiError,
} from '@netpulse/api-client';
import { useApiClient } from '@netpulse/api-client/react';
import { Banner } from '@netpulse/ui';

import { useT } from '@/i18n/client';

/** Why a passkey ceremony ended without a result. A cancelled ceremony is not a failure. */
export type PasskeyFailure =
  | { kind: 'demo' }
  | { kind: 'unsupported' }
  | { kind: 'failed' }
  | { kind: 'api'; error: ApiError };

/**
 * Sorts what a ceremony threw. Null for a closed browser dialog or a timeout: the person chose
 * that, there is nothing to report. In demo mode every ceremony answers 503 by design.
 */
export function passkeyFailure(cause: unknown, demo: boolean): PasskeyFailure | null {
  if (cause instanceof PasskeyError) {
    if (cause.code === 'cancelled') return null;
    return { kind: cause.code };
  }
  const error = toApiError(cause);
  if (demo && error.status === 503) return { kind: 'demo' };
  return { kind: 'api', error };
}

const subscribeNothing = () => () => undefined;

/** passkeysSupported() in the browser, false on the server so that hydration matches. */
export function usePasskeysSupported(): boolean {
  return useSyncExternalStore(subscribeNothing, passkeysSupported, () => false);
}

export interface PasskeyAction<TInput, TOutput> {
  /** Resolves with the result, or undefined when the ceremony failed or was cancelled. */
  run: (input: TInput) => Promise<TOutput | undefined>;
  pending: boolean;
  failure: PasskeyFailure | null;
  reset: () => void;
}

/**
 * Runs a request that includes a browser ceremony (begin, navigator.credentials, finish). Like
 * useMutation, but it keeps the errors of the browser apart from the errors of the API.
 */
export function usePasskeyAction<TInput, TOutput>(
  action: (api: ApiClient, input: TInput) => Promise<TOutput>,
  demo: boolean,
): PasskeyAction<TInput, TOutput> {
  const api = useApiClient();
  const [pending, setPending] = useState(false);
  const [failure, setFailure] = useState<PasskeyFailure | null>(null);

  const run = async (input: TInput) => {
    setPending(true);
    setFailure(null);
    try {
      return await action(api, input);
    } catch (cause) {
      setFailure(passkeyFailure(cause, demo));
      return undefined;
    } finally {
      setPending(false);
    }
  };

  return { run, pending, failure, reset: () => setFailure(null) };
}

/**
 * The message for a failed ceremony. The demo note is information, not an error. `apiMessage`
 * words errors of the API for the place, the detail of the problem is the fallback.
 */
export function PasskeyNote({
  failure,
  apiMessage,
}: {
  failure: PasskeyFailure | null;
  apiMessage?: ((error: ApiError) => string | undefined) | undefined;
}) {
  const t = useT();
  if (!failure) return null;
  switch (failure.kind) {
    case 'demo':
      return (
        <Banner tone="info" title={t('account.passkeys.demoTitle')}>
          {t('account.passkeys.demoText')}
        </Banner>
      );
    case 'unsupported':
      return <Banner tone="warn">{t('account.passkeys.unsupported')}</Banner>;
    case 'failed':
      return <Banner tone="crit">{t('account.passkeys.failed')}</Banner>;
    case 'api':
      return (
        <Banner tone="crit">
          {apiMessage?.(failure.error) ?? failure.error.problem.detail ?? t('ui.error.generic')}
        </Banner>
      );
  }
}
