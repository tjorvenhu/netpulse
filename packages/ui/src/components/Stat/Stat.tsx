'use client';

import type { SeriesUnit, ValueParts } from '@netpulse/i18n';
import { useFormatters, useSharedT } from '@netpulse/i18n/react';
import { useEffect, useRef, useState, type ReactNode } from 'react';

import { cx } from '../../utils/cx';
import { usePrefersReducedMotion } from '../../utils/reduced-motion';
import { NoData } from '../Value/NoData';
import styles from './Stat.module.css';

export interface StatProps {
  label: ReactNode;
  /** null and undefined show the "no data" state, never 0. */
  value: number | null | undefined;
  /** Unit of the API, or integer (default) or compact. */
  unit?: SeriesUnit | 'integer' | 'compact';
  /** Custom formatting. Wins over `unit`. */
  format?: (value: number) => ValueParts | string;
  /** 24 h change as a ratio (0.023 is +2.3 %). null hides it. */
  change24h?: number | null | undefined;
  /** A second line under the value, e.g. "of 4,812" or a CoverageLine. */
  note?: ReactNode;
  /** Replaces the words of the "no data" state, e.g. "insufficient data". */
  noDataLabel?: string;
  size?: 'sm' | 'md' | 'lg';
  /** Label left and value right on one line (for definition-list like columns). */
  inline?: boolean;
  className?: string;
}

const ROLL_MS = 420;

/** Rolls from the previous value to the next one. Only on change, never on mount. */
function useRolledNumber(target: number | null): number | null {
  const reduced = usePrefersReducedMotion();
  const [shown, setShown] = useState(target);
  const shownRef = useRef(target);

  useEffect(() => {
    const from = shownRef.current;
    if (target === null || from === null || reduced || from === target) {
      shownRef.current = target;
      const frame = requestAnimationFrame(() => setShown(target));
      return () => cancelAnimationFrame(frame);
    }
    const start = performance.now();
    let frame = 0;
    const step = (now: number) => {
      const progress = Math.min(1, (now - start) / ROLL_MS);
      const eased = 1 - (1 - progress) ** 3;
      const next = from + (target - from) * eased;
      shownRef.current = progress === 1 ? target : next;
      setShown(shownRef.current);
      if (progress < 1) frame = requestAnimationFrame(step);
    };
    frame = requestAnimationFrame(step);
    return () => cancelAnimationFrame(frame);
  }, [target, reduced]);

  return shown;
}

/**
 * One key figure: label, value with its unit, optionally the change over 24 hours.
 * The number rolls to a new value when it changes and stands still otherwise.
 */
export function Stat({
  label,
  value,
  unit = 'integer',
  format,
  change24h,
  note,
  noDataLabel,
  size = 'md',
  inline,
  className,
}: StatProps) {
  const fmt = useFormatters();
  const t = useSharedT();
  const target = value === null || value === undefined || Number.isNaN(value) ? null : value;
  const rolled = useRolledNumber(target);

  const formatValue = (input: number): ValueParts => {
    if (format) {
      const formatted = format(input);
      return typeof formatted === 'string' ? { value: formatted, unit: '' } : formatted;
    }
    if (unit === 'integer') return { value: fmt.integer(Math.round(input)), unit: '' };
    if (unit === 'compact') return { value: fmt.compact(input), unit: '' };
    return fmt.unit(input, unit);
  };

  const parts = target !== null ? formatValue(rolled ?? target) : null;
  const finalParts = target !== null ? formatValue(target) : null;
  const hasChange = change24h !== null && change24h !== undefined && target !== null;
  const changeText = hasChange ? fmt.change(change24h) : '';

  return (
    <div
      className={cx(styles.stat, styles[size], inline && styles.inline, className)}
      data-no-data={target === null || undefined}
    >
      <div className={styles.label}>{label}</div>
      <div className={styles.body}>
        {parts && finalParts ? (
          <div className={styles.value}>
            {/* The rolling digits are decoration. Assistive technology gets the final value. */}
            <span aria-hidden="true">{parts.value}</span>
            <span className="np-visually-hidden">{finalParts.value}</span>
            {parts.unit ? <span className={styles.unit}>{parts.unit}</span> : null}
          </div>
        ) : (
          <div className={styles.none}>
            <NoData hatch {...(noDataLabel ? { label: noDataLabel } : {})} />
          </div>
        )}
        {hasChange ? (
          <div className={styles.change} title={t('ui.stat.changeLabel', { value: changeText })}>
            <svg
              className={styles.arrow}
              viewBox="0 0 8 8"
              aria-hidden="true"
              focusable="false"
              data-direction={change24h > 0 ? 'up' : change24h < 0 ? 'down' : 'flat'}
            >
              {change24h === 0 ? (
                <rect x="1" y="3.25" width="6" height="1.5" fill="currentColor" />
              ) : (
                <path d="M4 1 7.5 7H0.5Z" fill="currentColor" />
              )}
            </svg>
            <span>{changeText}</span>
            <span className={styles.period}>{t('ui.stat.change24h')}</span>
          </div>
        ) : null}
        {note ? <div className={styles.note}>{note}</div> : null}
      </div>
    </div>
  );
}
