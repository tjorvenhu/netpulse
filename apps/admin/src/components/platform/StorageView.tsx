'use client';

import { useMemo } from 'react';

import type { ClickHouseTable, Envelope, PostgresTable, Problem, RetentionResult, Series, Storage } from '@netpulse/api-client';
import { useQuery } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import { DataTable, NoData, PageHeader, Panel, Section, Stat, Value, type DataTableColumn } from '@netpulse/ui';
import { TimeSeriesChart } from '@netpulse/ui/charts';

import { useCan } from '@/components/shell/session';
import { ProblemView } from '@/components/work/ProblemView';
import workStyles from '@/components/work/work.module.css';
import { useT } from '@/i18n/client';

import { ServerNotes } from './parts';
import styles from './platform.module.css';
import { RetentionSection } from './RetentionSection';

const REFRESH_MS = 60_000;

export interface StorageViewProps {
  initial: Envelope<Storage> | undefined;
  problem: Problem | null;
}

export function StorageView({ initial, problem }: StorageViewProps) {
  const t = useT();
  const fmt = useFormatters();
  const canWrite = useCan('storage.write');
  const { data, meta, error, reload, write } = useQuery('admin/storage', (client, signal) => client.admin.storage.get({ signal }), {
    fallbackData: initial,
    refreshInterval: REFRESH_MS,
  });
  const failed = error?.problem ?? (data === undefined ? problem : null);
  const clickhouseTables = useMemo(() => data?.clickhouse.tables.map((table) => table.name) ?? [], [data]);

  const growth = useMemo<Series[]>(
    () =>
      data
        ? [
            {
              key: 'bytes',
              label: t('platform.storage.growthSeries'),
              unit: 'bytes',
              points: data.clickhouse.growth.map((day) => ({ t: `${day.day}T00:00:00Z`, v: day.bytes_on_disk })),
            },
          ]
        : [],
    [data, t],
  );

  const applied = (next: RetentionResult) => {
    if (data && meta) write({ data: { ...data, retention: next.retention }, meta });
    void reload();
  };

  return (
    <>
      <PageHeader
        title={t('routes.storage.title')}
        description={t('routes.storage.description')}
        demo={meta?.demo}
      />
      {failed && data === undefined ? (
        <ProblemView problem={failed} onRetry={() => void reload()} />
      ) : data ? (
        <>
          <Section title={t('platform.storage.clickhouse')} description={t('platform.storage.clickhouseText', { database: data.clickhouse.database })}>
            <div className={styles.stats}>
              <Stat label={t('platform.storage.onDisk')} value={data.clickhouse.bytes_on_disk} format={fmt.bytes} />
              <Stat label={t('platform.storage.uncompressed')} value={data.clickhouse.uncompressed_bytes} format={fmt.bytes} />
              <Stat
                label={t('platform.storage.compression')}
                value={data.clickhouse.compression_ratio}
                format={(v) => ({ value: fmt.decimal(v, 1), unit: ': 1' })}
              />
              <Stat label={t('platform.storage.rows')} value={data.clickhouse.rows} unit="compact" />
            </div>
          </Section>
          <Section title={t('platform.storage.growth')} description={t('platform.storage.growthText')} level={3}>
            <Panel padded={false} demo={meta?.demo}>
              <TimeSeriesChart aria-label={t('platform.storage.growth')} series={growth} height={200} demo={meta?.demo} />
            </Panel>
          </Section>
          <Section title={t('platform.storage.tables', { database: data.clickhouse.database })} level={3}>
            <ClickHouseTables tables={data.clickhouse.tables} demo={meta?.demo} />
          </Section>
          <RetentionSection
            settings={data.retention}
            clickhouseTables={clickhouseTables}
            demo={meta?.demo}
            canWrite={canWrite}
            onApplied={applied}
            onFailed={() => void reload()}
          />
          <Section title={t('platform.storage.postgres')} description={t('platform.storage.postgresText', { database: data.postgres.database })}>
            <div className={styles.stats}>
              <Stat label={t('platform.storage.databaseSize')} value={data.postgres.database_bytes} format={fmt.bytes} />
            </div>
            <PostgresTables tables={data.postgres.tables} demo={meta?.demo} />
          </Section>
          <ServerNotes notes={data.notes} />
        </>
      ) : (
        <Panel busy>
          <NoData />
        </Panel>
      )}
    </>
  );
}

