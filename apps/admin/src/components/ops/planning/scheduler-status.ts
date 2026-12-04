'use client';

import type { Envelope, SchedulerStatus } from '@netpulse/api-client';
import { useQuery } from '@netpulse/api-client/react';

import { useCan } from '@/components/shell/session';

/** Cache key of GET /scheduler. The top bar, the scheduler page and the health page share it. */
export const SCHEDULER_KEY = 'admin/scheduler';

const REFRESH_MS = 30_000;

/**
 * State of the scheduler, refreshed every 30 seconds. Not loaded for a role without
 * system.read, which the endpoint requires.
 */
export function useSchedulerStatus(fallbackData?: Envelope<SchedulerStatus>) {
  const canRead = useCan('system.read');
  return useQuery(SCHEDULER_KEY, (api, signal) => api.admin.scheduler.status({ signal }), {
    fallbackData,
    refreshInterval: REFRESH_MS,
    enabled: canRead,
  });
}
