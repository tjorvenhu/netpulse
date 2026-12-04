'use client';

import { RefreshCw } from 'lucide-react';
import { useMemo, useState } from 'react';

import type { CommunityStats, Envelope, ReservedHandle, Series } from '@netpulse/api-client';
import { useApiClient } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import { Banner, Button, DefinitionList, Panel, Section, Stat, Tag, TimeAgo, useToast, Value } from '@netpulse/ui';
import { Histogram, TimeSeriesChart } from '@netpulse/ui/charts';

import { useCan } from '@/components/shell/session';
import { useAction } from '@/components/work/useAction';
import { useT } from '@/i18n/client';

import styles from './community.module.css';
import { ReservedHandles } from './ReservedHandles';

export interface OverviewViewProps {
  initial: CommunityStats;
  demo?: boolean | undefined;
  handles: Envelope<ReservedHandle[]> | undefined;
}

/** Totals, growth, score distribution and the recompute of the community, with the reserved handles. */
export function OverviewView({ initial, demo, handles }: OverviewViewProps) {
  const t = useT();
  const fmt = useFormatters();
  const client = useApiClient();
  const act = useAction();
  const toast = useToast();
  const canWrite = useCan('community.write');
  const [stats, setStats] = useState(initial);
  const [running, setRunning] = useState(false);
  const { totals, recompute } = stats;

  const growth = useMemo<Series[]>(
    () => [
      {
        key: 'contributors',
        label: t('community.overview.growthContributors'),
        unit: 'count',
        points: stats.growth_per_week.map((week) => ({ t: `${week.week}T00:00:00Z`, v: week.contributors })),
      },
      {
        key: 'nodes',
        label: t('community.overview.growthNodes'),
        unit: 'count',
        points: stats.growth_per_week.map((week) => ({ t: `${week.week}T00:00:00Z`, v: week.nodes })),
      },
    ],
    [stats.growth_per_week, t],
  );

  const runNow = async () => {
    setRunning(true);
    const result = await act(() => client.admin.community.recompute(), {
      confirm: {
        title: t('community.overview.recomputeTitle'),
        description: t('community.overview.recomputeText'),
        confirmLabel: t('community.overview.recomputeNow'),
      },
      failure: t('community.overview.recomputeFailed'),
    });
    if (result.ok) {
      const started = result.envelope.data;
      toast.ok(t('community.overview.recomputeStarted'), t('community.overview.recomputeStartedDetail', { id: started.run_id }));
      setStats((current) => ({ ...current, recompute: started.status }));
      try {
        setStats((await client.admin.community.stats()).data);
      } catch {
        // The run went through; the totals stay as they were until the next load.
      }
    }
    setRunning(false);
  };

  const stat = (label: string, value: number) => <Stat label={label} value={value} size="sm" />;

  return (
    <div className="np-stack">
      <Section title={t('community.overview.totals')}>
        <div className={styles.stats}>
          {stat(t('community.overview.contributors'), totals.contributors)}
          {stat(t('community.overview.eligible'), totals.eligible)}
          {stat(t('community.overview.listed'), totals.listed)}
          {stat(t('community.overview.profiles'), totals.profiles)}
          {stat(t('community.overview.publicProfiles'), totals.public_profiles)}
          {stat(t('community.overview.hidden'), totals.hidden)}
          {stat(t('community.overview.flagged'), totals.flagged)}
          {stat(t('community.overview.communityNodes'), totals.community_nodes)}
          {stat(t('community.overview.nodesCounted'), totals.nodes_counted)}
          {stat(t('community.overview.awardsActive'), totals.awards_active)}
          {stat(t('community.overview.needsOpen'), totals.needs_open)}
          {stat(t('community.overview.pledgesOpen'), totals.pledges_open)}
        </div>
      </Section>

      <div className={styles.grid}>
        <Panel title={t('community.overview.growth')} demo={demo}>
          <p className={styles.note}>{t('community.overview.growthDescription')}</p>
          <TimeSeriesChart series={growth} aria-label={t('community.overview.growth')} height={220} demo={demo ?? false} />
        </Panel>
        <Panel title={t('community.overview.distribution')} demo={demo}>
          <p className={styles.note}>{t('community.overview.distributionDescription')}</p>
          <Histogram bins={stats.score_distribution} unit="count" aria-label={t('community.overview.distributionLabel')} />
        </Panel>
      </div>

      <Section
        title={t('community.overview.recompute')}
        description={t('community.overview.recomputeDescription')}
        aside={
          canWrite ? (
            <Button iconStart={<RefreshCw />} onPress={() => void runNow()} loading={running} isDisabled={recompute.running}>
              {t('community.overview.recomputeNow')}
            </Button>
          ) : undefined
        }
      >
        <div className="np-stack">
          {recompute.last_error ? (
            <Banner tone="crit" title={t('community.overview.lastError')}>
              {recompute.last_error}
            </Banner>
          ) : null}
          <Panel>
            <DefinitionList
              variant="columns"
              items={[
                {
                  id: 'state',
                  term: t('community.overview.state'),
                  value: (
                    <Tag tone={recompute.running ? 'info' : 'neutral'}>
                      {recompute.running ? t('community.overview.running') : t('community.overview.idle')}
                    </Tag>
                  ),
                },
                {
                  id: 'last',
                  term: t('community.overview.lastRun'),
                  value: <TimeAgo at={recompute.last_started_at} emptyLabel={t('community.overview.never')} />,
                  note: recompute.last_run_id ? (
                    <span className={styles.mono}>{recompute.last_run_id}</span>
                  ) : undefined,
                },
                {
                  id: 'duration',
                  term: t('community.overview.lastDuration'),
                  value: recompute.last_finished_at ? (
                    <Value value={recompute.last_duration_ms} unit="ms" />
                  ) : (
                    <Value value={null} />
                  ),
                },
                {
                  id: 'interval',
                  term: t('community.overview.interval'),
                  value: fmt.duration(recompute.interval_sec),
                },
                {
                  id: 'runs',
                  term: t('community.overview.runsCompleted'),
                  value: <Value value={recompute.runs_completed} unit="integer" />,
                  note:
                    recompute.runs_skipped_locked > 0
                      ? `${t('community.overview.runsSkipped')}: ${fmt.integer(recompute.runs_skipped_locked)}`
                      : undefined,
                },
                {
                  id: 'clickhouse',
                  term: t('community.overview.clickhouse'),
                  value: recompute.clickhouse ? t('community.overview.clickhouseOn') : t('community.overview.clickhouseOff'),
                },
              ]}
            />
          </Panel>
        </div>
      </Section>

      <ReservedHandles initial={handles} />
    </div>
  );
}
