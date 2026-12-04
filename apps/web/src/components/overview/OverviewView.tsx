'use client';

import { useCallback, useMemo, useState } from 'react';

import type {
  CountryState,
  Envelope,
  GlobeData,
  Overview,
  StreamState,
  TargetStats,
  TimeseriesResponse,
} from '@netpulse/api-client';
import { useQuery, useStream } from '@netpulse/api-client/react';
import type { CellActivity } from '@netpulse/globe';
import { useFormatters } from '@netpulse/i18n/react';
import {
  Banner,
  Button,
  CoverageLine,
  EmptyState,
  DemoTag,
  ErrorState,
  Freshness,
  Link,
  Section,
  SeverityTag,
  Skeleton,
  Stat,
  StatusMark,
  StatusText,
  PulseMark,
} from '@netpulse/ui';

import { useT } from '@/i18n/client';

import { AvailabilityPanel } from './AvailabilityPanel';
import { GlobeSlot } from './GlobeSlot';
import { OverviewGlobe, type GlobeWindow } from './OverviewGlobe';
import { IncidentList, RoutingList } from './EventLists';
import styles from './Overview.module.css';
import { ResolverTable } from './ResolverTable';

export interface OverviewViewProps {
  /** What the server already fetched. undefined when that request failed. */
  overview: Envelope<Overview> | undefined;
  availability: Envelope<TimeseriesResponse> | undefined;
  resolvers: Envelope<TargetStats[]> | undefined;
  globe: Envelope<GlobeData> | undefined;
}

const REFRESH_MS = 30_000;
const WINDOW_MS: Record<Exclude<GlobeWindow, 'live'>, number> = { '1h': 3_600_000, '6h': 21_600_000, '24h': 86_400_000 };
/** The server keeps a fleet snapshot every five minutes. Replay times are aligned to them. */
const SNAPSHOT_MS = 300_000;
const WATCH_LIMIT = 8;

/**
 * The overview as one field: state and key figures on the left, the globe in the middle, open
 * incidents and routing events on the right, availability and resolvers below. Columns are
 * separated by hairlines, not by boxes.
 */
