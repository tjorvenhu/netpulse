'use client';

import type { IncidentSummary, Problem, RoutingEventSummary } from '@netpulse/api-client';
import { renderText } from '@netpulse/i18n';
import { useFormatters } from '@netpulse/i18n/react';
import {
  AsnLabel,
  DemoTag,
  EmptyState,
  ErrorState,
  Link,
  Section,
  SeverityTag,
  Skeleton,
  Tag,
  TimeAgo,
} from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './EventLists.module.css';

interface ListStateProps {
  loading: boolean;
  problem: Problem | undefined;
  onRetry: () => void;
  demo: boolean | undefined;
}

function ListSkeleton() {
  return (
    <div className={styles.skeleton} aria-busy="true">
      {Array.from({ length: 3 }, (_, index) => (
        <div key={index}>
          <Skeleton variant="text" width="40%" />
          <Skeleton variant="text" />
          <Skeleton variant="text" width="70%" />
        </div>
      ))}
    </div>
  );
}

export interface IncidentListProps extends ListStateProps {
  /** undefined while loading or after an error. */
  incidents: IncidentSummary[] | undefined;
}

/** Open incidents, most severe first, as the API orders them. */
export function IncidentList({ incidents, loading, problem, onRetry, demo }: IncidentListProps) {
  const t = useT();
  const fmt = useFormatters();
  return (
    <Section
      title={t('overview.incidents.title')}
      count={incidents ? fmt.integer(incidents.length) : undefined}
      aside={
        <>
          {demo ? <DemoTag /> : null}
          <Link href="/incidents" variant="quiet">
            {t('overview.incidents.all')}
          </Link>
        </>
      }
    >
      {incidents === undefined ? (
        problem ? (
          <ErrorState problem={problem} onRetry={onRetry} compact />
        ) : loading ? (
          <ListSkeleton />
        ) : null
      ) : incidents.length === 0 ? (
        <EmptyState
          compact
          title={t('overview.incidents.emptyTitle')}
          description={t('overview.incidents.emptyText')}
        />
      ) : (
        <ul className={styles.list}>
          {incidents.map((incident) => (
            <li key={incident.id} className={styles.item}>
              <div className={styles.head}>
                <SeverityTag severity={incident.severity} />
                <span className={styles.status}>{t(`state.incident.${incident.status}`)}</span>
                <span className={styles.id}>{incident.public_id}</span>
              </div>
              <Link href={`/incidents/${incident.public_id}`} variant="quiet" className={styles.title}>
                {renderText(t, incident.title_text, incident.title)}
              </Link>
              <p className={styles.meta}>
                {incident.nodes_observing > 0 ? (
                  <span>
                    {t('overview.incidents.observing', {
                      affected: fmt.integer(incident.nodes_affected),
                      observing: fmt.integer(incident.nodes_observing),
                    })}
                  </span>
                ) : null}
                <span>{t('overview.incidents.networks', { count: incident.asns_affected })}</span>
                {incident.affected_countries.length > 0 ? (
                  <span className="np-mono">{incident.affected_countries.slice(0, 6).join(' ')}</span>
                ) : null}
                <TimeAgo at={incident.started_at} />
              </p>
            </li>
          ))}
        </ul>
      )}
    </Section>
  );
}

export interface RoutingListProps extends ListStateProps {
  events: RoutingEventSummary[] | undefined;
}

/** Recent notable routing events. A suspicion is marked as one. */
export function RoutingList({ events, loading, problem, onRetry, demo }: RoutingListProps) {
  const t = useT();
  return (
    <Section
      title={t('overview.routing.title')}
      aside={
        <>
          {demo ? <DemoTag /> : null}
          <Link href="/routing" variant="quiet">
            {t('overview.routing.all')}
          </Link>
        </>
      }
    >
      {events === undefined ? (
        problem ? (
          <ErrorState problem={problem} onRetry={onRetry} compact />
        ) : loading ? (
          <ListSkeleton />
        ) : null
      ) : events.length === 0 ? (
        <EmptyState
          compact
          title={t('overview.routing.emptyTitle')}
          description={t('overview.routing.emptyText')}
        />
      ) : (
        <ul className={styles.list}>
          {events.map((event, index) => (
            <li key={`${event.at}-${event.prefix ?? ''}-${index}`} className={styles.item}>
              <div className={styles.head}>
                <span className={styles.kind}>{t(`state.routing.${event.kind}`)}</span>
                {event.suspected ? (
                  <Tag tone="warn" size="sm">
                    {t('overview.routing.suspected')}
                  </Tag>
                ) : null}
                <TimeAgo at={event.at} className={styles.time} />
              </div>
              <p className={styles.route}>
                {event.prefix ? <span className="np-mono">{event.prefix}</span> : null}
                {event.origin_asn !== null ? (
                  <AsnLabel asn={event.origin_asn} name={event.origin_name} />
                ) : null}
              </p>
              <p className={styles.summary}>{renderText(t, event.summary_text, event.summary)}</p>
              <p className={styles.meta}>
                <span>{t('overview.routing.rpki', { state: t(`state.rpki.${event.rpki}`) })}</span>
                <span>{t('overview.routing.peers', { count: event.peers_seen })}</span>
              </p>
            </li>
          ))}
        </ul>
      )}
    </Section>
  );
}
