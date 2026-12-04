'use client';

import type { SeriesUnit, ValueParts } from '@netpulse/i18n';
import { useFormatters } from '@netpulse/i18n/react';

import { cx } from '../../utils/cx';
import { NoData } from './NoData';
import styles from './Value.module.css';

export type ValueUnit = SeriesUnit | 'integer' | 'compact' | 'duration' | 'decimal';

export interface ValueProps {
  /** null and undefined render as "no data". */
  value: number | null | undefined;
  /**
   * How to format: a unit of the API (ms, percent, ratio, count, per_sec, per_minute, bytes,
   * megabytes) or integer, compact (12.4K), decimal, duration (seconds as "3d 4h").
   */
  unit?: ValueUnit;
  /** Custom formatting. Wins over `unit`. */
  format?: (value: number) => ValueParts | string;
  className?: string;
}

/**
 * A number, typeset: tabular figures, the unit smaller and dimmer than the value, and
 * "no data" where there is none. Use it in tables, lists and definition lists.
 */
export function Value({ value, unit = 'integer', format, className }: ValueProps) {
  const fmt = useFormatters();
  if (value === null || value === undefined || Number.isNaN(value)) {
    return <NoData className={className} />;
  }
  let parts: ValueParts;
  if (format) {
    const formatted = format(value);
    parts = typeof formatted === 'string' ? { value: formatted, unit: '' } : formatted;
  } else if (unit === 'integer') {
    parts = { value: fmt.integer(value), unit: '' };
  } else if (unit === 'compact') {
    parts = { value: fmt.compact(value), unit: '' };
  } else if (unit === 'decimal') {
    parts = { value: fmt.decimal(value), unit: '' };
  } else if (unit === 'duration') {
    parts = { value: fmt.duration(value), unit: '' };
  } else {
    parts = fmt.unit(value, unit);
  }
  return (
    <span className={cx(styles.value, className)}>
      {parts.value}
      {parts.unit ? <span className={styles.unit}>{parts.unit}</span> : null}
    </span>
  );
}
