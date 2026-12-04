'use client';

import { useMemo, useState } from 'react';

import type { MatrixCell, Range } from '@netpulse/api-client';
import { useQuery } from '@netpulse/api-client/react';
import {
  CoverageLine,
  DataTable,
  EmptyState,
  ErrorState,
  Freshness,
  Panel,
  SegmentedControl,
  Skeleton,
  StatusText,
  Value,
  type DataTableColumn,
} from '@netpulse/ui';
import { Heatmap } from '@netpulse/ui/charts';

import { continentKey } from '@/components/data/continents';
import { useT } from '@/i18n/client';
import { observedState } from '@/lib/observed';

import styles from './explore.module.css';

const RANGES = ['1h', '24h', '7d', '30d'] as const satisfies readonly Range[];
type IpKey = 'all' | '4' | '6';

/**
 * Median latency from the nodes of one region (rows) to the targets located in another
 * (columns). A pair without measurements or with too few nodes is hatched.
 */
export function MatrixTab() {
  const t = useT();
  const [range, setRange] = useState<(typeof RANGES)[number]>('24h');
  const [ip, setIp] = useState<IpKey>('all');
  const ipVersion = ip === 'all' ? undefined : ip === '4' ? 4 : 6;
  const { data, meta, error, isLoading, reload } = useQuery(
    `public/latency-matrix?range=${range}&ip=${ip}`,
    (api, signal) => api.public.latencyMatrix({ range, ip_version: ipVersion }, { signal }),
  );

  const grid = useMemo(() => {
    if (!data) return null;
    const regions = data.regions.map((region) => ({ id: region.code, label: t(`data.continents.${continentKey(region.code)}`) }));
    const index = new Map(data.cells.map((cell) => [`${cell.from}>${cell.to}`, cell]));
    const cells = data.regions.map((from) => data.regions.map((to) => index.get(`${from.code}>${to.code}`)?.median_latency_ms ?? null));
    return { regions, cells };
  }, [data, t]);

  const columns = useMemo<DataTableColumn<MatrixCell>[]>(() => {
    const regionName = (code: string) => t(`data.continents.${continentKey(code)}`);
    return [
      { id: 'from', header: t('explore.matrix.from'), accessor: (row) => regionName(row.from), sortable: true, width: 170, hideable: false },
      { id: 'to', header: t('explore.matrix.to'), accessor: (row) => regionName(row.to), sortable: true, width: 170 },
      { id: 'state', header: t('explore.matrix.state'), accessor: (row) => row.state, cell: (row) => <StatusText state={observedState(row.state)} />, sortable: true, width: 170 },
      { id: 'median', header: t('explore.matrix.median'), accessor: (row) => row.median_latency_ms, cell: (row) => <Value value={row.median_latency_ms} unit="ms" />, align: 'end', sortable: true, width: 110 },
      { id: 'p95', header: t('explore.matrix.p95'), accessor: (row) => row.p95_latency_ms, cell: (row) => <Value value={row.p95_latency_ms} unit="ms" />, align: 'end', sortable: true, width: 100 },
      { id: 'success', header: t('explore.matrix.success'), accessor: (row) => row.success_rate, cell: (row) => <Value value={row.success_rate} unit="ratio" />, align: 'end', sortable: true, width: 110 },
      { id: 'nodes', header: t('explore.matrix.nodes'), accessor: (row) => row.nodes, cell: (row) => <Value value={row.nodes} />, align: 'end', sortable: true, width: 90 },
      { id: 'asns', header: t('explore.matrix.networks'), accessor: (row) => row.asns, cell: (row) => <Value value={row.asns} />, align: 'end', width: 100 },
      { id: 'measurements', header: t('explore.matrix.measurements'), accessor: (row) => row.measurements, cell: (row) => <Value value={row.measurements} unit="compact" />, align: 'end', sortable: true, width: 130 },
    ];
  }, [t]);

  return (
    <div className="np-stack">
      <div className={styles.controls}>
        <div className={styles.field}>
          <span className={styles.fieldLabel} aria-hidden="true">
            {t('data.range')}
          </span>
          <SegmentedControl aria-label={t('data.range')} size="sm" value={range} onChange={setRange} options={RANGES.map((id) => ({ id, label: t(`common.range.${id}`) }))} />
        </div>
        <div className={styles.field}>
          <span className={styles.fieldLabel} aria-hidden="true">
            {t('explore.scope.ipVersion')}
          </span>
          <SegmentedControl<IpKey>
            aria-label={t('explore.scope.ipVersion')}
            size="sm"
            value={ip}
            onChange={setIp}
            options={[
              { id: 'all', label: t('explore.scope.both') },
              { id: '4', label: 'IPv4' },
              { id: '6', label: 'IPv6' },
            ]}
          />
        </div>
      </div>
      <Panel
        level={2}
        title={t('explore.matrix.title')}
        demo={meta?.demo}
        aside={<Freshness freshness={meta?.freshness} compact />}
        footer={<CoverageLine coverage={meta?.coverage} />}
      >
        <p className={styles.note}>{t('explore.matrix.note')}</p>
        {error && !data ? (
          <ErrorState problem={error.problem} onRetry={() => void reload()} compact />
        ) : isLoading || !grid ? (
          <Skeleton variant="block" height={240} />
        ) : data && data.cells.length === 0 ? (
          <EmptyState compact title={t('explore.matrix.emptyTitle')} description={t('explore.matrix.emptyText')} />
        ) : (
          <div className={styles.heatmap}>
            <p className={styles.axisNote}>{t('explore.matrix.axes')}</p>
            <Heatmap
              aria-label={t('explore.matrix.chartLabel')}
              rows={grid.regions}
              columns={grid.regions}
              cells={grid.cells}
              unit="ms"
              cellSize={56}
              showValues
            />
          </div>
        )}
      </Panel>
      <DataTable
        aria-label={t('explore.matrix.tableLabel')}
        columns={columns}
        rows={data?.cells ?? EMPTY_CELLS}
        getRowId={(row) => `${row.from}>${row.to}`}
        loading={isLoading && !data}
        demo={meta?.demo}
        defaultSort={{ id: 'median', desc: true }}
        emptyTitle={t('explore.matrix.emptyTitle')}
        emptyDescription={t('explore.matrix.emptyText')}
      />
    </div>
  );
}

const EMPTY_CELLS: MatrixCell[] = [];
