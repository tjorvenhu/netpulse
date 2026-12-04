'use client';

import { useMemo, useState } from 'react';

import type { CountrySummary, Envelope } from '@netpulse/api-client';
import { useListTable } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import {
  CountryLabel,
  DataTable,
  FilterBar,
  StatusText,
  Value,
  type DataTableColumn,
} from '@netpulse/ui';

import { useT } from '@/i18n/client';

const NO_FILTERS = {};

export function CountriesTable({ initial }: { initial: Envelope<CountrySummary[]> | undefined }) {
  const t = useT();
  const fmt = useFormatters();
  const [q, setQ] = useState('');
  const { table } = useListTable(
    'public/countries',
    (api, request, signal) => api.public.countries.list(request, { signal }),
    { initial, defaultSort: { id: 'nodes_online', desc: true }, pageSize: 200 },
  );

  // The country list is short (at most about 250 rows), so the search runs on the loaded rows
  // and matches the localized name as well as the code.
  const needle = q.trim().toLowerCase();
  const rows = useMemo(
    () =>
      needle === ''
        ? table.rows
        : table.rows.filter(
            (row) =>
              row.code.toLowerCase() === needle ||
              row.name.toLowerCase().includes(needle) ||
              fmt.countryName(row.code).toLowerCase().includes(needle),
          ),
    [table.rows, needle, fmt],
  );

  const columns = useMemo<DataTableColumn<CountrySummary>[]>(
    () => [
      { id: 'name', header: t('explore.columns.country'), cell: (row) => <CountryLabel code={row.code} />, sortable: true, width: 240, hideable: false },
      { id: 'continent', header: t('explore.columns.continent'), accessor: (row) => row.continent, width: 150 },
      { id: 'state', header: t('explore.columns.state'), cell: (row) => <StatusText state={row.state} />, width: 170 },
      {
        id: 'nodes_online',
        header: t('explore.columns.nodes'),
        cell: (row) => <Value value={row.nodes_online} unit="integer" />,
        align: 'end',
        sortable: true,
        width: 130,
      },
      {
        id: 'asns',
        header: t('explore.columns.networks'),
        cell: (row) => <Value value={row.asns} unit="integer" />,
        align: 'end',
        sortable: true,
        width: 110,
      },
      {
        id: 'median_latency_ms',
        header: t('explore.columns.latency'),
        cell: (row) => <Value value={row.median_latency_ms} unit="ms" />,
        align: 'end',
        sortable: true,
        width: 150,
      },
      {
        id: 'loss_pct',
        header: t('explore.columns.loss'),
        cell: (row) => <Value value={row.loss_pct} unit="percent" />,
        align: 'end',
        sortable: true,
        width: 100,
      },
      {
        id: 'ipv6_node_share',
        header: t('explore.columns.ipv6'),
        cell: (row) => <Value value={row.ipv6_node_share} unit="ratio" />,
        align: 'end',
        width: 120,
      },
      {
        id: 'incidents',
        header: t('explore.columns.incidents'),
        cell: (row) => <Value value={row.incidents} unit="integer" />,
        align: 'end',
        sortable: true,
        width: 110,
      },
      {
        id: 'coverage_level',
        header: t('explore.columns.coverage'),
        accessor: (row) => t(`state.coverage.${row.coverage_level}`),
        width: 150,
      },
    ],
    [t],
  );

  return (
    <DataTable
      {...table}
      rows={rows}
      totalRows={needle === '' ? table.totalRows : null}
      aria-label={t('explore.tableLabel')}
      columns={columns}
      getRowId={(row) => row.code}
      storageKey="web.countries"
      toolbar={
        <FilterBar
          filters={[]}
          value={NO_FILTERS}
          onChange={() => {}}
          search={q}
          onSearchChange={setQ}
          searchPlaceholder={t('explore.search')}
        />
      }
      emptyTitle={t('explore.emptyTitle')}
      emptyDescription={needle ? t('ui.empty.filtered') : t('explore.emptyText')}
    />
  );
}
