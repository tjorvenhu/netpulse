'use client';

import { useMemo, useState } from 'react';

import type { CountrySummary, Envelope, ObservedState } from '@netpulse/api-client';
import { useListTable } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import {
  CountryLabel,
  DataTable,
  FilterBar,
  StatusText,
  Value,
  type DataTableColumn,
  type DataTableSort,
  type FilterDefinition,
} from '@netpulse/ui';

import { continentKey } from '@/components/data/continents';
import { useT } from '@/i18n/client';

const CONTINENTS = ['AF', 'AS', 'EU', 'NA', 'OC', 'SA'] as const;
const STATES: ObservedState[] = ['operational', 'degraded', 'outage', 'unknown', 'insufficient_data'];
const LEVELS = ['enough', 'limited', 'insufficient'] as const;

type Filters = Record<string, string[]>;
const NO_FILTERS: Filters = {};

function matches(values: string[] | undefined, value: string): boolean {
  return !values || values.length === 0 || values.includes(value);
}

/**
 * All countries with nodes or measurements. The list is short (at most about 250 rows), so all
 * rows are loaded at once and search and filters run in the browser. The search matches the
 * localized name as well as the code.
 */
export function CountriesTable({ initial }: { initial: Envelope<CountrySummary[]> | undefined }) {
  const t = useT();
  const fmt = useFormatters();
  const [q, setQ] = useState('');
  const [filters, setFilters] = useState<Filters>(NO_FILTERS);
  // The API does not sort countries. All rows are loaded, so the table sorts them itself.
  const [sort, setSort] = useState<DataTableSort | null>({ id: 'nodes_online', desc: true });
  const { table } = useListTable(
    'public/countries',
    (api, request, signal) => api.public.countries.list(request, { signal }),
    { initial, defaultSort: { id: 'nodes_online', desc: true }, pageSize: 200 },
  );

  const needle = q.trim().toLowerCase();
  const filtered = needle !== '' || Object.values(filters).some((values) => values.length > 0);
  const rows = useMemo(
    () =>
      table.rows.filter(
        (row) =>
          matches(filters.continent, row.continent) &&
          matches(filters.state, row.state) &&
          matches(filters.coverage, row.coverage_level) &&
          (needle === '' ||
            row.code.toLowerCase() === needle ||
            row.name.toLowerCase().includes(needle) ||
            fmt.countryName(row.code).toLowerCase().includes(needle)),
      ),
    [table.rows, needle, filters, fmt],
  );

  const filterDefinitions = useMemo<FilterDefinition[]>(
    () => [
      {
        id: 'continent',
        label: t('countries.columns.continent'),
        multiple: true,
        options: CONTINENTS.map((id) => ({ id, label: t(`data.continents.${id}`) })),
      },
      {
        id: 'state',
        label: t('countries.columns.state'),
        multiple: true,
        options: STATES.map((id) => ({ id, label: t(`state.observed.${id}`) })),
      },
      {
        id: 'coverage',
        label: t('countries.columns.coverage'),
        multiple: true,
        options: LEVELS.map((id) => ({ id, label: t(`state.coverage.${id}`) })),
      },
    ],
    [t],
  );

  const columns = useMemo<DataTableColumn<CountrySummary>[]>(
    () => [
      {
        id: 'name',
        header: t('countries.columns.country'),
        accessor: (row) => fmt.countryName(row.code),
        cell: (row) => <CountryLabel code={row.code} />,
        sortable: true,
        width: 240,
        hideable: false,
      },
      {
        id: 'continent',
        header: t('countries.columns.continent'),
        accessor: (row) => t(`data.continents.${continentKey(row.continent)}`),
        width: 150,
      },
      {
        id: 'state',
        header: t('countries.columns.state'),
        accessor: (row) => row.state,
        cell: (row) => <StatusText state={row.state} />,
        sortable: true,
        width: 170,
      },
      {
        id: 'nodes_online',
        accessor: (row) => row.nodes_online,
        header: t('countries.columns.nodes'),
        cell: (row) => <Value value={row.nodes_online} unit="integer" />,
        align: 'end',
        sortable: true,
        width: 130,
      },
      {
        id: 'asns',
        accessor: (row) => row.asns,
        header: t('countries.columns.networks'),
        cell: (row) => <Value value={row.asns} unit="integer" />,
        align: 'end',
        sortable: true,
        width: 110,
      },
      {
        id: 'median_latency_ms',
        accessor: (row) => row.median_latency_ms,
        header: t('countries.columns.latency'),
        cell: (row) => <Value value={row.median_latency_ms} unit="ms" />,
        align: 'end',
        sortable: true,
        width: 150,
      },
      {
        id: 'loss_pct',
        accessor: (row) => row.loss_pct,
        header: t('countries.columns.loss'),
        cell: (row) => <Value value={row.loss_pct} unit="percent" />,
        align: 'end',
        sortable: true,
        width: 100,
      },
      {
        id: 'ipv6_node_share',
        accessor: (row) => row.ipv6_node_share,
        header: t('countries.columns.ipv6'),
        cell: (row) => <Value value={row.ipv6_node_share} unit="ratio" />,
        align: 'end',
        width: 120,
      },
      {
        id: 'incidents',
        accessor: (row) => row.incidents,
        header: t('countries.columns.incidents'),
        cell: (row) => <Value value={row.incidents} unit="integer" />,
        align: 'end',
        sortable: true,
        width: 110,
      },
      {
        id: 'coverage_level',
        header: t('countries.columns.coverage'),
        accessor: (row) => t(`state.coverage.${row.coverage_level}`),
        width: 170,
      },
    ],
    [t, fmt],
  );

  return (
    <DataTable
      {...table}
      rows={rows}
      totalRows={filtered ? null : table.totalRows}
      sort={sort}
      onSortChange={setSort}
      manualSorting={false}
      aria-label={t('countries.tableLabel')}
      columns={columns}
      getRowId={(row) => row.code}
      rowHref={(row) => `/countries/${row.code}`}
      storageKey="web.countries"
      toolbar={
        <FilterBar
          filters={filterDefinitions}
          value={filters}
          onChange={setFilters}
          search={q}
          onSearchChange={setQ}
          searchPlaceholder={t('countries.search')}
        />
      }
      emptyTitle={t('countries.emptyTitle')}
      emptyDescription={filtered ? t('ui.empty.filtered') : t('countries.emptyText')}
    />
  );
}
