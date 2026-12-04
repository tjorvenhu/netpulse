'use client';

import { Plus } from 'lucide-react';
import { useMemo } from 'react';

import type {
  AchievementDefinition,
  AchievementProgress,
  ContributorDashboard,
  ContributorNode,
  CoverageNeed,
} from '@netpulse/api-client';
import { useMutation } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import {
  AsnLabel,
  AwardList,
  Banner,
  Button,
  CountryLabel,
  DataTable,
  DemoTag,
  Dialog,
  ErrorState,
  Link,
  NeedLevel,
  NodeStatusText,
  PageHeader,
  ScoreBreakdown,
  Section,
  Skeleton,
  Stat,
  Tag,
  TimeAgo,
  toast,
  useAchievementName,
  useConfirm,
  Value,
  type DataTableColumn,
} from '@netpulse/ui';

import { NeedPlace } from '@/components/community/NeedPlace';
import { useT } from '@/i18n/client';

import styles from './account.module.css';
import { ClaimForm } from './ClaimForm';
import { TrustLevelText } from './TrustLevel';
import { useFreshQuery } from './useFreshQuery';

export const DASHBOARD_KEY = 'me/contributor';

export interface DashboardViewProps {
  /** The catalog of distinctions. undefined when it could not be loaded. */
  definitions: AchievementDefinition[] | undefined;
}

/** The signed-in contributor: totals, nodes, score, distinctions, suggestions and pledges. */
export function DashboardView({ definitions }: DashboardViewProps) {
  const t = useT();
  const query = useFreshQuery(DASHBOARD_KEY, (api, signal) =>
    api.public.contributor.dashboard({ signal }),
  );
  const { data, meta, error, reload } = query;
  const demo = meta?.demo;

  const header = (
    <PageHeader
      title={t('account.title')}
      description={t('account.description')}
      demo={demo}
      actions={
        <>
          <Button href="/join" variant="secondary">
            {t('account.nodes.install')}
          </Button>
          <Dialog
            title={t('account.claim.title')}
            description={t('account.claim.description')}
            trigger={
              <Button variant="primary" iconStart={<Plus aria-hidden="true" />}>
                {t('account.claim.open')}
              </Button>
            }
          >
            {(close) => (
              <ClaimForm
                onClaimed={(node) => {
                  toast.ok(t('account.claim.done', { name: node.display_name || node.name }));
                  close();
                  void reload();
                }}
              />
            )}
          </Dialog>
        </>
      }
    />
  );

  if (!data) {
    return (
      <>
        {header}
        {error ? (
          <ErrorState problem={error.problem} onRetry={() => void reload()} />
        ) : (
          <Skeleton height={320} />
        )}
      </>
    );
  }

  return (
    <>
      {header}
      <Dashboard
        dashboard={data}
        definitions={definitions}
        demo={demo}
        onChange={() => void reload()}
      />
    </>
  );
}

