'use client';

import { useMemo, useState } from 'react';

import type {
  Envelope,
  IncidentCategory,
  IncidentListParams,
  IncidentStatus,
  IncidentSummary,
  Severity,
} from '@netpulse/api-client';
import { useListTable } from '@netpulse/api-client/react';
import { renderText } from '@netpulse/i18n';
import { useFormatters } from '@netpulse/i18n/react';
import {
  DataTable,
  FilterBar,
  Link,
  NoData,
  SegmentedControl,
  SeverityTag,
  TimeAgo,
  Value,
  type DataTableColumn,
  type FilterDefinition,
} from '@netpulse/ui';

import { useT } from '@/i18n/client';

const STATUSES: IncidentStatus[] = [
  'suspected',
  'investigating',
  'confirmed',
  'monitoring',
  'resolved',
  'false_positive',
];
const SEVERITIES: Severity[] = ['critical', 'major', 'moderate', 'minor', 'informational'];
const CATEGORIES: IncidentCategory[] = [
  'global_internet_outage',
  'regional_internet_outage',
  'isp_outage',
  'cloud_region_outage',
  'datacenter_connectivity',
  'dns_resolver_outage',
  'authoritative_dns_issue',
  'cdn_degradation',
  'routing_anomaly',
  'ipv6_connectivity',
  'ipv4_connectivity',
  'tls_infrastructure',
  'service_outage',
  'elevated_latency',
  'packet_loss',
  'potential_bgp_hijack',
  'measurement_infrastructure',
];

/** The order of the API without ?sort=: newest first. */
const DEFAULT_SORT = { id: 'started_at', desc: true };

type Filters = Record<string, string[]>;
const NO_FILTERS: Filters = {};

const PERIODS = ['all', '24h', '7d', '30d'] as const;
type Period = (typeof PERIODS)[number];
const PERIOD_MS: Record<Exclude<Period, 'all'>, number> = { '24h': 86_400_000, '7d': 604_800_000, '30d': 2_592_000_000 };

/** Start of the period, rounded to the minute so the query key stays stable while it loads. */
function periodStart(period: Period): string | undefined {
  if (period === 'all') return undefined;
  return new Date(Math.floor((Date.now() - PERIOD_MS[period]) / 60_000) * 60_000).toISOString();
}

