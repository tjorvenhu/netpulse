'use client';

import { CircleCheck, CircleDot, ExternalLink } from 'lucide-react';
import { useCallback, useMemo, useState } from 'react';

import type { Envelope, ExternalStatusEvent, ExternalStatusListParams, Problem } from '@netpulse/api-client';
import { useListTable } from '@netpulse/api-client/react';
import {
  Button,
  DataTable,
  FilterBar,
  Link,
  PageHeader,
  TimeAgo,
  type DataTableColumn,
  type FilterDefinition,
} from '@netpulse/ui';

import { ProblemView } from '@/components/work/ProblemView';
import { useT } from '@/i18n/client';

import styles from './intel.module.css';
import { boolFilter, listFailure, useWord } from './shared';

const STATUSES = ['investigating', 'identified', 'monitoring', 'resolved', 'scheduled', 'in_progress', 'completed'] as const;

/** The order of the server without ?sort=, which the first page from the server component has. */
const EXTERNAL_DEFAULT_SORT = { id: 'updated_at', desc: true };

function toParams(q: string, filters: Record<string, string[]>): ExternalStatusListParams {
  return { q: q || undefined, status: filters.status, resolved: boolFilter(filters.resolved) };
}

export interface SourcesViewProps {
  initial: Envelope<ExternalStatusEvent[]> | undefined;
  problem: Problem | undefined;
}

/** Incidents the status pages of providers report, as the engine fetched them. */
export function SourcesView({ initial, problem }: SourcesViewProps) {
  const t = useT();
  const word = useWord();
  const [q, setQ] = useState('');
  const [filters, setFilters] = useState<Record<string, string[]>>({});
  const params = useMemo(() => toParams(q, filters), [q, filters]);
  const { table, list } = useListTable(
    'admin/external-status',
    (client, request, signal) =>
      client.admin.externalStatus(
        { ...params, ...request, sort: request.sort as ExternalStatusListParams['sort'] },
        { signal },
      ),
    { initial, params, defaultSort: EXTERNAL_DEFAULT_SORT },
  );

  const columns = useMemo<DataTableColumn<ExternalStatusEvent>[]>(
    () => [
      {
        id: 'provider',
        header: t('intel.sources.columns.provider'),
        sortable: true,
        accessor: (row) => row.provider_name || row.provider,
        hideable: false,
        width: 180,
      },
      {
        id: 'title',
        header: t('intel.sources.columns.title'),
        sortable: true,
        accessor: (row) => row.title,
        hideable: false,
        minWidth: 220,
        width: 320,
      },
      {
        id: 'status',
        header: t('intel.sources.columns.status'),
        sortable: true,
        cell: (row) => {
          const Icon = row.resolved_at ? CircleCheck : CircleDot;
          return (
            <span className={styles.status} data-closed={row.resolved_at ? true : undefined}>
              <Icon aria-hidden size={14} />
              {word('intel.sources.status', row.status)}
            </span>
          );
        },
        width: 160,
      },
      {
        id: 'impact',
        header: t('intel.sources.columns.impact'),
        sortable: true,
        accessor: (row) => (row.impact ? word('intel.sources.impact', row.impact) : null),
        width: 120,
      },
      {
        id: 'started_at',
        header: t('intel.sources.columns.started'),
        sortable: true,
        cell: (row) => <TimeAgo at={row.started_at} />,
        width: 140,
      },
      {
        id: 'resolved_at',
        header: t('intel.sources.columns.resolved'),
        sortable: true,
        cell: (row) =>
          row.resolved_at ? <TimeAgo at={row.resolved_at} /> : <span className={styles.quiet}>{t('intel.sources.unresolved')}</span>,
        width: 140,
      },
      {
        id: 'updated_at',
        header: t('intel.sources.columns.updated'),
        sortable: true,
        cell: (row) => <TimeAgo at={row.updated_at} />,
        width: 140,
        defaultHidden: true,
      },
      {
        id: 'link',
        header: t('intel.sources.columns.link'),
        cell: (row) =>
          row.url ? (
            <Link
              href={row.url}
              target="_blank"
              rel="noreferrer"
              aria-label={t('intel.sources.open', { provider: row.provider_name || row.provider })}
            >
              <ExternalLink aria-hidden size={14} />
            </Link>
          ) : null,
        align: 'end',
        width: 100,
      },
    ],
    [t, word],
  );

  const filterDefs = useMemo<FilterDefinition[]>(
    () => [
      {
        id: 'status',
        label: t('intel.sources.filters.status'),
        options: STATUSES.map((status) => ({ id: status, label: word('intel.sources.status', status) })),
      },
      {
        id: 'resolved',
        label: t('intel.sources.filters.resolved'),
        multiple: false,
        options: [
          { id: 'false', label: t('intel.sources.filters.open') },
          { id: 'true', label: t('intel.sources.filters.closed') },
        ],
      },
    ],
    [t, word],
  );

  const filtered = q !== '' || Object.keys(filters).length > 0;
  const clear = useCallback(() => {
    setQ('');
    setFilters({});
  }, []);
  const failure = listFailure(list, problem);

  return (
    <>
      <PageHeader title={t('routes.sources.title')} description={t('routes.sources.description')} demo={list.meta?.demo} />
      {failure ? (
        <ProblemView problem={failure} onRetry={list.reload} />
      ) : (
        <DataTable
          {...table}
          aria-label={t('intel.sources.tableLabel')}
          columns={columns}
          getRowId={(row) => row.id}
          storageKey="admin.sources"
          toolbar={
            <FilterBar
              filters={filterDefs}
              value={filters}
              onChange={setFilters}
              search={q}
              onSearchChange={(next) => setQ(next.trim())}
              searchPlaceholder={t('intel.sources.search')}
            />
          }
          emptyTitle={t('intel.sources.emptyTitle')}
          emptyDescription={filtered ? t('intel.sources.emptyFiltered') : t('intel.sources.emptyText')}
          emptyAction={
            filtered ? (
              <Button size="sm" onPress={clear}>
                {t('ui.empty.clearFilters')}
              </Button>
            ) : undefined
          }
        />
      )}
    </>
  );
}
