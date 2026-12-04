'use client';

import { useEffect, useState, type ReactNode } from 'react';

import type { Freshness } from '@netpulse/api-client';
import { useFormatters } from '@netpulse/i18n/react';

import { useT } from '@/i18n/client';

import styles from './GlobeSlot.module.css';

export interface GlobeSlotProps {
  /** meta.freshness of the overview, for the data age in the readout. */
  freshness: Freshness | undefined;
  /**
   * The globe itself. The slot is the frame: it gives the globe its box and keeps the readout
   * at the lower left. Without children it says that the 3D view is loading.
   *
   * Integration point for @netpulse/globe: render `<GlobeSlot><Globe ... /></GlobeSlot>` in
   * OverviewView. The child is absolutely positioned and fills the slot.
   */
  children?: ReactNode;
}

function useUtcClock(): Date | null {
  const [now, setNow] = useState<Date | null>(null);
  useEffect(() => {
    const tick = () => setNow(new Date());
    const first = setTimeout(tick, 0);
    const timer = setInterval(tick, 1000);
    return () => {
      clearTimeout(first);
      clearInterval(timer);
    };
  }, []);
  return now;
}

export function GlobeSlot({ freshness, children }: GlobeSlotProps) {
  const t = useT();
  const fmt = useFormatters();
  const now = useUtcClock();
  const lag = freshness?.lag_sec ?? null;

  return (
    <section className={styles.slot} aria-label={t('overview.globe.label')} data-slot="globe">
      {children ? (
        <div className={styles.canvas}>{children}</div>
      ) : (
        <div className={styles.placeholder}>
          <svg className={styles.outline} viewBox="0 0 200 200" aria-hidden="true" focusable="false">
            <circle cx="100" cy="100" r="98" />
            <ellipse cx="100" cy="100" rx="42" ry="98" />
            <path d="M2 100h196" />
          </svg>
          <p className={styles.message} role="status">
            {t('overview.globe.loading')}
          </p>
        </div>
      )}
      <dl className={styles.readout}>
        <div>
          <dt>{t('overview.globe.utc')}</dt>
          <dd>{now ? fmt.clock(now, { timeZone: 'UTC' }) : '--:--:--'}</dd>
        </div>
        <div>
          <dt>{t('overview.globe.dataAge')}</dt>
          <dd>{lag === null ? t('ui.noData') : fmt.duration(lag)}</dd>
        </div>
      </dl>
    </section>
  );
}