export function IncidentsTable({ initial }: { initial: Envelope<IncidentSummary[]> | undefined }) {
  const t = useT();
  const fmt = useFormatters();
  const [filters, setFilters] = useState<Filters>(NO_FILTERS);
  const [period, setPeriod] = useState<Period>('all');
  const [from, setFrom] = useState<string | undefined>(undefined);
  const changePeriod = (next: Period) => {
    setPeriod(next);
    setFrom(periodStart(next));
  };

  const params = useMemo(
    () => ({
      status: (filters.status ?? []) as IncidentStatus[],
      severity: (filters.severity ?? []) as Severity[],
      category: (filters.category ?? []) as IncidentCategory[],
      from,
    }),
    [filters, from],
  );
  const filtered = params.status.length + params.severity.length + params.category.length > 0 || from !== undefined;

  const { table } = useListTable(
    'public/incidents',
    (api, request, signal) =>
      api.public.incidents.list(
        { ...request, ...params, sort: request.sort as IncidentListParams['sort'] },
        { signal },
      ),
    { initial, params, defaultSort: DEFAULT_SORT },
  );

  const filterDefinitions = useMemo<FilterDefinition[]>(
    () => [
      {
        id: 'status',
        label: t('incidents.filters.status'),
        options: STATUSES.map((id) => ({ id, label: t(`state.incident.${id}`) })),
      },
      {
        id: 'severity',
        label: t('incidents.filters.severity'),
        options: SEVERITIES.map((id) => ({ id, label: t(`state.severity.${id}`) })),
      },
      {
        id: 'category',
        label: t('incidents.filters.category'),
        options: CATEGORIES.map((id) => ({ id, label: t(`state.category.${id}`) })),
      },
    ],
    [t],
  );

  const columns = useMemo<DataTableColumn<IncidentSummary>[]>(
    () => [
      { id: 'public_id', header: t('incidents.columns.id'), accessor: (row) => row.public_id, mono: true, width: 150, hideable: false },
      {
        id: 'title',
        header: t('incidents.columns.title'),
        sortable: true,
        cell: (row) => (
          <Link href={`/incidents/${row.public_id}`} variant="quiet">
            {renderText(t, row.title_text, row.title)}
          </Link>
        ),
        width: 380,
        hideable: false,
      },
      { id: 'severity', header: t('incidents.columns.severity'), cell: (row) => <SeverityTag severity={row.severity} />, sortable: true, width: 140 },
      { id: 'status', header: t('incidents.columns.status'), accessor: (row) => t(`state.incident.${row.status}`), sortable: true, width: 130 },
      { id: 'category', header: t('incidents.columns.category'), accessor: (row) => t(`state.category.${row.category}`), width: 220 },
      { id: 'impact', header: t('incidents.columns.impact'), accessor: (row) => t(`state.impact.${row.impact}`), width: 110, defaultHidden: true },
      { id: 'started_at', header: t('incidents.columns.started'), cell: (row) => <TimeAgo at={row.started_at} />, sortable: true, width: 130 },
      { id: 'updated_at', header: t('incidents.columns.updated'), cell: (row) => <TimeAgo at={row.updated_at} />, sortable: true, width: 130, defaultHidden: true },
      {
        id: 'resolved_at',
        header: t('incidents.columns.resolved'),
        cell: (row) => (row.resolved_at ? <TimeAgo at={row.resolved_at} /> : <span>{t('incidents.open')}</span>),
        sortable: true,
        width: 130,
      },
      {
        id: 'affected_countries',
        header: t('incidents.columns.countries'),
        cell: (row) =>
          row.affected_countries.length > 0 ? (
            <span title={row.affected_countries.map((code) => fmt.countryName(code)).join(', ')}>
              {row.affected_countries.slice(0, 5).join(' ')}
              {row.affected_countries.length > 5 ? ` +${row.affected_countries.length - 5}` : ''}
            </span>
          ) : (
            <NoData />
          ),
        mono: true,
        width: 170,
      },
      {
        id: 'asns_affected',
        header: t('incidents.columns.networks'),
        cell: (row) => <Value value={row.asns_affected} unit="integer" />,
        align: 'end',
        sortable: true,
        width: 100,
      },
      {
        id: 'nodes_affected',
        header: t('incidents.columns.nodes'),
        cell: (row) =>
          t('incidents.nodesOf', {
            affected: fmt.integer(row.nodes_affected),
            observing: fmt.integer(row.nodes_observing),
          }),
        align: 'end',
        sortable: true,
        width: 160,
      },
      {
        id: 'confidence',
        header: t('incidents.columns.confidence'),
        cell: (row) => <Value value={row.confidence} unit="ratio" />,
        align: 'end',
        width: 120,
      },
    ],
    [t, fmt],
  );

  return (
    <DataTable
      {...table}
      aria-label={t('incidents.tableLabel')}
      columns={columns}
      getRowId={(row) => row.id}
      storageKey="web.incidents"
      toolbar={
        <FilterBar filters={filterDefinitions} value={filters} onChange={setFilters}>
          <SegmentedControl<Period>
            aria-label={t('incidents.period')}
            size="sm"
            value={period}
            onChange={changePeriod}
            options={PERIODS.map((id) => ({ id, label: t(`incidents.periods.${id}`) }))}
          />
        </FilterBar>
      }
      emptyTitle={t('incidents.emptyTitle')}
      emptyDescription={filtered ? t('incidents.emptyFiltered') : t('incidents.emptyText')}
    />
  );
}
