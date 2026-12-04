'use client';

import { usePathname, useRouter } from 'next/navigation';
import { useMemo, useState } from 'react';

import type { Envelope, Range, RoutingEventSummary, Severity } from '@netpulse/api-client';
import { useListTable } from '@netpulse/api-client/react';
import { renderText } from '@netpulse/i18n';
import {
  AsnLabel,
  Button,
  CountryLabel,
  DataTable,
  FilterBar,
  NoData,
  SegmentedControl,
  SeverityTag,
  Tag,
  TimeAgo,
  Value,
  type DataTableColumn,
  type FilterDefinition,
} from '@netpulse/ui';

import { useT } from '@/i18n/client';

const KINDS: RoutingEventSummary['kind'][] = [
  'origin_change',
  'mass_withdrawal',
  'leak_suspected',
  'rpki_invalid',
  'visibility_loss',
  'new_prefix',
  'instability',
  'path_change',
];
const SEVERITIES: Severity[] = ['critical', 'major', 'moderate', 'minor', 'informational'];
const ROUTING_RANGES = ['1h', '6h', '24h', '7d'] as const satisfies readonly Range[];
type RoutingRange = (typeof ROUTING_RANGES)[number];

type Filters = Record<string, string[]>;
const NO_FILTERS: Filters = {};

export interface RoutingTableProps {
  initial: Envelope<RoutingEventSummary[]> | undefined;
  /** Network from ?asn=, set by links from a network page. */
  asn: number | null;
  initialRange: RoutingRange;
}

/** Routing events with filters by kind, severity and time window. Suspicions are labeled. */
export function RoutingTable({ initial, asn, initialRange }: RoutingTableProps) {
  const t = useT();
  const router = useRouter();
  const pathname = usePathname();
  const [filters, setFilters] = useState<Filters>(NO_FILTERS);
  const [range, setRange] = useState<RoutingRange>(initialRange);

  const params = useMemo(
    () => ({
      kind: (filters.kind ?? []) as RoutingEventSummary['kind'][],
      severity: (filters.severity ?? []) as Severity[],
      asn: asn ?? undefined,
      range,
    }),
    [filters, asn, range],
  );
  const filtered = params.kind.length + params.severity.length > 0;
  const unchanged = !filtered && range === initialRange;

  const { table } = useListTable(
    'public/routing/events',
    (api, request, signal) => api.public.routing.events({ ...request, ...params }, { signal }),
    { initial: unchanged ? initial : undefined, params, defaultSort: null },
  );

  const filterDefinitions = useMemo<FilterDefinition[]>(
    () => [
      {
        id: 'kind',
        label: t('routing.columns.kind'),
        multiple: true,
        options: KINDS.map((id) => ({ id, label: t(`state.routing.${id}`) })),
      },
      {
        id: 'severity',
        label: t('routing.columns.severity'),
        multiple: true,
        options: SEVERITIES.map((id) => ({ id, label: t(`state.severity.${id}`) })),
      },
    ],
    [t],
  );

  const columns = useMemo<DataTableColumn<RoutingEventSummary>[]>(
    () => [
      { id: 'at', header: t('routing.columns.time'), cell: (row) => <TimeAgo at={row.at} />, width: 130, hideable: false },
      { id: 'kind', header: t('routing.columns.kind'), accessor: (row) => t(`state.routing.${row.kind}`), width: 180 },
      {
        id: 'suspected',
        header: t('routing.columns.confirmed'),
        cell: (row) =>
          row.suspected ? <Tag tone="warn">{t('routing.suspected')}</Tag> : <Tag>{t('routing.observed')}</Tag>,
        width: 120,
      },
      { id: 'severity', header: t('routing.columns.severity'), cell: (row) => <SeverityTag severity={row.severity} />, width: 140 },
      { id: 'prefix', header: t('routing.columns.prefix'), cell: (row) => row.prefix ?? <NoData />, mono: true, width: 190 },
      {
        id: 'origin_asn',
        header: t('routing.columns.origin'),
        cell: (row) => (
          <AsnLabel
            asn={row.origin_asn}
            name={row.origin_name}
            href={row.origin_asn === null ? undefined : `/networks/${row.origin_asn}`}
          />
        ),
        width: 240,
      },
      {
        id: 'previous_origin_asn',
        header: t('routing.columns.previous'),
        cell: (row) => <AsnLabel asn={row.previous_origin_asn} />,
        width: 150,
        defaultHidden: true,
      },
      { id: 'rpki', header: t('routing.columns.rpki'), accessor: (row) => t(`state.rpki.${row.rpki}`), width: 110 },
      { id: 'country', header: t('routing.columns.country'), cell: (row) => <CountryLabel code={row.country} showName={false} />, width: 90 },
      {
        id: 'peers_seen',
        header: t('routing.columns.peers'),
        cell: (row) => <Value value={row.peers_seen} unit="integer" />,
        align: 'end',
        width: 90,
      },
      { id: 'summary', header: t('routing.columns.summary'), accessor: (row) => renderText(t, row.summary_text, row.summary), width: 420 },
    ],
    [t],
  );

  return (
    <DataTable
      {...table}
      aria-label={t('routing.tableLabel')}
      columns={columns}
      getRowId={(row) => `${row.at}|${row.kind}|${row.prefix ?? ''}|${row.origin_asn ?? ''}`}
      storageKey="web.routing"
      toolbar={
        <FilterBar filters={filterDefinitions} value={filters} onChange={setFilters}>
          <SegmentedControl
            aria-label={t('data.range')}
            size="sm"
            value={range}
            onChange={setRange}
            options={ROUTING_RANGES.map((id) => ({ id, label: t(`common.range.${id}`) }))}
          />
          {asn !== null ? (
            <Button variant="ghost" size="sm" onPress={() => router.push(pathname)}>
              {t('routing.clearAsn', { asn: `AS${asn}` })}
            </Button>
          ) : null}
        </FilterBar>
      }
      emptyTitle={t('routing.emptyTitle')}
      emptyDescription={filtered || asn !== null ? t('routing.emptyFiltered') : t('routing.emptyText')}
    />
  );
}
