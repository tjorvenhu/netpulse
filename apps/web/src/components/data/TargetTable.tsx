'use client';

import { useMemo } from 'react';

import type { Envelope, PublicTargetSortField, TargetStats } from '@netpulse/api-client';
import { useListTable } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import { DataTable, NoData, StatusText, Value, type DataTableColumn } from '@netpulse/ui';

import { useT } from '@/i18n/client';

export type TargetListKind = 'dns' | 'services';

type PublicTargetSort = PublicTargetSortField | `-${PublicTargetSortField}`;

/**
 * The order of the API without ?sort=. A paged list sorts on the server by name, category or
 * provider; the measured values are read after paging and sort only in a static list.
 */
const DEFAULT_SORT = { id: 'name', desc: false };

export interface TargetTableProps {
  'aria-label': string;
  /** Static rows, sorted in the browser. Leave out to page through a list endpoint. */
  rows?: TargetStats[] | undefined;
  /** List endpoint to page through when `rows` is not given. */
  kind?: TargetListKind;
  /** First page from the server component, for `kind`. */
  initial?: Envelope<TargetStats[]> | undefined;
  /** Path the name links to, the slug is appended. Default /targets/. */
  hrefBase?: string;
  storageKey?: string;
  demo?: boolean | undefined;
  /** Hides the category column, e.g. on a page that lists one category only. */
  hideCategory?: boolean;
  emptyTitle: string;
  emptyText?: string;
}

/**
 * Measured targets (resolvers, services, regions) with state, latency, success and the number
 * of nodes and networks behind each value. The name links to the detail page.
 */
export function TargetTable({
  'aria-label': label,
  rows,
  kind = 'services',
  initial,
  hrefBase = '/targets/',
  storageKey,
  demo,
  hideCategory = false,
  emptyTitle,
  emptyText,
}: TargetTableProps) {
  const t = useT();
  const fmt = useFormatters();
  const paged = rows === undefined;
  const { table } = useListTable(
    `public/${kind}`,
    (api, request, signal) => {
      const params = { ...request, sort: request.sort as PublicTargetSort };
      return kind === 'dns' ? api.public.dns.list(params, { signal }) : api.public.services.list(params, { signal });
    },
    { initial, enabled: paged, defaultSort: DEFAULT_SORT },
  );

  const columns = useMemo<DataTableColumn<TargetStats>[]>(
    () => [
      { id: 'name', header: t('data.target.name'), accessor: (row) => row.name, sortable: true, width: 230, hideable: false },
      { id: 'host_display', header: t('data.target.host'), accessor: (row) => row.host_display, mono: true, width: 200 },
      {
        id: 'category',
        header: t('data.target.category'),
        accessor: (row) => t(`state.targetCategory.${row.category}`),
        sortable: true,
        width: 170,
        defaultHidden: hideCategory,
      },
      {
        id: 'provider',
        header: t('data.target.provider'),
        accessor: (row) => row.provider,
        cell: (row) => row.provider ?? <NoData />,
        sortable: true,
        width: 160,
        defaultHidden: true,
      },
      {
        id: 'state',
        header: t('data.target.state'),
        accessor: (row) => row.state,
        cell: (row) => <StatusText state={row.state} />,
        sortable: !paged,
        width: 170,
      },
      {
        id: 'median_latency_ms',
        header: t('data.target.latency'),
        accessor: (row) => row.median_latency_ms,
        cell: (row) => <Value value={row.median_latency_ms} unit="ms" />,
        align: 'end',
        sortable: !paged,
        width: 110,
      },
      {
        id: 'p95_latency_ms',
        header: t('data.target.p95'),
        accessor: (row) => row.p95_latency_ms,
        cell: (row) => <Value value={row.p95_latency_ms} unit="ms" />,
        align: 'end',
        sortable: !paged,
        width: 100,
      },
      {
        id: 'success_rate',
        header: t('data.target.success'),
        accessor: (row) => row.success_rate,
        cell: (row) => <Value value={row.success_rate} unit="ratio" />,
        align: 'end',
        sortable: !paged,
        width: 110,
      },
      {
        id: 'success_rate_change_24h',
        header: t('data.target.change'),
        accessor: (row) => row.success_rate_change_24h,
        cell: (row) =>
          row.success_rate_change_24h === null ? <NoData /> : fmt.points(row.success_rate_change_24h),
        align: 'end',
        width: 100,
        defaultHidden: true,
      },
      {
        id: 'loss_pct',
        header: t('data.target.loss'),
        accessor: (row) => row.loss_pct,
        cell: (row) => <Value value={row.loss_pct} unit="percent" />,
        align: 'end',
        sortable: !paged,
        width: 100,
        defaultHidden: true,
      },
      {
        id: 'nodes_reporting',
        header: t('data.target.nodes'),
        accessor: (row) => row.nodes_reporting,
        cell: (row) => <Value value={row.nodes_reporting} unit="integer" />,
        align: 'end',
        sortable: !paged,
        width: 90,
      },
      {
        id: 'asns_reporting',
        header: t('data.target.networks'),
        accessor: (row) => row.asns_reporting,
        cell: (row) => <Value value={row.asns_reporting} unit="integer" />,
        align: 'end',
        width: 100,
      },
      {
        id: 'protocols',
        header: t('data.target.protocols'),
        accessor: (row) => row.protocols.join(' '),
        mono: true,
        width: 150,
        defaultHidden: true,
      },
      {
        id: 'ip_versions',
        header: t('data.target.ip'),
        accessor: (row) => row.ip_versions.map((version) => `v${version}`).join(' '),
        mono: true,
        width: 90,
      },
    ],
    [t, fmt, paged, hideCategory],
  );

  const common = {
    'aria-label': label,
    columns,
    getRowId: (row: TargetStats) => row.target_id,
    rowHref: (row: TargetStats) => `${hrefBase}${encodeURIComponent(row.slug)}`,
    storageKey,
    emptyTitle,
    emptyDescription: emptyText,
  };

  return paged ? (
    <DataTable {...table} {...common} />
  ) : (
    <DataTable {...common} rows={rows} demo={demo} hideToolbar={rows.length < 12} />
  );
}