function Dashboard({
  dashboard,
  definitions,
  demo,
  onChange,
}: {
  dashboard: ContributorDashboard;
  definitions: AchievementDefinition[] | undefined;
  demo: boolean | undefined;
  onChange: () => void;
}) {
  const t = useT();
  const fmt = useFormatters();
  const { totals, score, rank, profile } = dashboard;
  const tag = demo ? <DemoTag /> : undefined;

  const columns = useMemo<DataTableColumn<ContributorNode>[]>(
    () => [
      {
        id: 'name',
        header: t('account.nodes.name'),
        accessor: (row) => row.display_name || row.name,
        cell: (row) => (
          <span className={styles.nodeName}>
            <span>{row.display_name || row.name}</span>
            <span className={styles.flags}>
              {row.display_name ? <span className={styles.mono}>{row.name}</span> : null}
              {row.paused ? <Tag size="sm">{t('account.nodes.paused')}</Tag> : null}
              {row.public_visibility === 'hidden' ? (
                <Tag size="sm">{t('account.nodes.hidden')}</Tag>
              ) : null}
            </span>
          </span>
        ),
        sortable: true,
        width: 240,
        hideable: false,
      },
      {
        id: 'status',
        header: t('account.nodes.status'),
        accessor: (row) => row.status,
        cell: (row) => <NodeStatusText status={row.status} />,
        sortable: true,
        width: 140,
      },
      {
        id: 'trust',
        header: t('account.nodes.trust'),
        accessor: (row) => row.trust_score,
        cell: (row) => <TrustLevelText level={row.trust_level} />,
        sortable: true,
        width: 120,
      },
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
        id: 'quality',
        header: t('account.nodes.quality'),
        accessor: (row) => row.stats.success_rate_30d,
        cell: (row) => <Value value={row.stats.success_rate_30d} unit="ratio" />,
        align: 'end',
        sortable: true,
        width: 150,
      },
      {
        id: 'measurements',
        header: t('account.nodes.measurements'),
        accessor: (row) => row.stats.measurements_24h,
        cell: (row) => <Value value={row.stats.measurements_24h} unit="integer" />,
        align: 'end',
        sortable: true,
        width: 150,
      },
      {
        id: 'location',
        header: t('account.nodes.location'),
        cell: (row) => (
          <span>
            {row.city ? `${row.city}, ` : ''}
            <CountryLabel code={row.country} showName={false} />
          </span>
        ),
        width: 180,
      },
      {
        id: 'network',
        header: t('account.nodes.network'),
        cell: (row) => <AsnLabel asn={row.asn} name={row.as_name} />,
        width: 240,
      },
      {
        id: 'version',
        header: t('account.nodes.version'),
        accessor: (row) => row.agent_version,
        mono: true,
        width: 100,
      },
      {
        id: 'last',
        header: t('account.nodes.lastSeen'),
        cell: (row) => <TimeAgo at={row.last_heartbeat_at} />,
        width: 140,
      },
      {
        id: 'counted',
        header: t('account.nodes.counted'),
        accessor: (row) => (row.contribution.counted ? 1 : 0),
        cell: (row) => (
          <span title={row.contribution.not_counted_reason ?? undefined}>
            {row.contribution.counted
              ? t('account.nodes.countedYes')
              : t('account.nodes.countedNo')}
          </span>
        ),
        sortable: true,
        width: 90,
      },
    ],
    [t],
  );

  return (
    <>
      {profile === null ? (
        <Banner
          tone="neutral"
          actions={
            <Button href="/account/profile" variant="secondary" size="sm">
              {t('account.createProfile')}
            </Button>
          }
        >
          {t('account.noProfile')}
        </Banner>
      ) : (
        <p className={styles.identity}>
          <span className="np-mono">@{profile.handle}</span>
          <span>
            {profile.is_public && !profile.hidden_by_admin
              ? t('account.profilePublic')
              : t('account.profilePrivate')}
          </span>
          {profile.is_public && !profile.hidden_by_admin ? (
            <Link href={`/community/contributors/${encodeURIComponent(profile.handle)}`}>
              {t('account.viewProfile')}
            </Link>
          ) : null}
          <Link href="/account/profile">{t('account.editProfile')}</Link>
        </p>
      )}

      <Section title={t('account.totals.title')} aside={tag}>
        <div className={styles.columns}>
          <div className="np-stack">
            <Stat
              label={t('account.totals.nodes')}
              value={totals.nodes_online}
              note={t('account.totals.nodesOf', { total: fmt.integer(totals.nodes_total) })}
              inline
            />
            <Stat label={t('account.totals.pending')} value={totals.nodes_pending} inline />
            <Stat label={t('account.totals.countries')} value={totals.countries} inline />
            <Stat label={t('account.totals.networks')} value={totals.asns} inline />
          </div>
          <div className="np-stack">
            <Stat
              label={t('account.totals.uptime30d')}
              value={totals.uptime_30d}
              unit="ratio"
              inline
            />
            <Stat
              label={t('account.totals.success30d')}
              value={totals.success_rate_30d}
              unit="ratio"
              inline
            />
            <Stat
              label={t('account.totals.measurements30d')}
              value={totals.measurements_30d}
              unit="compact"
              inline
            />
            <Stat
              label={t('account.totals.traffic30d')}
              value={totals.traffic_bytes_30d}
              unit="bytes"
              inline
            />
            <Stat
              label={t('account.totals.share30d')}
              value={totals.network_share_30d}
              unit="ratio"
              inline
            />
          </div>
        </div>
      </Section>

      <Section
        title={t('account.nodes.title')}
        count={fmt.integer(dashboard.nodes.length)}
        aside={tag}
      >
        <DataTable
          aria-label={t('account.nodes.tableLabel')}
          columns={columns}
          rows={dashboard.nodes}
          getRowId={(row) => row.id}
          rowHref={(row) => `/account/nodes/${encodeURIComponent(row.id)}`}
          storageKey="web.account.nodes.v2"
          emptyTitle={t('account.nodes.emptyTitle')}
          emptyDescription={t('account.nodes.emptyText')}
          emptyAction={
            <Button href="/join" variant="secondary">
              {t('account.nodes.install')}
            </Button>
          }
        />
      </Section>

      <div className={styles.columns}>
        <Section
          title={t('account.score.title')}
          aside={tag}
          description={
            <>
              {rank?.overall
                ? t('account.score.rank', {
                    rank: fmt.integer(rank.overall),
                    of: fmt.integer(rank.of),
                  })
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
          <div className="np-stack">
            <ScoreBreakdown
              components={score.components}
              score={score.score}
              eligible={score.eligible}
              notEligibleReason={score.not_eligible_reason}
            />
            <p className={styles.quiet}>{t('account.score.how')}</p>
          </div>
        </Section>

        <div className="np-stack">
          <Section
            title={t('account.distinctions')}
            aside={
              <>
                {tag}
                <Link href="/community/achievements" variant="quiet">
                  {t('account.allDistinctions')}
                </Link>
              </>
            }
          >
            <AwardList awards={dashboard.achievements} definitions={definitions} size="md" />
          </Section>
          <Section title={t('account.progress.title')} aside={tag}>
            <ProgressList progress={dashboard.progress} definitions={definitions} />
          </Section>
          <Section title={t('account.impact.title')} aside={tag}>
            <Impact impact={dashboard.impact} />
          </Section>
        </div>
      </div>

      <div className={styles.columns}>
        <Section title={t('account.suggestions.title')} aside={tag}>
          <Suggestions needs={dashboard.suggestions} onChange={onChange} />
        </Section>
        <Section title={t('account.pledges.title')} aside={tag}>
          <Pledges pledges={dashboard.pledges} onChange={onChange} />
        </Section>
      </div>
    </>
  );
}

const ROMAN = ['', 'I', 'II', 'III'];

function ProgressList({
  progress,
  definitions,
}: {
  progress: AchievementProgress[];
  definitions: AchievementDefinition[] | undefined;
}) {
  const t = useT();
  const fmt = useFormatters();
  const achievementName = useAchievementName();
  if (progress.length === 0) return <p className={styles.quiet}>{t('account.progress.empty')}</p>;
  return (
    <ul className={styles.list}>
      {progress.map((entry) => {
        const definition = definitions?.find((item) => item.key === entry.key);
        const share = entry.target > 0 ? Math.max(0, Math.min(1, entry.current / entry.target)) : 0;
        return (
          <li key={entry.key}>
            <div className={styles.listMain}>
              <span>
                {t('account.progress.item', {
                  name: achievementName(entry.key, definition?.name),
                  grade: ROMAN[entry.next_grade] ?? String(entry.next_grade),
                })}
              </span>
              <div className={styles.meter} aria-hidden="true">
                <div className={styles.meterFill} style={{ width: `${share * 100}%` }} />
              </div>
            </div>
            <span className={styles.progressValue}>
              {t('account.progress.value', {
                current: fmt.number(entry.current, { maximumFractionDigits: 2 }),
                target: fmt.number(entry.target, { maximumFractionDigits: 2 }),
                unit: t(`contrib.progressUnit.${entry.unit}`),
              })}
            </span>
          </li>
        );
      })}
    </ul>
  );
}

function Impact({ impact }: { impact: ContributorDashboard['impact'] }) {
  const t = useT();
  const empty =
    impact.only_node_in_countries.length === 0 &&
    impact.only_node_in_asns.length === 0 &&
    impact.needs_closed.length === 0;
  if (empty) return <p className={styles.quiet}>{t('account.impact.none')}</p>;
  return (
    <ul className={styles.list}>
      {impact.only_node_in_countries.length > 0 ? (
        <li>
          <span>{t('account.impact.onlyCountries')}</span>
          <span className={styles.flags}>
            {impact.only_node_in_countries.map((code) => (
              <CountryLabel key={code} code={code} />
            ))}
          </span>
        </li>
      ) : null}
      {impact.only_node_in_asns.length > 0 ? (
        <li>
          <span>{t('account.impact.onlyNetworks')}</span>
          <span className={styles.flags}>
            {impact.only_node_in_asns.map((network) => (
              <AsnLabel key={network.asn} asn={network.asn} name={network.name} />
            ))}
          </span>
        </li>
      ) : null}
      {impact.needs_closed.length > 0 ? (
        <li>
          <span>{t('account.impact.closed', { count: impact.needs_closed.length })}</span>
          <span />
        </li>
      ) : null}
    </ul>
  );
}

function Suggestions({ needs, onChange }: { needs: CoverageNeed[]; onChange: () => void }) {
  const t = useT();
  const pledge = useMutation((api, id: string) => api.public.contributor.pledges.create(id));
  if (needs.length === 0)
    return <p className={styles.quiet}>{t('account.suggestions.emptyText')}</p>;

  const onPledge = async (need: CoverageNeed) => {
    const result = await pledge.run(need.id);
    if (result) {
      toast.ok(t('account.suggestions.pledgeDone'));
      onChange();
    } else {
      toast.error(t('ui.error.generic'));
    }
  };

  return (
    <ul className={styles.list}>
      {needs.map((need) => (
        <li key={need.id}>
          <div className={styles.listMain}>
            <NeedPlace need={need} />
            <span className={styles.listDetail}>
              <NeedLevel level={need.level} /> {t(`state.needReason.${need.reason_code}`)}
            </span>
          </div>
          {need.pledged_by_me ? (
            <Tag size="sm">{t('account.suggestions.pledged')}</Tag>
          ) : (
            <Button
              size="sm"
              variant="secondary"
              onPress={() => void onPledge(need)}
              isDisabled={pledge.isPending}
            >
              {t('account.suggestions.pledge')}
            </Button>
          )}
        </li>
      ))}
    </ul>
  );
}

function Pledges({
  pledges,
  onChange,
}: {
  pledges: ContributorDashboard['pledges'];
  onChange: () => void;
}) {
  const t = useT();
  const fmt = useFormatters();
  const confirm = useConfirm();
  const withdraw = useMutation((api, id: string) => api.public.contributor.pledges.withdraw(id));
  if (pledges.length === 0) return <p className={styles.quiet}>{t('account.pledges.empty')}</p>;

  const onWithdraw = async (need: CoverageNeed) => {
    const confirmed = await confirm({
      title: t('account.suggestions.withdrawConfirm'),
      description: t('account.suggestions.withdrawText'),
      confirmLabel: t('account.suggestions.withdraw'),
    });
    if (!confirmed) return;
    const result = await withdraw.run(need.id);
    if (result) {
      toast.ok(t('account.suggestions.withdrawDone'));
      onChange();
    } else {
      toast.error(t('ui.error.generic'));
    }
  };

  return (
    <ul className={styles.list}>
      {pledges.map((entry) => (
        <li key={entry.need.id}>
          <div className={styles.listMain}>
            <NeedPlace need={entry.need} />
            <span className={styles.listDetail}>
              {t(`account.pledges.status.${entry.status}`)},{' '}
              {t('account.pledges.since', { date: fmt.date(entry.created_at) })}
            </span>
          </div>
          {entry.status === 'open' ? (
            <Button
              size="sm"
              variant="ghost"
              onPress={() => void onWithdraw(entry.need)}
              isDisabled={withdraw.isPending}
            >
              {t('account.suggestions.withdraw')}
            </Button>
          ) : (
            <span />
          )}
        </li>
      ))}
    </ul>
  );
}
