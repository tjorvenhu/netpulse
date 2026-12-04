'use client';

import { useRouter } from 'next/navigation';
import { useCallback } from 'react';

import { toApiError, type Envelope, type MeasurementErasure } from '@netpulse/api-client';
import { useConfirm, useToast } from '@netpulse/ui';

import { useT } from '@/i18n/client';

export interface EraseRequest {
  title: string;
  description: string;
  call: () => Promise<Envelope<MeasurementErasure>>;
}

/**
 * Asks, queues a deletion of stored measurements and reports its status. The toast links to the
 * data rights page, where the request shows its progress. A 409 (nothing matches) gets a
 * readable sentence instead of the server's detail.
 */
export function useEraseMeasurements() {
  const t = useT();
  const confirm = useConfirm();
  const toast = useToast();
  const router = useRouter();

  return useCallback(
    async ({ title, description, call }: EraseRequest): Promise<MeasurementErasure | null> => {
      const ok = await confirm({
        title,
        description,
        confirmLabel: t('dataRights.erase.confirm'),
        tone: 'danger',
      });
      if (!ok) return null;
      try {
        const { data } = await call();
        toast.show({
          tone: 'ok',
          title: t('dataRights.erase.queued'),
          description: t('dataRights.erase.queuedDetail', {
            status: t.dynamic(`dataRights.erasures.status.${data.status}`, undefined, data.status),
            tables: data.tables.length,
          }),
          action: {
            label: t('dataRights.erase.show'),
            onAction: () => router.push('/data-rights'),
          },
        });
        return data;
      } catch (error) {
        const problem = toApiError(error).problem;
        toast.error(
          t('dataRights.erase.failed'),
          problem.status === 409 ? t('dataRights.erase.nothing') : problem.detail || undefined,
        );
        return null;
      }
    },
    [t, confirm, toast, router],
  );
}
