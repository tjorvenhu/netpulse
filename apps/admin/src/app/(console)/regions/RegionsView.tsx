'use client';

import { useMemo, useState } from 'react';

import type { Envelope, RegionListParams, RegionSummary } from '@netpulse/api-client';
import { useListTable } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import {
  CountryLabel,
  DataTable,
  FilterBar,
  Freshness,
  Link,
  NoData,
  PageHeader,
  SegmentedControl,
  Value,
  type DataTableColumn,
  type FilterDefinition,
} from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './regions.module.css';
import { StatusCounts } from './StatusCounts';

type Level = 'country' | 'region' | 'city';
const LEVELS: Level[] = ['country', 'region', 'city'];

export interface RegionsViewProps {
  initial: Envelope<RegionSummary[]> | undefined;
  countries: string[];
}

export function RegionsView({ initial, countries }: RegionsViewProps) {
  const t = useT();
  const fmt = useFormatters();
  const [level, setLevel] = useState<Level>('country');
  const [filters, setFilters] = useState<Record<string, string[]>>({});
  const params = useMemo(() => ({ level, country: filters.country }), [level, filters]);

  const { table, list } = useListTable(
    'admin/regions',
    (client, request, signal) =>
      client.admin.regions(
        {
          ...params,
          limit: request.limit,
          cursor: request.cursor ?? undefined,
          sort: request.sort as RegionListParams['sort'],
        },
        { signal },
      ),
    { initial, params, pageSize: 100, defaultSort: { id: 'country', desc: false } },
  );

  const columns = useMemo<DataTableColumn<RegionSummary>[]>(() => {
    const out: DataTableColumn<RegionSummary>[] = [
      {
        id: 'country',
        sortable: true,
        header: t('opsNodes.regions.country'),
        accessor: (row) => row.country,
        cell: (row) => <CountryLabel code={row.country} />,
        hideable: false,
        width: 200,
      },
    ];
    if (level !== 'country') {
      out.push({
        id: 'region',
        header: t('opsNodes.regions.region'),
        accessor: (row) => row.region_name || row.region_code,
        cell: (row) =>
          row.region_name || row.region_code ? (
            <span>
              {row.region_name || row.region_code}{' '}
              {row.region_name && row.region_code ? (
                <span className="np-mono">({row.region_code})</span>
              ) : null}
            </span>
          ) : (
            <NoData />
          ),
        width: 220,
      });
    }
    if (level === 'city') {
      out.push({
        id: 'city',
        header: t('opsNodes.regions.city'),
        accessor: (row) => row.city,
        cell: (row) => (row.city ? row.city : <NoData />),
        width: 180,
      });
    }
    out.push(
      {
        id: 'nodes',
        sortable: true,
        header: t('opsNodes.regions.nodes'),
        accessor: (row) => row.nodes,
        cell: (row) =>
          row.country ? (
            <Link href={`/nodes?country=${encodeURIComponent(row.country)}`} variant="quiet">
              {fmt.integer(row.nodes)}
            </Link>
          ) : (
            <Value value={row.nodes} unit="integer" />
          ),
        align: 'end',
        width: 90,
      },
      {
        id: 'status',
        header: t('opsNodes.regions.status'),
        accessor: (row) => row.status.online ?? 0,
        cell: (row) => <StatusCounts status={row.status} />,
        width: 300,
      },
      {
        id: 'asns',
        sortable: true,
        header: t('opsNodes.regions.networks'),
        accessor: (row) => row.asns,
        cell: (row) => <Value value={row.asns} unit="integer" />,
        align: 'end',
        width: 100,
      },
      {
        id: 'ipv6',
        sortable: true,
        sortKey: 'ipv6_nodes',
        header: t('opsNodes.regions.ipv6'),
        accessor: (row) => row.ipv6_nodes,
        cell: (row) => <Value value={row.ipv6_nodes} unit="integer" />,
        align: 'end',
        width: 100,
      },
      {
        id: 'sample',
        header: t('opsNodes.regions.sample'),
        accessor: (row) => row.node_names.join(' '),
        cell: (row) => <span className={styles.names}>{row.node_names.join(', ')}</span>,
        width: 320,
        defaultHidden: true,
      },
    );
    return out;
  }, [t, fmt, level]);

  const filterDefs = useMemo<FilterDefinition[]>(
    () =>
      countries.length === 0
        ? []
        : [
            {
              id: 'country',
              label: t('opsNodes.regions.countryFilter'),
              options: countries
                .map((code) => ({ id: code, label: `${code} ${fmt.countryName(code)}` }))
                .sort((a, b) => a.label.localeCompare(b.label, fmt.locale)),
            },
          ],
    [t, fmt, countries],
  );

  return (
    <>
      <PageHeader
        title={t('routes.regions.title')}
        description={t('routes.regions.description')}
        demo={list.meta?.demo}
        meta={<Freshness freshness={list.meta?.freshness} />}
      />
      <DataTable
        {...table}
        aria-label={t('opsNodes.regions.tableLabel')}
        columns={columns}
        getRowId={(row) => `${row.country ?? ''}|${row.region_code}|${row.city}`}
        storageKey={`admin.regions.${level}`}
        toolbar={
          <FilterBar filters={filterDefs} value={filters} onChange={setFilters}>
            <SegmentedControl<Level>
              aria-label={t('opsNodes.regions.level')}
              size="sm"
              value={level}
              onChange={setLevel}
              options={LEVELS.map((entry) => ({
                id: entry,
                label: t(`opsNodes.regions.levels.${entry}`),
              }))}
            />
          </FilterBar>
        }
        emptyTitle={t('opsNodes.regions.emptyTitle')}
        emptyDescription={t('opsNodes.regions.emptyText')}
      />
    </>
  );
}
