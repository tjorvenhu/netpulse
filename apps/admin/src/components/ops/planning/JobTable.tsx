'use client';

import { CircleSlash, RefreshCw } from 'lucide-react';
import { useEffect, useMemo, useState, type ReactNode } from 'react';

import type { Envelope, Job, JobListParams } from '@netpulse/api-client';
import { useApiClient, useListTable } from '@netpulse/api-client/react';
import { Button, DataTable, IconButton, Link, TimeAgo, type DataTableColumn } from '@netpulse/ui';

import { ActionDialog } from '@/components/ops/ActionDialog';
import { useCan } from '@/components/shell/session';
import { useT } from '@/i18n/client';

import { isMeasurementType, PAGE_SIZE } from './constants';
import { JobStatusLabel } from './StateLabel';

/** While a job of the list is open, the list asks again this often. */
const OPEN_REFRESH_MS = 15_000;

export interface JobTableProps {
  params: JobListParams;
  initial?: Envelope<Job[]>;
  /** Leaves out the campaign column, e.g. on the page of a campaign. */
  hideCampaign?: boolean;
  toolbar?: ReactNode;
  emptyTitle: string;
  emptyText: ReactNode;
  emptyAction?: ReactNode;
  storageKey: string;
  /** Bumped by the page after it created jobs, to load the list again. */
  version?: number;
}

