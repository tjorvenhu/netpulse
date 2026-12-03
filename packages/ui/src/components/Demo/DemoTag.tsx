'use client';

import { useSharedT } from '@netpulse/i18n/react';

import { cx } from '../../utils/cx';
import styles from './Demo.module.css';

export interface DemoTagProps {
  className?: string;
}

/**
 * Marks a panel, table or figure whose data comes from the demo fixture provider
 * (meta.demo === true). Every such surface carries it. Render it from the envelope:
 *
 *   {meta?.demo ? <DemoTag /> : null}
 */
export function DemoTag({ className }: DemoTagProps) {
  const t = useSharedT();
  return (
    <span className={cx(styles.tag, className)} title={t('ui.demo.tagHint')} data-demo="true">
      {t('ui.demo.tag')}
    </span>
  );
}
