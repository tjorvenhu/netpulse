'use client';

import type { NodeStatus } from '@netpulse/api-client';
import { useFormatters } from '@netpulse/i18n/react';
import { NodeStatusMark } from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './regions.module.css';

const ORDER: NodeStatus[] = ['online', 'degraded', 'offline', 'maintenance', 'updating', 'pending', 'quarantined', 'revoked', 'retired'];

/** Node counts per status: the mark of the status, the count, and the word for screen readers and on hover. */
export function StatusCounts({ status }: { status: Record<string, number> }) {
  const t = useT();
  const fmt = useFormatters();
  const entries = ORDER.filter((key) => (status[key] ?? 0) > 0);
  return (
    <span className={styles.counts}>
      {entries.map((key) => {
        const word = t(`state.node.${key}`);
        return (
          <span key={key} className={styles.count} title={word}>
            <NodeStatusMark status={key} size="sm" label={word} />
            {fmt.integer(status[key] ?? 0)}
            <span className="np-visually-hidden">{word}</span>
          </span>
        );
      })}
    </span>
  );
}
