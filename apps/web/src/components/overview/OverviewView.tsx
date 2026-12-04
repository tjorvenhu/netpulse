'use client';

import type { Envelope, Overview, TargetStats, TimeseriesResponse } from '@netpulse/api-client';
import { useQuery, useStream } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import {
  Banner,
  CoverageLine,
  DemoTag,
  ErrorState,
  Freshness,
  Link,
  Section,
  SeverityTag,
  Skeleton,
  Stat,
  StatusMark,
} from '@netpulse/ui';

import { useT } from '@/i18n/client';

import { AvailabilityPanel } from './AvailabilityPanel';
import { GlobeSlot } from './GlobeSlot';
import { IncidentList, RoutingList } from './EventLists';
import styles from './Overview.module.css';
import { ResolverTable } from './ResolverTable';

export interface OverviewViewProps {
  /** What the server already fetched. undefined when that request failed. */
  overview: Envelope<Overview> | undefined;
  availability: Envelope<TimeseriesResponse> | undefined;
  resolvers: Envelope<TargetStats[]> | undefined;
}

const REFRESH_MS = 30_000;

/**
 * The overview as one field: state and key figures on the left, the globe in the middle, open
 * incidents and routing events on the right, availability and resolvers below. Columns are
 * separated by hairlines, not by boxes.
 */
export function OverviewView({ overview, availability, resolvers }: OverviewViewProps) {
  const t = useT();
  const query = useQuery('public/overview', (api, signal) => api.public.overview({ signal }), {
    fallbackData: overview,
    refreshInterval: REFRESH_MS,
  });
  const { data, meta, envelope, write, reload } = query;

  useStream('public', (event) => {
    if (event.event === 'stats' && envelope) {
      write({ ...envelope, data: { ...envelope.data, stats: event.data } });
    } else if (event.event === 'incident' || event.event === 'routing') {
      void reload();
    }
  });

  const demo = meta?.demo;
  const platformNotice =
    data && data.platform.state !== 'operational' ? (
      <Banner
        tone="warn"
        title={t('overview.platform.title')}
        actions={<Link href="/status">{t('overview.platform.link')}</Link>}
      >
        {data.platform.message ??
          t('overview.platform.text', { state: t(`state.observed.${data.platform.state}`) })}
      </Banner>
    ) : null;

  return (
    <div className={styles.page}>
      <h1 className="np-visually-hidden">{t('overview.title')}</h1>
      {platformNotice ? <div className={styles.notice}>{platformNotice}</div> : null}

      <div className={styles.field}>
        <div className={styles.state}>
          <Section title={t('overview.state.title')} aside={demo ? <DemoTag /> : undefined}>
            {data ? (
              <StateBlock overview={data} />
            ) : query.error ? (
              <ErrorState problem={query.error.problem} onRetry={() => void reload()} compact />
            ) : (
              <StateSkeleton />
            )}
            {data ? <Freshness freshness={meta?.freshness} className={styles.freshness} /> : null}
          </Section>
        </div>

        <div className={styles.globe}>
          <GlobeSlot freshness={meta?.freshness} />
        </div>

        <div className={styles.figures}>
          <Section title={t('overview.figures.title')} aside={demo ? <DemoTag /> : undefined}>
            {data ? (
              <>
                <Figures stats={data.stats} />
                <CoverageLine coverage={meta?.coverage} className={styles.coverage} />
              </>
            ) : query.error ? null : (
              <FiguresSkeleton />
            )}
          </Section>
        </div>

        <div className={styles.events}>
          <IncidentList
            incidents={data?.incidents}
            loading={query.isLoading}
            problem={data ? undefined : query.error?.problem}
            onRetry={() => void reload()}
            demo={demo}
          />
          <RoutingList
            events={data?.routing_events}
            loading={query.isLoading}
            problem={data ? undefined : query.error?.problem}
            onRetry={() => void reload()}
            demo={demo}
          />
        </div>
      </div>

      <div className={styles.below}>
        <AvailabilityPanel initial={availability} />
        <ResolverTable initial={resolvers} />
      </div>
    </div>
  );
}

function StateBlock({ overview }: { overview: Overview }) {
  const t = useT();
  const { observed } = overview;
  return (
    <div className={styles.stateBlock}>
      <p className={styles.stateLine}>
        <StatusMark state={observed.state} size="lg" />
        <span className={styles.stateWord}>{t(`state.observed.${observed.state}`)}</span>
      </p>
      {observed.state === 'insufficient_data' ? (
        <p className={styles.stateHint}>{t('overview.state.insufficient')}</p>
      ) : observed.state === 'unknown' ? (
        <p className={styles.stateHint}>{t('overview.state.unknown')}</p>
      ) : null}
      <p className={styles.basis}>{observed.basis}</p>
      <p className={styles.stateFacts}>
        <span>{t('overview.state.activeIncidents', { count: observed.active_incidents })}</span>
        {observed.highest_severity ? (
          <span className={styles.highest}>
            <span className={styles.highestLabel}>{t('overview.state.highest')}</span>
            <SeverityTag severity={observed.highest_severity} />
          </span>
        ) : null}
      </p>
    </div>
  );
}

function Figures({ stats }: { stats: Overview['stats'] }) {
  const t = useT();
  const fmt = useFormatters();
  return (
    <div className={styles.figureList}>
      <Stat
        inline
        label={t('overview.figures.nodesOnline')}
        value={stats.nodes_online}
        change24h={stats.change_24h.nodes_online}
        note={t('overview.figures.nodesOf', { total: fmt.integer(stats.nodes_total) })}
      />
      <Stat inline label={t('overview.figures.countries')} value={stats.countries_covered} />
      <Stat inline label={t('overview.figures.networks')} value={stats.networks_observed} />
      <Stat inline label={t('overview.figures.targets')} value={stats.targets_monitored} />
      <Stat
        inline
        label={t('overview.figures.rate')}
        value={stats.measurements_per_sec}
        unit="per_sec"
        change24h={stats.change_24h.measurements_per_sec}
      />
      <Stat
        inline
        label={t('overview.figures.today')}
        value={stats.measurements_today}
        unit="compact"
        note={t('overview.figures.todayNote')}
      />
      <Stat
        inline
        label={t('overview.figures.availability')}
        value={stats.observed_availability}
        unit="ratio"
        note={t('overview.figures.availabilityNote')}
      />
      <Stat inline label={t('overview.figures.ipv6')} value={stats.ipv6_node_share} unit="ratio" />
    </div>
  );
}

function StateSkeleton() {
  return (
    <div className={styles.stateBlock} aria-busy="true">
      <Skeleton variant="block" width={220} height={40} />
      <Skeleton variant="text" />
      <Skeleton variant="text" width="70%" />
    </div>
  );
}

function FiguresSkeleton() {
  return (
    <div className={styles.figureList} aria-busy="true">
      {Array.from({ length: 8 }, (_, index) => (
        <Skeleton key={index} variant="block" height={36} />
      ))}
    </div>
  );
}
