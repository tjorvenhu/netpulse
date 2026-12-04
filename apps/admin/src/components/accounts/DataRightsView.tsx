'use client';

import { Ellipsis, Trash2, Undo2 } from 'lucide-react';
import { useMemo, useState } from 'react';

import type { Envelope, MeasurementErasure, PendingAccountDeletion } from '@netpulse/api-client';
import { useApiClient, useListTable } from '@netpulse/api-client/react';
import {
  Banner,
  DataTable,
  FilterBar,
  IconButton,
  Link,
  Menu,
  PageHeader,
  Section,
  TimeAgo,
  useToast,
  Value,
  type DataTableColumn,
  type FilterDefinition,
  type MenuEntry,
} from '@netpulse/ui';

import { useCan } from '@/components/shell/session';
import { useAction } from '@/components/work/useAction';
import workStyles from '@/components/work/work.module.css';
import { useT } from '@/i18n/client';

import styles from './accounts.module.css';
import {
  ERASURE_KINDS,
  ERASURE_STATUSES,
  erasureMark,
  erasureProgress,
  kindParam,
  statusParam,
} from './datarights';
import { Mark } from './parts';

type Translate = ReturnType<typeof useT>;

export interface DataRightsViewProps {
  deletions: Envelope<PendingAccountDeletion[]> | undefined;
  erasures: Envelope<MeasurementErasure[]> | undefined;
}

/** Scheduled account deletions and the requests to delete stored measurements. */
export function DataRightsView({ deletions, erasures }: DataRightsViewProps) {
  const t = useT();
  const canReadErasures = useCan('nodes.read');
  return (
    <>
      <PageHeader
        title={t('routes.dataRights.title')}
        description={t('routes.dataRights.description')}
      />
      <Section title={t('dataRights.deletions.title')} description={t('dataRights.deletions.text')}>
        <Deletions initial={deletions} />
      </Section>
      <Section title={t('dataRights.erasures.title')} description={t('dataRights.erasures.text')}>
        {canReadErasures ? (
          <Erasures initial={erasures} />
        ) : (
          <Banner tone="info">{t('dataRights.erasures.noPermission')}</Banner>
        )}
      </Section>
    </>
  );
}

function nameOf(t: Translate, row: PendingAccountDeletion): string {
  return row.display_name || row.email || t('accounts.noName');
}

