'use client';

import { useSharedT } from '@netpulse/i18n/react';

import { cx } from '../../utils/cx';
import styles from './Value.module.css';

export interface NoDataProps {
  /** Replaces the words "no data", e.g. with "insufficient data". */
  label?: string;
  /** Shows the hatched swatch before the words. For figures and key numbers. */
  hatch?: boolean;
  className?: string;
}

/**
 * What stands in place of a value that is null. Words, optionally with the neutral hatch.
 * Never a zero, never a dash that could be read as "nothing wrong".
 */
export function NoData({ label, hatch, className }: NoDataProps) {
  const t = useSharedT();
  return (
    <span className={cx(styles.noData, className)} data-no-data="true">
      {hatch ? <span className={styles.hatch} aria-hidden="true" /> : null}
      {label ?? t('ui.noData')}
    </span>
  );
}
