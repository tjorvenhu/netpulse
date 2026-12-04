'use client';

import { useCallback } from 'react';

import { toApiError, type Envelope, type Problem } from '@netpulse/api-client';
import { useConfirm, useToast, type ConfirmOptions } from '@netpulse/ui';

export interface ActionOptions {
  /** Toast after success. Without it the action is silent on success. */
  success?: string | undefined;
  /** Second line of the success toast. */
  successDetail?: string | undefined;
  /** Title of the error toast. The detail of the problem is its second line. */
  failure: string;
  /** Asks first. The action does not run when the operator cancels. */
  confirm?: ConfirmOptions | undefined;
}

export type ActionResult<T> =
  | { ok: true; envelope: Envelope<T> }
  | { ok: false; problem: Problem | null };

/**
 * Runs one call of the admin API as an operator action: optional confirmation, a toast for the
 * outcome, the problem for the caller. `problem` is null when the operator cancelled.
 *
 *   const act = useAction();
 *   const result = await act(() => api.admin.users.resetMfa(user.id), {
 *     confirm: { title: t('accounts.users.resetMfaTitle'), confirmLabel: t('accounts.users.resetMfa'), tone: 'danger' },
 *     success: t('accounts.users.mfaReset'),
 *     failure: t('accounts.users.actionFailed'),
 *   });
 *   if (result.ok) reload();
 */
export function useAction() {
  const confirm = useConfirm();
  const toast = useToast();

  return useCallback(
    async <T>(call: () => Promise<Envelope<T>>, options: ActionOptions): Promise<ActionResult<T>> => {
      if (options.confirm && !(await confirm(options.confirm))) return { ok: false, problem: null };
      try {
        const envelope = await call();
        if (options.success) toast.ok(options.success, options.successDetail);
        return { ok: true, envelope };
      } catch (error) {
        const problem = toApiError(error).problem;
        toast.error(options.failure, problem.detail || undefined);
        return { ok: false, problem };
      }
    },
    [confirm, toast],
  );
}