function ClickHouseTables({ tables, demo }: { tables: ClickHouseTable[]; demo: boolean | undefined }) {
  const t = useT();
  const fmt = useFormatters();
  const columns = useMemo<DataTableColumn<ClickHouseTable>[]>(
    () => [
      { id: 'name', header: t('platform.storage.columns.name'), accessor: (row) => row.name, mono: true, sortable: true, hideable: false, width: 180 },
      {
        id: 'rows',
        header: t('platform.storage.columns.rows'),
        accessor: (row) => row.rows,
        cell: (row) => <Value value={row.rows} unit="compact" />,
        align: 'end',
        sortable: true,
        width: 110,
      },
      {
        id: 'bytes_on_disk',
        header: t('platform.storage.columns.onDisk'),
        accessor: (row) => row.bytes_on_disk,
        cell: (row) => <Value value={row.bytes_on_disk} unit="bytes" />,
        align: 'end',
        sortable: true,
        width: 120,
      },
      {
        id: 'uncompressed_bytes',
        header: t('platform.storage.columns.uncompressed'),
        accessor: (row) => row.uncompressed_bytes,
        cell: (row) => <Value value={row.uncompressed_bytes} unit="bytes" />,
        align: 'end',
        sortable: true,
        width: 130,
      },
      {
        id: 'compression_ratio',
        header: t('platform.storage.columns.ratio'),
        accessor: (row) => row.compression_ratio,
        cell: (row) => <Value value={row.compression_ratio} format={(v) => ({ value: fmt.decimal(v, 1), unit: ': 1' })} />,
        align: 'end',
        sortable: true,
        width: 120,
      },
      {
        id: 'parts',
        header: t('platform.storage.columns.parts'),
        accessor: (row) => row.parts,
        cell: (row) => <Value value={row.parts} />,
        align: 'end',
        sortable: true,
        width: 80,
      },
      {
        id: 'ttl_days',
        header: t('platform.storage.columns.ttl'),
        accessor: (row) => row.ttl_days,
        cell: (row) =>
          row.ttl_days === null ? (
            <span className={workStyles.quiet}>{t('platform.storage.noTtl')}</span>
          ) : (
            t('platform.storage.days', { count: row.ttl_days })
          ),
        sortable: true,
        width: 120,
      },
    ],
    [t, fmt],
  );
  return (
    <DataTable
      aria-label={t('platform.storage.tables', { database: 'ClickHouse' })}
      columns={columns}
      rows={tables}
      getRowId={(row) => row.name}
      defaultSort={{ id: 'bytes_on_disk', desc: true }}
      demo={demo}
      hideToolbar
    />
  );
}

function PostgresTables({ tables, demo }: { tables: PostgresTable[]; demo: boolean | undefined }) {
  const t = useT();
  const columns = useMemo<DataTableColumn<PostgresTable>[]>(
    () => [
      { id: 'name', header: t('platform.storage.columns.name'), accessor: (row) => row.name, mono: true, sortable: true, hideable: false, width: 220 },
      {
        id: 'rows_estimate',
        header: t('platform.storage.columns.rowsEstimate'),
        accessor: (row) => row.rows_estimate,
        cell: (row) => <Value value={row.rows_estimate} unit="compact" />,
        align: 'end',
        sortable: true,
        width: 150,
      },
      {
        id: 'total_bytes',
        header: t('platform.storage.columns.total'),
        accessor: (row) => row.total_bytes,
        cell: (row) => <Value value={row.total_bytes} unit="bytes" />,
        align: 'end',
        sortable: true,
        width: 110,
      },
      {
        id: 'table_bytes',
        header: t('platform.storage.columns.table'),
        accessor: (row) => row.table_bytes,
        cell: (row) => <Value value={row.table_bytes} unit="bytes" />,
        align: 'end',
        sortable: true,
        width: 110,
      },
      {
        id: 'index_bytes',
        header: t('platform.storage.columns.index'),
        accessor: (row) => row.index_bytes,
        cell: (row) => <Value value={row.index_bytes} unit="bytes" />,
        align: 'end',
        sortable: true,
        width: 110,
      },
    ],
    [t],
  );
  return (
    <DataTable
      aria-label={t('platform.storage.tables', { database: 'PostgreSQL' })}
      columns={columns}
      rows={tables}
      getRowId={(row) => row.name}
      defaultSort={{ id: 'total_bytes', desc: true }}
      demo={demo}
      hideToolbar
    />
  );
}
