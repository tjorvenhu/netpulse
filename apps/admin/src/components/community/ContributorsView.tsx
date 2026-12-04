'use client';

import { useMemo, useState } from 'react';

import type { AdminContributor, AdminContributorDetail, ContributorListParams, Envelope } from '@netpulse/api-client';
import { useListTable } from '@netpulse/api-client/react';
import {
  DataTable,
  FilterBar,
  Tag,
  TimeAgo,
  Value,
  type DataTableColumn,
  type FilterDefinition,
} from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './community.module.css';
import { FLAG_CODES } from './labels';

const CONTRIBUTOR_DEFAULT_SORT = { id: 'score', desc: true };

export interface ContributorsViewProps {
  initial: Envelope<AdminContributor[]>;
}

/** Accounts with nodes or a profile: search, filter by signal, sort on the server. */
export function ContributorsView({ initial }: ContributorsViewProps) {
  const t = useT();
  const [filters, setFilters] = useState<Record<string, string[]>>({});
  const [q, setQ] = useState('');
  const params = useMemo<ContributorListParams>(
    () => ({ flag: filters.flag?.[0] as ContributorListParams['flag'], q: q || undefined }),
    [filters, q],
  );
  const { table } = useListTable(
    'admin/community/contributors',
    (api, request, signal) => api.admin.community.contributors.list({ ...params, ...request }, { signal }),
    { initial, params, defaultSort: CONTRIBUTOR_DEFAULT_SORT },
  );

  const filterDefs = useMemo<FilterDefinition[]>(
    () => [
      {
        id: 'flag',
        label: t('community.contributors.flagFilter'),
        multiple: false,
        options: [
          { id: 'any', label: t('community.contributors.anyFlag') },
          ...FLAG_CODES.map((id) => ({ id, label: t.dynamic(`community.flag.${id}`, undefined, id) })),
        ],
      },
    ],
    [t],
  );

  const columns = useMemo<DataTableColumn<AdminContributor>[]>(
    () => [
      {
        id: 'handle',
        header: t('community.contributors.contributor'),
        cell: (row) =>
          row.handle ? (
            <span className={styles.line}>
              <span className={styles.mono}>{row.handle}</span>
              {row.display_name ? <span className={styles.quiet}>{row.display_name}</span> : null}
            </span>
          ) : (
            <span className={styles.quiet}>{t('community.contributors.noHandle')}</span>
          ),
        sortable: true,
        width: 240,
      },
      { id: 'email', header: t('community.contributors.email'), accessor: (row) => row.email, mono: true, width: 220 },
      {
        id: 'member_number',
        header: t('community.contributors.member'),
        cell: (row) => <Value value={row.member_number} unit="integer" />,
        align: 'end',
        sortable: true,
        width: 100,
      },
      {
        id: 'joined_at',
        header: t('community.contributors.joined'),
        cell: (row) => <TimeAgo at={row.joined_at} />,
        sortable: true,
        width: 130,
      },
      {
        id: 'nodes',
        header: t('community.contributors.nodes'),
        cell: (row) => (
          <span className={styles.line}>
            {t('community.contributors.nodesValue', { online: row.nodes_online, total: row.nodes_total })}
            {row.nodes_quarantined > 0 ? (
              <Tag tone="crit" size="sm">
                {`${row.nodes_quarantined} ${t('state.trust.quarantined')}`}
              </Tag>
            ) : null}
          </span>
        ),
        sortable: true,
        width: 200,
      },
      {
        id: 'places',
        header: t('community.contributors.places'),
        accessor: (row) => t('community.contributors.placesValue', { countries: row.countries, asns: row.asns }),
        width: 190,
        defaultHidden: true,
      },
      {
        id: 'score',
        header: t('community.contributors.score'),
        cell: (row) => <Value value={row.score} unit="decimal" />,
        align: 'end',
        sortable: true,
        width: 100,
      },
      {
        id: 'rank',
        header: t('community.contributors.rank'),
        cell: (row) => <Value value={row.rank_overall} unit="integer" />,
        align: 'end',
        width: 80,
      },
      {
        id: 'achievements',
        header: t('community.contributors.distinctions'),
        cell: (row) => <Value value={row.achievements.length} unit="integer" />,
        align: 'end',
        width: 110,
      },
      {
        id: 'flags',
        header: t('community.contributors.signals'),
        cell: (row) => (
          <span className={styles.tags}>
            {row.flags.map((flag) => (
              <Tag key={flag.code} tone="warn" size="sm" title={flag.text}>
                {t.dynamic(`community.flag.${flag.code}`, undefined, flag.code)}
              </Tag>
            ))}
          </span>
        ),
        width: 240,
      },
      {
        id: 'state',
        header: t('community.contributors.state'),
        cell: (row) => <ProfileTags row={row} />,
        width: 200,
      },
    ],
    [t],
  );

  return (
    <DataTable
      {...table}
      aria-label={t('community.contributors.tableLabel')}
      columns={columns}
      getRowId={(row) => row.user_id}
      storageKey="admin.contributors"
      rowHref={(row) => `/contributors/${encodeURIComponent(row.user_id)}`}
      emptyTitle={t('community.contributors.empty')}
      toolbar={
        <FilterBar
          filters={filterDefs}
          value={filters}
          onChange={setFilters}
          search={q}
          onSearchChange={setQ}
          searchPlaceholder={t('community.contributors.search')}
        />
      }
    />
  );
}

/** Public or private, hidden by an operator, out of the rankings. In words, not only in color. */
export function ProfileTags({ row }: { row: AdminContributor }) {
  const t = useT();
  // The list rows of the backend carry the moderation state too; the contract type leaves it out.
  const excluded = (row as Partial<AdminContributorDetail>).leaderboard_excluded === true;
  return (
    <span className={styles.tags}>
      {row.handle ? (
        <Tag size="sm">{row.is_public ? t('community.contributors.public') : t('community.contributors.private')}</Tag>
      ) : null}
      {row.hidden_by_admin ? (
        <Tag tone="crit" size="sm">
          {t('community.contributors.hidden')}
        </Tag>
      ) : null}
      {excluded ? (
        <Tag tone="warn" size="sm">
          {t('community.contributors.excluded')}
        </Tag>
      ) : null}
    </span>
  );
}
