'use client';

import { useMemo } from 'react';

import type { Envelope, Problem, QueueInfo } from '@netpulse/api-client';
import { useQuery } from '@netpulse/api-client/react';
import { DataTable, PageHeader, Value, type DataTableColumn } from '@netpulse/ui';

import { ProblemView } from '@/components/work/ProblemView';
import { useT } from '@/i18n/client';

const REFRESH_MS = 15_000;
const NO_QUEUES: QueueInfo[] = [];

export interface QueuesViewProps {
  initial: Envelope<QueueInfo[]> | undefined;
  /** The problem of the first request. The server answers 503 while no message bus is connected. */
  problem: Problem | null;
}

export function QueuesView({ initial, problem }: QueuesViewProps) {
  const t = useT();
  // Without a bus the route answers 503 on every call: no polling then, only a manual retry.
  const { data, meta, error, isLoading, reload } = useQuery(
    'admin/queues',
    (client, signal) => client.admin.queues({ signal }),
    { fallbackData: initial, refreshInterval: initial ? REFRESH_MS : 0, revalidateOnFocus: initial !== undefined },
  );
  const failed = error?.problem ?? (data === undefined ? problem : null);

  const columns = useMemo<DataTableColumn<QueueInfo>[]>(
    () => [
      { id: 'name', header: t('platform.queues.columns.name'), accessor: (row) => row.name, mono: true, hideable: false, width: 220 },
      {
        id: 'depth',
        header: t('platform.queues.columns.depth'),
        accessor: (row) => row.depth,
        cell: (row) => <Value value={row.depth} />,
        align: 'end',
        width: 110,
      },
      {
        id: 'consumers',
        header: t('platform.queues.columns.consumers'),
        accessor: (row) => row.consumers,
        cell: (row) => <Value value={row.consumers} />,
        align: 'end',
        width: 110,
      },
      {
        id: 'oldest_age_sec',
        header: t('platform.queues.columns.oldest'),
        accessor: (row) => row.oldest_age_sec,
        cell: (row) => <Value value={row.oldest_age_sec} unit="duration" />,
        align: 'end',
        width: 140,
      },
      {
        id: 'rate_per_sec',
        header: t('platform.queues.columns.rate'),
        accessor: (row) => row.rate_per_sec,
        cell: (row) => <Value value={row.rate_per_sec} unit="per_sec" />,
        align: 'end',
        width: 110,
      },
      {
        id: 'redelivered',
        header: t('platform.queues.columns.redelivered'),
        accessor: (row) => row.redelivered,
        cell: (row) => <Value value={row.redelivered} />,
        align: 'end',
        width: 130,
      },
      { id: 'detail', header: t('platform.queues.columns.detail'), accessor: (row) => row.detail || null, width: 240 },
    ],
    [t],
  );

  return (
    <>
      <PageHeader title={t('routes.queues.title')} description={t('routes.queues.description')} demo={meta?.demo} />
      {failed && data === undefined ? (
        <ProblemView problem={failed} onRetry={() => void reload()} />
      ) : (
        <DataTable
          aria-label={t('platform.queues.list')}
          columns={columns}
          rows={data ?? NO_QUEUES}
          getRowId={(row) => row.name}
          loading={isLoading}
          emptyTitle={t('platform.queues.empty')}
          emptyDescription={t('platform.queues.emptyText')}
          demo={meta?.demo}
          hideToolbar
        />
      )}
    </>
  );
}
