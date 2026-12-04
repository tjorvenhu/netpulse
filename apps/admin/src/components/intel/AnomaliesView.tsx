'use client';

import { CircleCheck, CircleDot, CircleSlash } from 'lucide-react';
import { useCallback, useMemo, useState } from 'react';

import type { Anomaly, AnomalyListParams, Envelope, Problem } from '@netpulse/api-client';
import { useListTable } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import {
  AsnLabel,
  Button,
  CountryLabel,
  DataTable,
  FilterBar,
  Link,
  PageHeader,
  TimeAgo,
  Value,
  type DataTableColumn,
  type FilterDefinition,
} from '@netpulse/ui';

import { ProblemView } from '@/components/work/ProblemView';
import { useT } from '@/i18n/client';

import styles from './intel.module.css';
import { boolFilter, listFailure, SeverityLabel, SEVERITIES, useWord } from './shared';

const STATUSES = ['open', 'closed', 'dismissed'] as const;
const KINDS = [
  'latency_shift',
  'loss',
  'dns_failure',
  'http_failure',
  'tls_failure',
  'unreachable',
  'path_change',
  'bgp_origin_change',
  'bgp_mass_withdrawal',
  'bgp_leak_suspected',
  'rpki_invalid',
  'node_dropout',
  'ipv6_divergence',
  'ipv4_divergence',
  'external_status',
  'external_signal',
  'success_rate_drop',
  'node_failure',
  'coverage_drop',
  'bgp_event',
  'measurement_infrastructure',
] as const;
const SCOPES = ['target', 'provider', 'asn', 'country', 'prefix', 'node', 'category', 'global'] as const;

export function AnomalyStatusText({ status }: { status: string }) {
  const word = useWord();
  const Icon = status === 'open' ? CircleDot : status === 'dismissed' ? CircleSlash : CircleCheck;
  return (
    <span className={styles.status} data-closed={status !== 'open' || undefined}>
      <Icon aria-hidden size={14} />
      {word('intel.anomalyStatus', status)}
    </span>
  );
}

function Scope({ anomaly }: { anomaly: Anomaly }) {
  const word = useWord();
  const id = anomaly.scope_id;
  let label = <span className={styles.mono}>{anomaly.scope_label ?? id}</span>;
  if (anomaly.scope_type === 'asn' && /^\d+$/.test(id)) label = <AsnLabel asn={Number(id)} />;
  if (anomaly.scope_type === 'country' && /^[A-Z]{2}$/.test(id)) label = <CountryLabel code={id} />;
  if (anomaly.scope_type === 'target' && anomaly.scope_label) label = <span title={id}>{anomaly.scope_label}</span>;
  return (
    <span className={styles.inline}>
      <span className={styles.quiet}>{word('intel.scope', anomaly.scope_type)}</span>
      {label}
    </span>
  );
}

/** The columns of an anomaly, shared by the list and the incident page. */
export function useAnomalyColumns({ withIncident }: { withIncident: boolean }): DataTableColumn<Anomaly>[] {
  const t = useT();
  const word = useWord();
  const fmt = useFormatters();
  return useMemo(() => {
    const number = (value: number) => fmt.number(value, { maximumSignificantDigits: 4 });
    const columns: DataTableColumn<Anomaly>[] = [
      {
        id: 'detected_at',
        header: t('intel.anomalies.columns.detected'),
        sortable: true,
        cell: (row) => <TimeAgo at={row.detected_at} />,
        width: 140,
      },
      {
        id: 'kind',
        header: t('intel.anomalies.columns.kind'),
        sortable: true,
        accessor: (row) => word('intel.anomalyKind', row.kind),
        hideable: false,
        width: 200,
      },
      {
        id: 'scope',
        header: t('intel.anomalies.columns.scope'),
        sortable: true,
        sortKey: 'scope_type',
        cell: (row) => <Scope anomaly={row} />,
        width: 240,
      },
      {
        id: 'severity',
        header: t('intel.anomalies.columns.severity'),
        sortable: true,
        cell: (row) => <SeverityLabel severity={row.severity} />,
        width: 130,
      },
      {
        id: 'observed',
        header: t('intel.anomalies.columns.observed'),
        cell: (row) => <Value value={row.observed} format={number} />,
        align: 'end',
        width: 110,
      },
      {
        id: 'baseline',
        header: t('intel.anomalies.columns.baseline'),
        cell: (row) => <Value value={row.baseline} format={number} />,
        align: 'end',
        width: 110,
      },
      {
        id: 'deviation',
        header: t('intel.anomalies.columns.deviation'),
        sortable: true,
        cell: (row) => (
          <Value
            value={row.deviation}
            format={(value) => t('intel.anomalies.deviationValue', { value: fmt.decimal(value, 1) })}
          />
        ),
        align: 'end',
        width: 110,
        defaultHidden: true,
      },
      {
        id: 'nodes',
        header: t('intel.anomalies.columns.nodes'),
        sortable: true,
        sortKey: 'nodes_affected',
        accessor: (row) =>
          t('intel.anomalies.nodesValue', {
            affected: fmt.integer(row.nodes_affected),
            observing: fmt.integer(row.nodes_observing),
          }),
        align: 'end',
        width: 110,
      },
      {
        id: 'status',
        header: t('intel.anomalies.columns.status'),
        sortable: true,
        cell: (row) => <AnomalyStatusText status={row.status} />,
        width: 130,
      },
    ];
    if (withIncident) {
      columns.push({
        id: 'incident',
        header: t('intel.anomalies.columns.incident'),
        cell: (row) =>
          row.incident_public_id ? (
            <Link href={`/incidents/${encodeURIComponent(row.incident_public_id)}`} variant="quiet" mono>
              {row.incident_public_id}
            </Link>
          ) : (
            <span className={styles.quiet}>{t('intel.anomalies.noIncident')}</span>
          ),
        width: 150,
      });
    }
    return columns;
  }, [t, word, fmt, withIncident]);
}

