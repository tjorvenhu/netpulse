'use client';

import { Download } from 'lucide-react';
import { useMemo, useState } from 'react';

import {
  buildQuery,
  type ExploreDimension,
  type ExploreMetric,
  type ExploreResult,
  type ExploreRow,
  type ExploreSort,
  type Query,
  type Range,
  type Series,
} from '@netpulse/api-client';
import { useQuery } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import {
  AsnLabel,
  Banner,
  Button,
  Checkbox,
  CountryLabel,
  CoverageLine,
  DataTable,
  ErrorState,
  Freshness,
  Link,
  Panel,
  SegmentedControl,
  Select,
  Value,
  downloadText,
  toCsv,
  type DataTableColumn,
} from '@netpulse/ui';
import { TimeSeriesChart } from '@netpulse/ui/charts';

import { useT } from '@/i18n/client';

import styles from './explore.module.css';
import { scopeParams, type Scope } from './ScopeBar';

const DIMENSIONS: ExploreDimension[] = ['country', 'asn', 'target', 'type', 'ip_version', 'time'];
const METRICS: ExploreMetric[] = [
  'measurements',
  'success_rate',
  'latency_p50',
  'latency_p95',
  'latency_p99',
  'latency_avg',
  'loss_pct',
  'nodes',
  'asns',
  'throughput_mbps',
  'throughput_upload_mbps',
];
const SORTS: Exclude<ExploreSort, 'time'>[] = ['-measurements', '-nodes', 'success_rate', '-latency_p50'];
const RANGES = ['1h', '6h', '24h', '7d', '30d'] as const satisfies readonly Range[];
const LIMIT = 100;

/** Mbit/s are plain decimals: the unit is part of the metric's name. */
const UNITS: Record<ExploreMetric, Series['unit'] | 'integer' | 'decimal'> = {
  measurements: 'integer',
  nodes: 'integer',
  asns: 'integer',
  success_rate: 'ratio',
  loss_pct: 'percent',
  latency_p50: 'ms',
  latency_p90: 'ms',
  latency_p95: 'ms',
  latency_p99: 'ms',
  latency_avg: 'ms',
  throughput_mbps: 'decimal',
  throughput_upload_mbps: 'decimal',
};

function seriesUnit(metric: ExploreMetric): Series['unit'] {
  const unit = UNITS[metric];
  return unit === 'integer' || unit === 'decimal' ? 'count' : unit;
}

/** Text of the grouping dimensions of a row, for series names and the CSV. */
function groupLabel(row: ExploreRow, dims: ExploreDimension[]): string {
  const parts: string[] = [];
  for (const dim of dims) {
    if (dim === 'country' && row.country) parts.push(row.country);
    if (dim === 'asn' && row.asn !== null) parts.push(`AS${row.asn}`);
    if (dim === 'target' && row.target) parts.push(row.target);
    if (dim === 'type' && row.type) parts.push(row.type);
    if (dim === 'ip_version' && row.ip_version !== null) parts.push(`IPv${row.ip_version}`);
  }
  return parts.join(' · ');
}

/** Rows grouped by time to one series per group, for the chart. */
function toSeries(result: ExploreResult, metric: ExploreMetric, allLabel: string): Series[] {
  const dims = (result.group_by as ExploreDimension[]).filter((dim) => dim !== 'time');
  const groups = new Map<string, Series>();
  for (const row of result.rows) {
    if (row.time === null) continue;
    const label = groupLabel(row, dims) || allLabel;
    let series = groups.get(label);
    if (!series) {
      series = { key: label, label, unit: seriesUnit(metric), points: [] };
      groups.set(label, series);
    }
    series.points.push({ t: row.time, v: row.values[metric] ?? null });
  }
  for (const series of groups.values()) series.points.sort((a, b) => a.t.localeCompare(b.t));
  return [...groups.values()];
}

