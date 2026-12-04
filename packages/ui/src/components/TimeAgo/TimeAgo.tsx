'use client';

import { useFormatters } from '@netpulse/i18n/react';
import { useSyncExternalStore } from 'react';

import { cx } from '../../utils/cx';
import { NoData } from '../Value/NoData';
import styles from './TimeAgo.module.css';

// One shared clock for all TimeAgo instances: a table with 5,000 rows must not start 5,000 timers.
const TICK_MS = 15_000;
const listeners = new Set<() => void>();
let timer: ReturnType<typeof setInterval> | undefined;
let now = Date.now();

function subscribe(listener: () => void): () => void {
  listeners.add(listener);
  if (timer === undefined) {
    now = Date.now();
    timer = setInterval(() => {
      now = Date.now();
      for (const notify of listeners) notify();
    }, TICK_MS);
  }
  return () => {
    listeners.delete(listener);
    if (listeners.size === 0 && timer !== undefined) {
      clearInterval(timer);
      timer = undefined;
    }
  };
}

export interface TimeAgoProps {
  /** RFC 3339 timestamp. null renders "no data". */
  at: string | null | undefined;
  /** Show the absolute time in the local zone instead of UTC on hover. Default UTC. */
  timeZone?: 'UTC' | 'local';
  /** Replaces "no data", e.g. "never". */
  emptyLabel?: string;
  className?: string;
}

/**
 * A relative time ("3 minutes ago") that keeps itself current. The absolute time is in the
 * title and readable by assistive technology. The element is a real `time` with `datetime`.
 */
export function TimeAgo({ at, timeZone = 'UTC', emptyLabel, className }: TimeAgoProps) {
  const fmt = useFormatters();
  const current = useSyncExternalStore(
    subscribe,
    () => now,
    () => null,
  );
  if (!at) return <NoData className={className} {...(emptyLabel ? { label: emptyLabel } : {})} />;

  const absolute = fmt.stamp(at, { timeZone, seconds: true });
  // The shared clock is up to one tick old. A time that arrived since the last tick is not in
  // the future: measure it against itself instead of showing "in 5 seconds".
  const stamp = Date.parse(at);
  const reference =
    current !== null && stamp > current && stamp - current <= TICK_MS + 1000 ? stamp : current;
  return (
    <time className={cx(styles.time, className)} dateTime={at} title={absolute} suppressHydrationWarning>
      {/* On the server there is no "now" that the browser would agree with: show the absolute time. */}
      {reference === null ? fmt.stamp(at, { timeZone }) : fmt.relative(at, reference)}
      <span className="np-visually-hidden">, {absolute}</span>
    </time>
  );
}
