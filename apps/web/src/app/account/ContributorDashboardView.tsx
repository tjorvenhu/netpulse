'use client';

import { useMemo } from 'react';

import type { AchievementDefinition, ContributorDashboard, ContributorNode } from '@netpulse/api-client';
import { useFormatters } from '@netpulse/i18n/react';
import {
  AsnLabel,
  AwardList,
  Banner,
  Button,
  CountryLabel,
  DataTable,
  DemoTag,
  Link,
  NodeStatusText,
  ScoreBreakdown,
  Section,
  Stat,
  TimeAgo,
  Value,
  type DataTableColumn,
} from '@netpulse/ui';

import { NeedList } from '@/components/community/CommunityView';
import styles from '@/components/community/community.module.css';
import { useT } from '@/i18n/client';

export interface ContributorDashboardViewProps {
  dashboard: ContributorDashboard;
  definitions: AchievementDefinition[] | undefined;
  demo: boolean | undefined;
}

/** The signed-in contributor: totals, score with its parts, own nodes, distinctions, suggestions. */
export function ContributorDashboardView({ dashboard, definitions, demo }: ContributorDashboardViewProps) {
  const t = useT();
  const fmt = useFormatters();
  const { totals, score, rank, profile } = dashboard;
  const tag = demo ? <DemoTag /> : undefined;

  const columns = useMemo<DataTableColumn<ContributorNode>[]>(
    () => [
      { id: 'name', header: t('account.nodes.name'), accessor: (row) => row.display_name || row.name, sortable: true, width: 220, hideable: false },
      { id: 'status', header: t('account.nodes.status'), accessor: (row) => row.status, cell: (row) => <NodeStatusText status={row.status} />, sortable: true, width: 150 },
      {
        id: 'location',
        header: t('account.nodes.location'),
        cell: (row) => (
          <span>
            {row.city ? `${row.city}, ` : ''}
            <CountryLabel code={row.country} showName={false} />
          </span>
        ),
        width: 200,
      },
      { id: 'network', header: t('account.nodes.network'), cell: (row) => <AsnLabel asn={row.asn} name={row.as_name} />, width: 260 },
      { id: 'version', header: t('account.nodes.version'), accessor: (row) => row.agent_version, mono: true, width: 110 },
      {
        id: 'uptime',
        header: t('account.nodes.uptime'),
        accessor: (row) => row.stats.uptime_30d,
        cell: (row) => <Value value={row.stats.uptime_30d} unit="ratio" />,
        align: 'end',
        sortable: true,
        width: 130,
      },
      {
        id: 'measurements',
        header: t('account.nodes.measurements'),
        accessor: (row) => row.stats.measurements_24h,
        cell: (row) => <Value value={row.stats.measurements_24h} unit="integer" />,
        align: 'end',
        sortable: true,
        width: 160,
      },
      { id: 'last', header: t('account.nodes.lastSeen'), cell: (row) => <TimeAgo at={row.last_heartbeat_at} />, width: 150 },
      {
        id: 'counted',
        header: t('account.nodes.counted'),
        cell: (row) => (
          <span title={row.contribution.not_counted_reason ?? undefined}>
            {row.contribution.counted ? t('account.nodes.countedYes') : t('account.nodes.countedNo')}
          </span>
        ),
        width: 90,
      },
    ],
    [t],
  );

  return (
    <>
      {profile === null ? (
        <Banner tone="neutral">{t('account.noProfile')}</Banner>
      ) : (
        <p className={styles.profileHead}>
          <span className="np-mono">@{profile.handle}</span>
          <span>{profile.is_public ? t('account.profilePublic') : t('account.profilePrivate')}</span>
          {profile.is_public ? (
            <Link href={`/community/contributors/${profile.handle}`}>{t('account.viewProfile')}</Link>
          ) : null}
        </p>
      )}

      <Section title={t('account.totals.title')} aside={tag}>
        <div className={styles.totals}>
          <Stat
            label={t('account.totals.nodes')}
            value={totals.nodes_online}
            note={t('account.totals.nodesOf', { total: fmt.integer(totals.nodes_total) })}
          />
          <Stat label={t('account.totals.countries')} value={totals.countries} />
          <Stat label={t('account.totals.networks')} value={totals.asns} />
          <Stat label={t('account.totals.measurements30d')} value={totals.measurements_30d} unit="compact" />
          <Stat label={t('account.totals.success30d')} value={totals.success_rate_30d} unit="ratio" />
          <Stat label={t('account.totals.uptime30d')} value={totals.uptime_30d} unit="ratio" />
          <Stat label={t('account.totals.traffic30d')} value={totals.traffic_bytes_30d} unit="bytes" />
          <Stat label={t('account.totals.share30d')} value={totals.network_share_30d} unit="ratio" />
        </div>
      </Section>

      <div className={styles.columns}>
        <Section
          title={t('account.score.title')}
          aside={tag}
          description={
            <>
              {rank?.overall
                ? t('account.score.rank', { rank: fmt.integer(rank.overall), of: fmt.integer(rank.of) })
                : t('account.score.unranked')}
              {'. '}
              {t('account.score.perspectives', { count: score.perspectives })}
              {'. '}
              {t('account.score.counted', {
                counted: fmt.integer(score.nodes_counted),
                total: fmt.integer(score.nodes_total),
              })}
              {'.'}
            </>
          }
        >
          <ScoreBreakdown
            components={score.components}
            score={score.score}
            eligible={score.eligible}
            notEligibleReason={score.not_eligible_reason}
          />
        </Section>

        <div className="np-stack">
          <Section title={t('account.distinctions')} aside={tag}>
            <AwardList awards={dashboard.achievements} definitions={definitions} size="md" />
          </Section>
          <Section title={t('account.suggestions.title')} aside={tag}>
            {dashboard.suggestions.length > 0 ? (
              <NeedList needs={dashboard.suggestions} />
            ) : (
              <p className={styles.quiet}>{t('account.suggestions.emptyText')}</p>
            )}
          </Section>
        </div>
      </div>

      <Section title={t('account.nodes.title')} count={fmt.integer(dashboard.nodes.length)} aside={tag}>
        <DataTable
          aria-label={t('account.nodes.tableLabel')}
          columns={columns}
          rows={dashboard.nodes}
          getRowId={(row) => row.id}
          storageKey="web.account.nodes"
          emptyTitle={t('account.nodes.emptyTitle')}
          emptyDescription={t('account.nodes.emptyText')}
          emptyAction={
            <Button href="/join" variant="secondary">
              {t('account.nodes.install')}
            </Button>
          }
        />
      </Section>
    </>
  );
}
