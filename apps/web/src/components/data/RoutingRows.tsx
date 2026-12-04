'use client';

import type { RoutingEventSummary } from '@netpulse/api-client';
import { renderText } from '@netpulse/i18n';
import { AsnLabel, EmptyState, SeverityTag, Tag, TimeAgo } from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './data.module.css';

export interface RoutingRowsProps {
  events: readonly RoutingEventSummary[];
  emptyTitle: string;
  emptyText?: string;
}

/** Routing events as a short list. A suspicion carries the word "suspected", never a verdict. */
export function RoutingRows({ events, emptyTitle, emptyText }: RoutingRowsProps) {
  const t = useT();
  if (events.length === 0) return <EmptyState compact title={emptyTitle} description={emptyText} />;
  return (
    <ul className={styles.rows}>
      {events.map((event, index) => (
        <li key={`${event.at}-${event.kind}-${event.prefix ?? ''}-${index}`} className={styles.row}>
          <div className={styles.rowHead}>
            <span className={styles.rowTitle}>{t(`state.routing.${event.kind}`)}</span>
            {event.suspected ? (
              <Tag tone="warn" size="sm">
                {t('routing.suspected')}
              </Tag>
            ) : (
              <Tag size="sm">{t('routing.observed')}</Tag>
            )}
            <SeverityTag severity={event.severity} />
            <TimeAgo at={event.at} className={styles.quiet} />
          </div>
          <p className={styles.rowMeta}>
            {event.prefix ? <span className="np-mono">{event.prefix}</span> : null}
            {event.origin_asn !== null ? (
              <AsnLabel asn={event.origin_asn} name={event.origin_name} href={`/networks/${event.origin_asn}`} />
            ) : null}
            {event.previous_origin_asn !== null ? (
              <span>
                {t('routing.previousOrigin')}{' '}
                <AsnLabel asn={event.previous_origin_asn} href={`/networks/${event.previous_origin_asn}`} />
              </span>
            ) : null}
          </p>
          <p className={styles.prose}>{renderText(t, event.summary_text, event.summary)}</p>
          <p className={styles.rowMeta}>
            <span>{t('overview.routing.rpki', { state: t(`state.rpki.${event.rpki}`) })}</span>
            <span>{t('overview.routing.peers', { count: event.peers_seen })}</span>
          </p>
        </li>
      ))}
    </ul>
  );
}