function Deletions({ initial }: { initial: Envelope<PendingAccountDeletion[]> | undefined }) {
  const t = useT();
  const api = useApiClient();
  const act = useAction();
  const toast = useToast();
  const canWrite = useCan('users.write');
  const { table, list } = useListTable(
    'admin/account-deletions',
    (client, _request, signal) => client.admin.dataRights.deletions({ signal }),
    { initial },
  );
  const { reload } = list;

  const columns = useMemo<DataTableColumn<PendingAccountDeletion>[]>(() => {
    const menu = (row: PendingAccountDeletion): MenuEntry[] => {
      const name = nameOf(t, row);
      return [
        {
          id: 'cancel',
          label: t('dataRights.deletions.cancel'),
          icon: <Undo2 aria-hidden="true" />,
          onAction: () =>
            void (async () => {
              const result = await act(() => api.admin.dataRights.cancelDeletion(row.user_id), {
                confirm: {
                  title: t('dataRights.deletions.cancelTitle', { name }),
                  description: t('dataRights.deletions.cancelText'),
                  confirmLabel: t('dataRights.deletions.cancel'),
                },
                success: t('dataRights.deletions.cancelled'),
                failure: t('dataRights.deletions.failed'),
              });
              if (result.ok) reload();
            })(),
        },
        { type: 'separator', id: 's1' },
        {
          id: 'execute',
          label: t('dataRights.deletions.execute'),
          icon: <Trash2 aria-hidden="true" />,
          danger: true,
          onAction: () =>
            void (async () => {
              const result = await act(() => api.admin.dataRights.executeDeletion(row.user_id), {
                confirm: {
                  title: t('dataRights.deletions.executeTitle', { name }),
                  description: t('dataRights.deletions.executeText'),
                  confirmLabel: t('dataRights.deletions.execute'),
                  tone: 'danger',
                },
                failure: t('dataRights.deletions.failed'),
              });
              if (!result.ok) return;
              const done = result.envelope.data;
              toast.ok(
                t('dataRights.deletions.executed'),
                t('dataRights.deletions.executedDetail', {
                  retired: done.nodes_retired,
                  erasures: done.measurement_erasures,
                }),
              );
              reload();
            })(),
        },
      ];
    };
    const out: DataTableColumn<PendingAccountDeletion>[] = [
      {
        id: 'account',
        header: t('dataRights.deletions.columns.account'),
        accessor: (row) => row.display_name,
        cell: (row) =>
          row.display_name || <span className={workStyles.quiet}>{t('accounts.noName')}</span>,
        hideable: false,
        width: 200,
      },
      {
        id: 'email',
        header: t('dataRights.deletions.columns.email'),
        accessor: (row) => row.email,
        width: 240,
      },
      {
        id: 'requested_at',
        header: t('dataRights.deletions.columns.requested'),
        accessor: (row) => row.requested_at,
        cell: (row) => <TimeAgo at={row.requested_at} />,
        width: 140,
      },
      {
        id: 'scheduled_at',
        header: t('dataRights.deletions.columns.scheduled'),
        accessor: (row) => row.scheduled_at,
        cell: (row) => (
          <span className={styles.mark}>
            <Mark kind="pending" label={t('dataRights.users.marker')} />
            <TimeAgo at={row.scheduled_at} />
          </span>
        ),
        width: 240,
      },
      {
        id: 'nodes',
        header: t('dataRights.deletions.columns.nodes'),
        accessor: (row) => row.nodes_paused,
        cell: (row) =>
          t('dataRights.deletions.nodesValue', {
            paused: row.nodes_paused,
            owned: row.owned_nodes,
          }),
        align: 'end',
        width: 140,
      },
      {
        id: 'erase',
        header: t('dataRights.deletions.columns.erase'),
        accessor: (row) => row.erase_measurements,
        cell: (row) =>
          row.erase_measurements ? (
            <Mark kind="warn" label={t('dataRights.deletions.eraseYes')} />
          ) : (
            <Mark kind="off" label={t('dataRights.deletions.eraseNo')} />
          ),
        width: 140,
      },
    ];
    if (canWrite) {
      out.push({
        id: 'actions',
        header: t('work.actions'),
        hideable: false,
        resizable: false,
        width: 64,
        cell: (row) => (
          <Menu
            aria-label={t('dataRights.deletions.actions', { name: nameOf(t, row) })}
            items={menu(row)}
            trigger={
              <IconButton
                label={t('dataRights.deletions.actions', { name: nameOf(t, row) })}
                size="sm"
              >
                <Ellipsis />
              </IconButton>
            }
          />
        ),
      });
    }
    return out;
  }, [t, act, api, toast, reload, canWrite]);

  return (
    <DataTable
      {...table}
      aria-label={t('dataRights.deletions.list')}
      columns={columns}
      getRowId={(row) => row.user_id}
      storageKey="admin.dataRights.deletions"
      emptyTitle={t('dataRights.deletions.empty')}
    />
  );
}

