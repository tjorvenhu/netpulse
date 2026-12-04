'use client';

import type { IncidentSummary } from '@netpulse/api-client';
import { renderText } from '@netpulse/i18n';
import { useFormatters } from '@netpulse/i18n/react';
import { EmptyState, Link, SeverityTag, TimeAgo } from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './data.module.css';

export interface IncidentRowsProps {
  incidents: readonly IncidentSummary[];
  emptyTitle: string;
  emptyText?: string;
}

/** Incidents as a short list: severity, status, title, how many nodes saw it, when it began. */
export function IncidentRows({ incidents, emptyTitle, emptyText }: IncidentRowsProps) {
  const t = useT();
  const fmt = useFormatters();
  if (incidents.length === 0) {
    return <EmptyState compact title={emptyTitle} description={emptyText} />;
  }
  return (
    <ul className={styles.rows}>
      {incidents.map((incident) => (
        <li key={incident.id} className={styles.row}>
          <div className={styles.rowHead}>
            <SeverityTag severity={incident.severity} />
            <span className={styles.quiet}>{t(`state.incident.${incident.status}`)}</span>
            <span className={`np-mono ${styles.quiet}`}>{incident.public_id}</span>
          </div>
          <Link href={`/incidents/${incident.public_id}`} variant="quiet" className={styles.rowTitle}>
            {renderText(t, incident.title_text, incident.title)}
          </Link>
          <p className={styles.rowMeta}>
            <span>
              {t('data.nodesAffected', {
                affected: fmt.integer(incident.nodes_affected),
                observing: fmt.integer(incident.nodes_observing),
              })}
            </span>
            <span>{t('data.networksCount', { count: incident.asns_affected })}</span>
            <span>
              {t('data.started')} <TimeAgo at={incident.started_at} />
            </span>
            {incident.resolved_at ? (
              <span>
                {t('data.resolved')} <TimeAgo at={incident.resolved_at} />
              </span>
            ) : null}
          </p>
        </li>
      ))}
    </ul>
  );
}