/** GET /jobs as a table, with cancel for open jobs and a refresh while jobs are open. */
export function JobTable({
  params,
  initial,
  hideCampaign = false,
  toolbar,
  emptyTitle,
  emptyText,
  emptyAction,
  storageKey,
  version = 0,
}: JobTableProps) {
  const t = useT();
  const api = useApiClient();
  const canWrite = useCan('jobs.write');
  const { table, list } = useListTable(
    'admin/jobs',
    (client, request, signal) =>
      client.admin.jobs.list(
        { ...params, ...request, sort: request.sort as JobListParams['sort'] },
        { signal },
      ),
    { initial, params, defaultSort: { id: 'created_at', desc: true }, pageSize: PAGE_SIZE },
  );
  const { reload, rows } = list;
  const [cancel, setCancel] = useState<Job | null>(null);

  useEffect(() => {
    if (version > 0) reload();
  }, [version, reload]);

  const open = rows.some((row) => row.status === 'queued' || row.status === 'leased');
  useEffect(() => {
    if (!open) return undefined;
    const timer = setInterval(() => {
      if (document.visibilityState === 'visible') reload();
    }, OPEN_REFRESH_MS);
    return () => clearInterval(timer);
  }, [open, reload]);

  const columns = useMemo<DataTableColumn<Job>[]>(() => {
    const all: DataTableColumn<Job>[] = [
      {
        id: 'created',
        sortable: true,
        sortKey: 'created_at',
        header: t('opsPlanning.jobs.columns.created'),
        accessor: (row) => row.created_at,
        cell: (row) => <TimeAgo at={row.created_at} />,
        width: 130,
      },
      {
        id: 'status',
        sortable: true,
        header: t('opsPlanning.jobs.columns.status'),
        accessor: (row) => row.status,
        cell: (row) => <JobStatusLabel status={row.status} />,
        width: 140,
      },
      {
        id: 'type',
        sortable: true,
        header: t('opsPlanning.jobs.columns.type'),
        accessor: (row) => row.measurement_type,
        cell: (row) =>
          isMeasurementType(row.measurement_type)
            ? t(`opsPlanning.type.${row.measurement_type}`)
            : row.measurement_type,
        width: 100,
      },
      {
        id: 'node',
        sortable: true,
        header: t('opsPlanning.jobs.columns.node'),
        accessor: (row) => row.node.name,
        cell: (row) => (
          <Link href={`/nodes/${encodeURIComponent(row.node.id)}`} variant="quiet" mono>
            {row.node.name}
          </Link>
        ),
        hideable: false,
        width: 190,
      },
      {
        id: 'target',
        sortable: true,
        header: t('opsPlanning.jobs.columns.target'),
        accessor: (row) => row.target.name,
        cell: (row) => (
          <Link href={`/targets/${encodeURIComponent(row.target.id)}`} variant="quiet">
            {row.target.name}
          </Link>
        ),
        width: 200,
      },
      {
        id: 'campaign',
        header: t('opsPlanning.jobs.columns.campaign'),
        accessor: (row) => row.campaign?.name ?? '',
        cell: (row) =>
          row.campaign ? (
            <Link href={`/campaigns/${encodeURIComponent(row.campaign.id)}`} variant="quiet">
              {row.campaign.name}
            </Link>
          ) : (
            t('common.none')
          ),
        width: 200,
      },
      {
        id: 'ip',
        header: t('opsPlanning.jobs.columns.ipVersion'),
        accessor: (row) => row.ip_version,
        cell: (row) =>
          row.ip_version === 4
            ? t('opsPlanning.ipVersion.v4')
            : row.ip_version === 6
              ? t('opsPlanning.ipVersion.v6')
              : t('opsPlanning.ipVersion.auto'),
        width: 130,
        defaultHidden: true,
      },
      {
        id: 'results',
        sortable: true,
        sortKey: 'results_received',
        header: t('opsPlanning.jobs.columns.results'),
        accessor: (row) => row.results_received,
        cell: (row) =>
          t('opsPlanning.jobs.columns.resultsValue', {
            received: row.results_received,
            repeat: row.repeat,
          }),
        align: 'end',
        width: 110,
      },
      {
        id: 'valid',
        header: t('opsPlanning.jobs.columns.validUntil'),
        accessor: (row) => row.not_after,
        cell: (row) => <TimeAgo at={row.not_after} />,
        width: 130,
        defaultHidden: true,
      },
    ];
    if (canWrite) {
      all.push({
        id: 'actions',
        header: t('opsPlanning.jobs.columns.actions'),
        accessor: () => '',
        cell: (row) =>
          row.status === 'queued' || row.status === 'leased' ? (
            <IconButton
              size="sm"
              label={t('opsPlanning.jobs.cancel')}
              onPress={() => setCancel(row)}
            >
              <CircleSlash />
            </IconButton>
          ) : null,
        align: 'end',
        hideable: false,
        width: 64,
      });
    }
    return hideCampaign ? all.filter((column) => column.id !== 'campaign') : all;
  }, [t, canWrite, hideCampaign]);

  return (
    <>
      <DataTable
        {...table}
        aria-label={t('opsPlanning.jobs.tableLabel')}
        columns={columns}
        getRowId={(row) => row.id}
        storageKey={storageKey}
        toolbar={toolbar}
        toolbarEnd={
          <Button size="sm" variant="ghost" iconStart={<RefreshCw />} onPress={reload}>
            {t('opsPlanning.jobs.refresh')}
          </Button>
        }
        emptyTitle={emptyTitle}
        emptyDescription={emptyText}
        emptyAction={emptyAction}
      />
      {canWrite ? (
        <ActionDialog
          isOpen={cancel !== null}
          onOpenChange={(isOpen) => {
            if (!isOpen) setCancel(null);
          }}
          title={t('opsPlanning.jobs.cancelTitle', { node: cancel?.node.name ?? '' })}
          description={t('opsPlanning.jobs.cancelText')}
          confirmLabel={t('opsPlanning.jobs.cancel')}
          tone="danger"
          successMessage={t('opsPlanning.jobs.cancelled')}
          onConfirm={async () => {
            if (!cancel) return;
            const changed = (await api.admin.jobs.cancel(cancel.id)).data;
            list.update((current) => current.map((row) => (row.id === changed.id ? changed : row)));
          }}
        />
      ) : null}
    </>
  );
}
