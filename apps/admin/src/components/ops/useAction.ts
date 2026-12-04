'use client';

import { useCallback, useState } from 'react';

import { toApiError } from '@netpulse/api-client';
import { useToast } from '@netpulse/ui';

import { useT } from '@/i18n/client';

export interface ActionMessages {
  /** Toast after success. */
  success: string;
  /** Title of the error toast. The detail of the server goes below it. Defaults to "The action failed." */
  failure?: string;
}

/**
 * Runs a request that needs no dialog (sync a source, start a scheduler run) and reports the
 * outcome as a toast. Resolves with the result, or undefined when it failed.
 *
 *   const { run, pending } = useAction();
 *   await run(() => api.admin.discovery.sync(id), { success: t('opsTargets.discovery.synced') });
 */
export function useAction() {
  const t = useT();
  const toast = useToast();
  const [pending, setPending] = useState<string | null>(null);

  const run = useCallback(
    async <T>(call: () => Promise<T>, messages: ActionMessages, key = 'default'): Promise<T | undefined> => {
      setPending(key);
      try {
        const result = await call();
        toast.ok(messages.success);
        return result;
      } catch (cause) {
        toast.error(messages.failure ?? t('ops.kit.failed'), toApiError(cause).problem.detail);
        return undefined;
      } finally {
        setPending(null);
      }
    },
    [t, toast],
  );

  /** Key of the running action, to show `loading` on the right button. */
  return { run, pending };
}