/** The order of the server without ?sort=, which the first page from the server component has. */
const ANOMALY_DEFAULT_SORT = { id: 'detected_at', desc: true };

function toParams(filters: Record<string, string[]>): AnomalyListParams {
  return {
    status: filters.status,
    kind: filters.kind,
    severity: filters.severity,
    scope_type: filters.scope_type,
    attached: boolFilter(filters.attached),
  };
}

export interface AnomaliesViewProps {
  initial: Envelope<Anomaly[]> | undefined;
  problem: Problem | undefined;
}

/** Deviations from the baseline, open and closed, with the incident they belong to. */
export function AnomaliesView({ initial, problem }: AnomaliesViewProps) {
  const t = useT();
  const word = useWord();
  const [filters, setFilters] = useState<Record<string, string[]>>({});
  const params = useMemo(() => toParams(filters), [filters]);
  const { table, list } = useListTable(
    'admin/anomalies',
    (client, request, signal) =>
      client.admin.anomalies({ ...params, ...request, sort: request.sort as AnomalyListParams['sort'] }, { signal }),
    { initial, params, defaultSort: ANOMALY_DEFAULT_SORT },
  );
  const columns = useAnomalyColumns({ withIncident: true });

  const filterDefs = useMemo<FilterDefinition[]>(
    () => [
      {
        id: 'status',
        label: t('intel.anomalies.filters.status'),
        options: STATUSES.map((status) => ({ id: status, label: word('intel.anomalyStatus', status) })),
      },
      {
        id: 'kind',
        label: t('intel.anomalies.filters.kind'),
        options: KINDS.map((kind) => ({ id: kind, label: word('intel.anomalyKind', kind) })),
      },
      {
        id: 'severity',
        label: t('intel.anomalies.filters.severity'),
        options: SEVERITIES.map((severity) => ({ id: severity, label: t(`state.severity.${severity}`) })),
      },
      {
        id: 'scope_type',
        label: t('intel.anomalies.filters.scope'),
        options: SCOPES.map((scope) => ({ id: scope, label: word('intel.scope', scope) })),
      },
      {
        id: 'attached',
        label: t('intel.anomalies.filters.attached'),
        multiple: false,
        options: [
          { id: 'true', label: t('intel.anomalies.filters.attachedYes') },
          { id: 'false', label: t('intel.anomalies.filters.attachedNo') },
        ],
      },
    ],
    [t, word],
  );

  const filtered = Object.keys(filters).length > 0;
  const clear = useCallback(() => setFilters({}), []);
  const failure = listFailure(list, problem);

  return (
    <>
      <PageHeader
        title={t('routes.anomalies.title')}
        description={t('routes.anomalies.description')}
        demo={list.meta?.demo}
      />
      {failure ? (
        <ProblemView problem={failure} onRetry={list.reload} />
      ) : (
        <DataTable
          {...table}
          aria-label={t('intel.anomalies.tableLabel')}
          columns={columns}
          getRowId={(row) => row.id}
          storageKey="admin.anomalies"
          toolbar={<FilterBar filters={filterDefs} value={filters} onChange={setFilters} />}
          emptyTitle={t('intel.anomalies.emptyTitle')}
          emptyDescription={filtered ? t('intel.anomalies.emptyFiltered') : t('intel.anomalies.emptyText')}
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
