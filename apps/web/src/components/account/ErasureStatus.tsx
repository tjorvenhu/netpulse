'use client';

import type { MeasurementErasure } from '@netpulse/api-client';
import { Tag } from '@netpulse/ui';

import { useT } from '@/i18n/client';

/** The state of a request to delete measurements as a tag: the text carries it, the tone repeats it. */
export function ErasureStatus({ entry }: { entry: MeasurementErasure }) {
  const t = useT();
  const tone = entry.status === 'failed' ? 'crit' : entry.status === 'done' ? 'neutral' : 'info';
  return <Tag tone={tone}>{t(`account.erasure.status.${entry.status}`)}</Tag>;
}