function Erasures({ initial }: { initial: Envelope<MeasurementErasure[]> | undefined }) {
  const t = useT();
  const [filters, setFilters] = useState<Record<string, string[]>>({});
  const params = useMemo(
    () => ({ kind: kindParam(filters.kind), status: statusParam(filters.status) }),
    [filters],
  );
  const { table } = useListTable(
    'admin/erasures',
    (client, request, signal) =>
      client.admin.dataRights.erasures(
        { ...params, cursor: request.cursor ?? undefined, limit: request.limit },
        { signal },
      ),
    { initial, params },
  );

  const filterDefs = useMemo<FilterDefinition[]>(
    () => [
      {
        id: 'kind',
        label: t('dataRights.erasures.filters.kind'),
        multiple: false,
        options: ERASURE_KINDS.map((id) => ({ id, label: t(`dataRights.erasures.kind.${id}`) })),
      },
      {
        id: 'status',
        label: t('dataRights.erasures.filters.status'),
        options: ERASURE_STATUSES.map((id) => ({
          id,
          label: t(`dataRights.erasures.status.${id}`),
        })),
      },
    ],
    [t],
  );

  const columns = useMemo<DataTableColumn<MeasurementErasure>[]>(() => {
    const label = (group: 'kind' | 'status' | 'origin', value: string) =>
      t.dynamic(`dataRights.erasures.${group}.${value}`, undefined, value);
    return [
      {
        id: 'subject',
        header: t('dataRights.erasures.columns.subject'),
        accessor: (row) => row.node_id ?? row.scope_value,
        cell: (row) =>
          row.node_id ? (
            <Link href={`/nodes/${encodeURIComponent(row.node_id)}`} variant="quiet" mono>
              {row.node_id}
            </Link>
          ) : (
            <span className={styles.person}>
              <span className="np-mono">
                {t.dynamic(
                  `opsTargets.blocklist.kind.${row.scope_kind}`,
                  undefined,
                  row.scope_kind,
                )}{' '}
                {row.scope_value}
              </span>
              <span className={styles.secondary}>
                {t('dataRights.erasures.targets', { count: row.targets })}
              </span>
            </span>
          ),
        hideable: false,
        width: 300,
      },
      {
        id: 'kind',
        header: t('dataRights.erasures.columns.kind'),
        accessor: (row) => label('kind', row.kind),
        width: 100,
      },
      {
        id: 'origin',
        header: t('dataRights.erasures.columns.origin'),
        accessor: (row) => label('origin', row.origin),
        width: 150,
      },
      {
        id: 'status',
        header: t('dataRights.erasures.columns.status'),
        accessor: (row) => row.status,
        cell: (row) => <Mark kind={erasureMark(row.status)} label={label('status', row.status)} />,
        width: 150,
      },
      {
        id: 'tables',
        header: t('dataRights.erasures.columns.tables'),
        accessor: (row) => erasureProgress(row).done,
        cell: (row) => {
          const { done, total } = erasureProgress(row);
          return t('dataRights.erasures.tablesValue', { done, total });
        },
        align: 'end',
        width: 140,
      },
      {
        id: 'rows_deleted',
        header: t('dataRights.erasures.columns.rows'),
        accessor: (row) => row.rows_deleted,
        cell: (row) => <Value value={row.rows_deleted} />,
        align: 'end',
        width: 130,
      },
      {
        id: 'attempts',
        header: t('dataRights.erasures.columns.attempts'),
        accessor: (row) => row.attempts,
        align: 'end',
        width: 100,
      },
      {
        id: 'last_error',
        header: t('dataRights.erasures.columns.error'),
        accessor: (row) => row.last_error,
        cell: (row) =>
          row.last_error ? (
            <span className="np-mono" title={row.last_error}>
              {row.last_error}
            </span>
          ) : (
            <span className={workStyles.quiet}>{t('dataRights.erasures.noError')}</span>
          ),
        width: 260,
      },
      {
        id: 'cutoff',
        header: t('dataRights.erasures.columns.cutoff'),
        accessor: (row) => row.cutoff,
        cell: (row) =>
          row.cutoff ? (
            <TimeAgo at={row.cutoff} />
          ) : (
            <span className={workStyles.quiet}>{t('dataRights.erasures.allRows')}</span>
          ),
        width: 140,
        defaultHidden: true,
      },
      {
        id: 'created_at',
        header: t('dataRights.erasures.columns.created'),
        accessor: (row) => row.created_at,
        cell: (row) => <TimeAgo at={row.created_at} />,
        width: 140,
      },
      {
        id: 'finished_at',
        header: t('dataRights.erasures.columns.finished'),
        accessor: (row) => row.finished_at,
        cell: (row) =>
          row.finished_at ? (
            <TimeAgo at={row.finished_at} />
          ) : (
            <span className={workStyles.quiet}>{t('dataRights.erasures.notFinished')}</span>
          ),
        width: 150,
      },
    ];
  }, [t]);

  const filtered = Object.keys(filters).length > 0;

  return (
    <DataTable
      {...table}
      aria-label={t('dataRights.erasures.list')}
      columns={columns}
      getRowId={(row) => row.id}
      storageKey="admin.dataRights.erasures"
      emptyTitle={
        filtered ? t('dataRights.erasures.emptyFiltered') : t('dataRights.erasures.empty')
      }
      toolbar={
        <FilterBar
          filters={filterDefs}
          value={filters}
          onChange={(next) =>
            setFilters(
              Object.fromEntries(Object.entries(next).filter(([, values]) => values.length > 0)),
            )
          }
        />
      }
    />
  );
}
