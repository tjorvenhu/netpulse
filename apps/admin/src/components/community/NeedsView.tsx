'use client';

import { useMemo, useState } from 'react';

import type { AdminCoverageNeed, AdminNeedListParams, Envelope } from '@netpulse/api-client';
import { useListTable } from '@netpulse/api-client/react';
import { useSharedT } from '@netpulse/i18n/react';
import {
  AsnLabel,
  CountryLabel,
  DataTable,
  FilterBar,
  NeedLevel,
  Tag,
  TimeAgo,
  Value,
  type DataTableColumn,
  type FilterDefinition,
} from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './community.module.css';
import { NEED_STATUSES } from './labels';

export interface NeedsViewProps {
  initial: Envelope<AdminCoverageNeed[]>;
}

/** Open and met coverage needs with pledges. The API filters by state only and sorts on request. */
export function NeedsView({ initial }: NeedsViewProps) {
  const t = useT();
  const shared = useSharedT();
  const [filters, setFilters] = useState<Record<string, string[]>>({});
  const status = filters.status?.[0];
  const params = useMemo<{ status?: 'open' | 'closed' }>(
    () => (status === 'open' || status === 'closed' ? { status } : {}),
    [status],
  );
  const { table } = useListTable(
    'admin/community/needs',
    (api, request, signal) =>
      api.admin.community.needs(
        { ...params, cursor: request.cursor, limit: request.limit, sort: request.sort as AdminNeedListParams['sort'] },
        { signal },
      ),
    // Without a sort the API lists open needs first, then by priority: no single column.
    { initial, params, defaultSort: null },
  );

  const filterDefs = useMemo<FilterDefinition[]>(
    () => [
      {
        id: 'status',
        label: t('community.needs.statusFilter'),
        multiple: false,
        options: NEED_STATUSES.map((id) => ({ id, label: t.dynamic(`community.needs.statusValue.${id}`, undefined, id) })),
      },
    ],
    [t],
  );

  const columns = useMemo<DataTableColumn<AdminCoverageNeed>[]>(
    () => [
      {
        id: 'scope',
        header: t('community.needs.scope'),
        cell: (row) => (
          <span className={styles.line}>
            <Tag size="sm">{t.dynamic(`community.needs.scopeType.${row.scope_type}`, undefined, row.scope_type)}</Tag>
            {row.scope_type === 'asn' ? <AsnLabel asn={row.asn} name={row.as_name || null} /> : <CountryLabel code={row.country} />}
            {row.scope_type === 'region' && row.region_name ? <span>{row.region_name}</span> : null}
            {row.scope_type === 'access_type' && row.network_type ? (
              <span>{shared.dynamic(`state.networkType.${row.network_type}`, undefined, row.network_type)}</span>
            ) : null}
          </span>
        ),
        width: 300,
      },
      { id: 'level', header: t('community.needs.level'), cell: (row) => <NeedLevel level={row.level} />, sortable: true, width: 150 },
      {
        id: 'reason',
        header: t('community.needs.reason'),
        accessor: (row) => shared.dynamic(`state.needReason.${row.reason_code}`, undefined, row.reason_code),
        width: 220,
      },
      {
        id: 'nodes',
        header: t('community.needs.nodes'),
        accessor: (row) => t('community.needs.nodesValue', { current: row.nodes_current, wanted: row.nodes_wanted }),
        align: 'end',
        sortable: true,
        sortKey: 'nodes_current',
        width: 100,
      },
      {
        id: 'pledges',
        header: t('community.needs.pledges'),
        cell: (row) => <Value value={row.pledges} unit="integer" />,
        align: 'end',
        width: 90,
      },
      {
        id: 'priority',
        header: t('community.needs.priority'),
        cell: (row) => <Value value={row.priority} unit="integer" />,
        align: 'end',
        sortable: true,
        width: 90,
      },
      {
        id: 'status',
        header: t('community.needs.status'),
        cell: (row) => (
          <Tag tone={row.status === 'open' ? 'warn' : 'neutral'}>
            {t.dynamic(`community.needs.statusValue.${row.status}`, undefined, row.status)}
          </Tag>
        ),
        sortable: true,
        width: 100,
      },
      {
        id: 'opened',
        header: t('community.needs.opened'),
        cell: (row) => <TimeAgo at={row.opened_at} />,
        sortable: true,
        sortKey: 'opened_at',
        width: 130,
      },
      {
        id: 'closed',
        header: t('community.needs.closed'),
        cell: (row) => <TimeAgo at={row.closed_at} emptyLabel={t('community.needs.notMet')} />,
        sortable: true,
        sortKey: 'closed_at',
        width: 130,
      },
      { id: 'scope_key', header: t('community.needs.key'), accessor: (row) => row.scope_key, mono: true, sortable: true, width: 200, defaultHidden: true },
      { id: 'origin', header: t('community.needs.origin'), accessor: (row) => row.origin, mono: true, width: 150, defaultHidden: true },
    ],
    [t, shared],
  );

  return (
    <DataTable
      {...table}
      aria-label={t('community.needs.tableLabel')}
      columns={columns}
      getRowId={(row) => row.id}
      storageKey="admin.community.needs"
      emptyTitle={t('community.needs.empty')}
      toolbar={<FilterBar filters={filterDefs} value={filters} onChange={setFilters} />}
    />
  );
}
