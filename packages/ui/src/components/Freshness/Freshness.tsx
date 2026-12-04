'use client';

import type { Freshness as FreshnessData } from '@netpulse/api-client/types';
import { useFormatters, useSharedT } from '@netpulse/i18n/react';

import { cx } from '../../utils/cx';
import { PulseMark } from '../Logo/PulseMark';
import styles from './Freshness.module.css';

export interface FreshnessProps {
  /** `meta.freshness` of the envelope. Missing counts as "no data". */
  freshness: FreshnessData | null | undefined;
  /** Hide the age and show only mark and word. */
  compact?: boolean;
  className?: string;
}

/**
 * How old the data is: live, delayed, stale or no data, with the age. Each state has its own
 * mark: the pulse for live, a clock-like half ring for delayed, a hollow ring for stale, the
 * hatch for no data.
 */
export function Freshness({ freshness, compact, className }: FreshnessProps) {
  const t = useSharedT();
  const fmt = useFormatters();
  const state = freshness?.state ?? 'no_data';
  const lag = freshness?.lag_sec ?? null;
  const newest = freshness?.newest_data_at ?? null;
  const title = newest
    ? t('ui.freshness.newest', { time: fmt.stamp(newest, { seconds: true }) })
    : t('ui.freshness.none');

  return (
    <span className={cx(styles.root, className)} data-state={state} title={title}>
      {state === 'live' ? (
        <PulseMark size={14} />
      ) : (
        <svg className={styles.mark} viewBox="0 0 12 12" aria-hidden="true" focusable="false">
          {state === 'delayed' ? (
            <>
              <circle cx="6" cy="6" r="4.25" fill="none" stroke="currentColor" strokeWidth="1.25" />
              <path d="M6 3.4V6l1.9 1.2" fill="none" stroke="currentColor" strokeWidth="1.25" strokeLinecap="round" />
            </>
          ) : state === 'stale' ? (
            <circle
              cx="6"
              cy="6"
              r="4.25"
              fill="none"
              stroke="currentColor"
              strokeWidth="1.25"
              strokeDasharray="2 2.45"
            />
          ) : (
            <g fill="none" stroke="currentColor" strokeLinecap="round">
              <circle cx="6" cy="6" r="4.4" strokeWidth="1" />
              <path d="M3.5 8.5 8.5 3.5M5.6 9.6 9.6 5.6M2.4 6.4 6.4 2.4" strokeWidth="0.9" />
            </g>
          )}
        </svg>
      )}
      <span className={styles.word}>{t.dynamic(`state.freshness.${state}`, undefined, state)}</span>
      {!compact && lag !== null && state !== 'no_data' ? (
        <span className={styles.age}>{fmt.duration(lag)}</span>
      ) : null}
    </span>
  );
}
