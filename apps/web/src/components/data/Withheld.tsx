'use client';

import { useT } from '@/i18n/client';

/** A count of a group below the minimum group: said in words, never shown as 0. */
export function Withheld() {
  const t = useT();
  return <span title={t('data.withheldHint')}>{t('data.withheld')}</span>;
}