export function OverviewView({ overview, availability, resolvers, globe }: OverviewViewProps) {
  const t = useT();
  const query = useQuery('public/overview', (api, signal) => api.public.overview({ signal }), {
    fallbackData: overview,
    refreshInterval: REFRESH_MS,
  });
  const { data, meta, envelope, write, reload } = query;

  const [window, setWindow] = useState<GlobeWindow>('live');
  const [replayAt, setReplayAt] = useState<string | null>(null);
  const [activity, setActivity] = useState<readonly CellActivity[]>(NO_ACTIVITY);
  const [selectedCountry, setSelectedCountry] = useState<string | null>(null);

  const live = useQuery('public/globe', (api, signal) => api.public.globe(undefined, { signal }), {
    fallbackData: globe,
    refreshInterval: REFRESH_MS,
  });
  const replay = useQuery(
    replayAt ? `public/replay?at=${replayAt}` : null,
    (api, signal) => api.public.replay(replayAt ?? '', { signal }),
  );

  const changeWindow = useCallback((next: GlobeWindow) => {
    setWindow(next);
    setReplayAt(
      next === 'live'
        ? null
        : new Date(Math.floor((Date.now() - WINDOW_MS[next]) / SNAPSHOT_MS) * SNAPSHOT_MS).toISOString(),
    );
  }, []);

  const streamState = useStream('public', (event) => {
    if (event.event === 'stats' && envelope) {
      write({ ...envelope, data: { ...envelope.data, stats: event.data } });
    } else if (event.event === 'cell_activity') {
      setActivity(event.data);
    } else if (event.event === 'incident' || event.event === 'routing') {
      void reload();
      void live.reload();
    }
  });

  const globeData = window === 'live' ? live.data : replay.data?.globe;
  const globeLoading = window === 'live' ? live.isLoading : replay.isLoading;
  const dataTime = window === 'live' ? live.meta?.freshness?.newest_data_at : replay.data?.snapshot_at;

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
          <Section
            title={t('overview.state.title')}
            aside={
              <>
                {demo ? <DemoTag /> : null}
                <LiveMark state={streamState} />
              </>
            }
          >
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
          <GlobeSlot freshness={meta?.freshness}>
            <OverviewGlobe
              data={globeData}
              dataTime={dataTime}
              replayAt={window === 'live' ? null : replayAt}
              window={window}
              onWindowChange={changeWindow}
              activity={activity}
              selectedCountry={selectedCountry}
              onSelectCountry={setSelectedCountry}
              demo={live.meta?.demo ?? meta?.demo}
              loading={globeLoading}
            />
          </GlobeSlot>
          {window !== 'live' && replay.error ? (
            <div className={styles.globeError}>
              <ErrorState problem={replay.error.problem} onRetry={() => void replay.reload()} compact />
            </div>
          ) : null}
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
          <WatchList
            countries={live.data?.countries}
            selected={selectedCountry}
            onSelect={setSelectedCountry}
            demo={live.meta?.demo}
          />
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

const NO_ACTIVITY: readonly CellActivity[] = [];

/** Live indicator of the stream: the pulse mark and a word, never color alone. */
function LiveMark({ state }: { state: StreamState }) {
  const t = useT();
  const open = state === 'open';
  return (
    <span className={styles.live} data-state={state}>
      <PulseMark size={14} quiet={!open} />
      <span>{t(`overview.live.${state}`)}</span>
    </span>
  );
}

const STATE_RANK: Record<CountryState['state'], number> = {
  outage: 4,
  degraded: 3,
  insufficient_data: 1,
  unknown: 0,
  operational: 0,
};

/**
 * Countries with an open incident or a degraded state, worst first. A button highlights the
 * country on the globe, the name links to its page.
 */
function WatchList({
  countries,
  selected,
  onSelect,
  demo,
}: {
  countries: CountryState[] | undefined;
  selected: string | null;
  onSelect: (code: string | null) => void;
  demo: boolean | undefined;
}) {
  const t = useT();
  const fmt = useFormatters();
  const watched = useMemo(
    () =>
      (countries ?? [])
        .filter((country) => country.incidents > 0 || country.state === 'degraded' || country.state === 'outage')
        .sort((a, b) => STATE_RANK[b.state] - STATE_RANK[a.state] || b.incidents - a.incidents || a.code.localeCompare(b.code))
        .slice(0, WATCH_LIMIT),
    [countries],
  );
  if (countries === undefined) return null;
  return (
    <Section
      title={t('overview.watch.title')}
      count={watched.length}
      aside={
        <>
          {demo ? <DemoTag /> : null}
          <Link href="/countries" variant="quiet">
            {t('overview.watch.all')}
          </Link>
        </>
      }
    >
      {watched.length === 0 ? (
        <EmptyState compact title={t('overview.watch.emptyTitle')} description={t('overview.watch.emptyText')} />
      ) : (
        <ul className={styles.watch}>
          {watched.map((country) => (
            <li key={country.code} className={styles.watchItem}>
              <Link href={`/countries/${country.code}`} variant="quiet" className={styles.watchName}>
                <span className="np-mono">{country.code}</span> {fmt.countryName(country.code)}
              </Link>
              <StatusText state={country.state} size="sm" quiet />
              <span className={styles.watchMeta}>{t('overview.watch.incidents', { count: country.incidents })}</span>
              <Button
                size="sm"
                variant="ghost"
                aria-pressed={selected === country.code}
                onPress={() => onSelect(selected === country.code ? null : country.code)}
              >
                {selected === country.code ? t('overview.watch.shown') : t('overview.watch.show')}
              </Button>
            </li>
          ))}
        </ul>
      )}
    </Section>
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
