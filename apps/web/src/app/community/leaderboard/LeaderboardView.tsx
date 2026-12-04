'use client';

import { useMemo, useState } from 'react';

import type {
  AchievementDefinition,
  Envelope,
  Leaderboard,
  LeaderboardBoard,
  LeaderboardEntry,
  LeaderboardPeriod,
  Problem,
} from '@netpulse/api-client';
import { useQuery } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import {
  AwardList,
  DataTable,
  EmptyState,
  ErrorState,
  Link,
  SegmentedControl,
  TimeAgo,
  Value,
  type DataTableColumn,
} from '@netpulse/ui';

import styles from '@/components/community/community.module.css';
import { useT } from '@/i18n/client';

const BOARDS: LeaderboardBoard[] = ['overall', 'reliability', 'coverage', 'newcomers'];
const PERIODS: LeaderboardPeriod[] = ['all', '30d'];

export interface LeaderboardViewProps {
  initial: Envelope<Leaderboard> | undefined;
  initialProblem: Problem | undefined;
  definitions: AchievementDefinition[] | undefined;
}

export function LeaderboardView({ initial, initialProblem, definitions }: LeaderboardViewProps) {
  const t = useT();
  const fmt = useFormatters();
  const [board, setBoard] = useState<LeaderboardBoard>('overall');
  const [period, setPeriod] = useState<LeaderboardPeriod>('all');
  const isInitial = board === 'overall' && period === 'all';

  const { data, meta, error, isLoading, reload } = useQuery(
    `public/community/leaderboard?board=${board}&period=${period}`,
    (api, signal) => api.public.community.leaderboard({ board, period, limit: 100 }, { signal }),
    { fallbackData: isInitial ? initial : undefined, revalidateOnFocus: false },
  );
  const problem = error?.problem ?? (isInitial && !data ? initialProblem : undefined);

  const columns = useMemo<DataTableColumn<LeaderboardEntry>[]>(
    () => [
      { id: 'rank', header: t('community.leaderboard.rank'), accessor: (row) => row.rank, align: 'end', mono: true, width: 70, hideable: false },
      {
        id: 'contributor',
        header: t('community.leaderboard.contributor'),
        cell: (row) => (
          <Link href={`/community/contributors/${row.handle}`} variant="quiet">
            {row.display_name}
          </Link>
        ),
        width: 240,
        hideable: false,
      },
      {
        id: 'board_value',
        header: t('community.leaderboard.value'),
        cell: (row) =>
          row.board_unit === 'ratio' ? (
            <Value value={row.board_value} unit="ratio" />
          ) : (
            <Value value={row.board_value} unit="integer" />
          ),
        align: 'end',
        width: 130,
      },
      {
        id: 'score',
        header: t('community.leaderboard.score'),
        cell: (row) => <Value value={row.score} unit="integer" />,
        align: 'end',
        width: 100,
      },
      {
        id: 'perspectives',
        header: t('community.leaderboard.perspectives'),
        cell: (row) => <Value value={row.perspectives} unit="integer" />,
        align: 'end',
        width: 140,
      },
      {
        id: 'countries',
        header: t('community.leaderboard.countries'),
        cell: (row) => <Value value={row.countries_count} unit="integer" />,
        align: 'end',
        width: 110,
      },
      {
        id: 'networks',
        header: t('community.leaderboard.networks'),
        cell: (row) => <Value value={row.networks_count} unit="integer" />,
        align: 'end',
        width: 110,
      },
      {
        id: 'distinctions',
        header: t('community.leaderboard.distinctions'),
        cell: (row) => <AwardList awards={row.top_achievements} definitions={definitions} size="sm" emptyLabel="" max={1} />,
        width: 420,
      },
    ],
    [t, definitions],
  );

  const disabled = problem?.code === 'disabled';

  return (
    <>
      <div className={styles.board}>
        <SegmentedControl
          aria-label={t('community.leaderboard.board')}
          value={board}
          onChange={setBoard}
          options={BOARDS.map((id) => ({ id, label: t(`community.leaderboard.boards.${id}`) }))}
        />
        <SegmentedControl
          aria-label={t('community.leaderboard.period')}
          value={period}
          onChange={setPeriod}
          options={PERIODS.map((id) => ({ id, label: t(`community.leaderboard.periods.${id}`) }))}
        />
      </div>

      {disabled ? (
        <EmptyState
          title={t('community.leaderboard.disabledTitle')}
          description={t('community.leaderboard.disabledText')}
        />
      ) : problem && !data ? (
        <ErrorState problem={problem} onRetry={() => void reload()} />
      ) : (
        <>
          {data ? (
            <p className={styles.basis}>
              {t(`community.leaderboard.basisText.${board}_${period}`)}{' '}
              {t('community.leaderboard.listed', {
                listed: fmt.integer(data.contributors_listed),
                unlisted: fmt.integer(data.contributors_unlisted),
              })}{' '}
              <TimeAgo at={data.computed_at} />
            </p>
          ) : null}
          <DataTable
            aria-label={t('community.leaderboard.tableLabel')}
            columns={columns}
            rows={data?.entries ?? EMPTY}
            getRowId={(row) => row.handle}
            loading={isLoading}
            demo={meta?.demo}
            storageKey="web.leaderboard"
            emptyTitle={t('community.leaderboard.emptyTitle')}
            emptyDescription={t('community.leaderboard.emptyText')}
          />
        </>
      )}
    </>
  );
}

const EMPTY: LeaderboardEntry[] = [];