/** Aggregated measurements grouped by up to a few dimensions, as table, chart and CSV. */
export function GroupsTab({ scope }: { scope: Scope }) {
  const t = useT();
  const fmt = useFormatters();
  const [dims, setDims] = useState<ExploreDimension[]>(['country']);
  const [metrics, setMetrics] = useState<ExploreMetric[]>(['measurements', 'success_rate', 'latency_p50', 'nodes']);
  const [sort, setSort] = useState<Exclude<ExploreSort, 'time'>>('-measurements');
  const [range, setRange] = useState<(typeof RANGES)[number]>('24h');
  const [chartMetric, setChartMetric] = useState<ExploreMetric>('latency_p50');

  const byTime = dims.includes('time');
  const params = {
    ...scopeParams(scope),
    group_by: dims,
    metric: metrics,
    sort: byTime ? ('time' as const) : sort,
    limit: LIMIT,
    range,
  };
  const { data, meta, error, isLoading, isValidating, reload } = useQuery(
    `public/measurements${buildQuery(params as Query)}`,
    (api, signal) => api.public.measurements(params, { signal }),
    { keepPreviousData: false },
  );

  const toggle = <K extends string>(list: K[], value: K, on: boolean): K[] =>
    on ? [...list.filter((entry) => entry !== value), value] : list.filter((entry) => entry !== value);

  const shownMetrics = useMemo(() => (data ? (data.metrics as ExploreMetric[]) : metrics), [data, metrics]);
  const shownDims = useMemo(() => (data ? (data.group_by as ExploreDimension[]) : dims), [data, dims]);
  const plotted = shownMetrics.includes(chartMetric) ? chartMetric : (shownMetrics[0] ?? 'measurements');
  const series = useMemo(
    () => (data && byTime ? toSeries(data, plotted, t('explore.groups.all')) : []),
    [data, byTime, plotted, t],
  );

  const columns = useMemo<DataTableColumn<ExploreRow>[]>(() => {
    const list: DataTableColumn<ExploreRow>[] = [];
    for (const dim of shownDims) {
      if (dim === 'time') {
        list.push({ id: 'time', header: t('explore.dims.time'), accessor: (row) => row.time, cell: (row) => (row.time ? fmt.stamp(row.time) : null), mono: true, sortable: true, width: 170 });
      } else if (dim === 'country') {
        list.push({ id: 'country', header: t('explore.dims.country'), accessor: (row) => row.country, cell: (row) => (row.country ? <Link href={`/countries/${row.country}`} variant="quiet"><CountryLabel code={row.country} /></Link> : <CountryLabel code={null} />), sortable: true, width: 200 });
      } else if (dim === 'asn') {
        list.push({ id: 'asn', header: t('explore.dims.asn'), accessor: (row) => row.asn, cell: (row) => <AsnLabel asn={row.asn} href={row.asn === null ? undefined : `/networks/${row.asn}`} />, sortable: true, width: 120 });
      } else if (dim === 'target') {
        list.push({ id: 'target', header: t('explore.dims.target'), accessor: (row) => row.target, cell: (row) => (row.target ? <Link href={`/targets/${encodeURIComponent(row.target)}`} variant="quiet" mono>{row.target}</Link> : null), sortable: true, width: 220 });
      } else if (dim === 'type') {
        list.push({ id: 'type', header: t('explore.dims.type'), accessor: (row) => row.type, mono: true, sortable: true, width: 110 });
      } else {
        list.push({ id: 'ip_version', header: t('explore.dims.ip_version'), accessor: (row) => (row.ip_version === null ? null : `IPv${row.ip_version}`), mono: true, sortable: true, width: 100 });
      }
    }
    for (const metric of shownMetrics) {
      const unit = UNITS[metric];
      list.push({
        id: `m:${metric}`,
        header: t(`explore.groupMetrics.${metric}`),
        accessor: (row) => row.values[metric] ?? null,
        cell: (row) => <Value value={row.values[metric] ?? null} unit={unit} />,
        align: 'end',
        sortable: true,
        width: metric.startsWith('throughput_') ? 170 : 130,
      });
    }
    list.push({ id: 'coverage', header: t('explore.groups.coverage'), accessor: (row) => t(`explore.levels.${coverageKey(row.coverage_level)}`), width: 170 });
    return list;
  }, [shownDims, shownMetrics, t, fmt]);

  const exportCsv = () => {
    if (!data) return;
    const csv = toCsv(
      [
        ...shownDims.map((dim) => ({ id: dim, header: dim, value: (row: ExploreRow) => (dim === 'time' ? row.time : dim === 'ip_version' ? row.ip_version : row[dim]) })),
        ...shownMetrics.map((metric) => ({ id: metric, header: metric, value: (row: ExploreRow) => row.values[metric] ?? '' })),
        { id: 'nodes_in_group', header: 'nodes_in_group', value: (row: ExploreRow) => row.nodes },
        { id: 'coverage_level', header: 'coverage_level', value: (row: ExploreRow) => row.coverage_level },
      ],
      data.rows,
    );
    downloadText(`explore-${shownDims.join('-') || 'total'}-${data.range}.csv`, csv);
  };

  return (
    <div className="np-stack">
      <div className={styles.builder}>
        <fieldset className={styles.fieldset}>
          <legend className={styles.fieldLabel}>{t('explore.groups.groupBy')}</legend>
          <div className={styles.checks}>
            {DIMENSIONS.map((dim) => (
              <Checkbox key={dim} size="sm" isSelected={dims.includes(dim)} onChange={(on) => setDims(toggle(dims, dim, on))}>
                {t(`explore.dims.${dim}`)}
              </Checkbox>
            ))}
          </div>
        </fieldset>
        <fieldset className={styles.fieldset}>
          <legend className={styles.fieldLabel}>{t('explore.groups.metrics')}</legend>
          <div className={styles.checks}>
            {METRICS.map((metric) => (
              <Checkbox
                key={metric}
                size="sm"
                isSelected={metrics.includes(metric)}
                isDisabled={metrics.length === 1 && metrics.includes(metric)}
                onChange={(on) => setMetrics(toggle(metrics, metric, on))}
              >
                {t(`explore.groupMetrics.${metric}`)}
              </Checkbox>
            ))}
          </div>
        </fieldset>
        <div className={styles.controls}>
          <Select
            label={t('explore.groups.sort')}
            items={SORTS.map((id) => ({ id, label: t(`explore.sorts.${sortKey(id)}`) }))}
            selectedKey={sort}
            onSelectionChange={setSort}
            isDisabled={byTime}
            description={byTime ? t('explore.groups.sortByTime') : undefined}
            size="sm"
          />
          <div className={styles.field}>
            <span className={styles.fieldLabel} aria-hidden="true">
              {t('data.range')}
            </span>
            <SegmentedControl aria-label={t('data.range')} size="sm" value={range} onChange={setRange} options={RANGES.map((id) => ({ id, label: t(`common.range.${id}`) }))} />
          </div>
        </div>
      </div>

      <p className={styles.note}>
        {t('explore.groups.withheld')}
        {metrics.some((metric) => metric.startsWith('throughput_')) ? ` ${t('explore.groups.throughputNote')}` : null}
      </p>

      {data?.truncated ? (
        <Banner tone="info" title={t('explore.groups.truncatedTitle')}>
          {t('explore.groups.truncatedText', { limit: fmt.integer(LIMIT) })}
        </Banner>
      ) : null}

      {error && !data ? (
        <ErrorState problem={error.problem} onRetry={() => void reload()} />
      ) : (
        <>
          {byTime ? (
            <Panel
              level={2}
              title={t('explore.groups.chartTitle')}
              demo={meta?.demo}
              busy={isValidating}
              aside={
                <Select
                  aria-label={t('explore.groups.chartMetric')}
                  items={shownMetrics.map((id) => ({ id, label: t(`explore.groupMetrics.${id}`) }))}
                  selectedKey={plotted}
                  onSelectionChange={setChartMetric}
                  size="sm"
                />
              }
            >
              <TimeSeriesChart
                aria-label={t('explore.groups.chartLabel', { metric: t(`explore.groupMetrics.${plotted}`) })}
                series={series}
                loading={isLoading || isValidating}
                height={280}
                showNoDataBand
              />
            </Panel>
          ) : null}
          <DataTable
            aria-label={t('explore.groups.tableLabel')}
            columns={columns}
            rows={data?.rows ?? EMPTY_ROWS}
            getRowId={(row) => `${row.time ?? ''}|${groupLabel(row, shownDims)}`}
            loading={isLoading && !data}
            demo={meta?.demo}
            toolbar={
              <span className={styles.footerLine}>
                <Freshness freshness={meta?.freshness} compact />
                <CoverageLine coverage={meta?.coverage} />
                {data ? <span className={styles.quiet}>{t('explore.resolution', { resolution: data.resolution })}</span> : null}
              </span>
            }
            toolbarEnd={
              <Button size="sm" variant="secondary" iconStart={<Download aria-hidden="true" />} onPress={exportCsv} isDisabled={!data || data.rows.length === 0}>
                {t('explore.groups.csv')}
              </Button>
            }
            emptyTitle={t('explore.groups.emptyTitle')}
            emptyDescription={t('explore.groups.emptyText')}
          />
        </>
      )}
    </div>
  );
}

const EMPTY_ROWS: ExploreRow[] = [];

function coverageKey(level: string): 'enough' | 'limited' | 'insufficient' | 'unknown' {
  return level === 'enough' || level === 'limited' || level === 'insufficient' ? level : 'unknown';
}

function sortKey(sort: Exclude<ExploreSort, 'time'>): 'measurements' | 'nodes' | 'worst' | 'slowest' {
  switch (sort) {
    case '-measurements':
      return 'measurements';
    case '-nodes':
      return 'nodes';
    case 'success_rate':
      return 'worst';
    case '-latency_p50':
      return 'slowest';
  }
}
