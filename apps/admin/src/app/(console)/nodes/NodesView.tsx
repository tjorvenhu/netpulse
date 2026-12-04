'use client';

import { Download, Ellipsis, Pause, Play } from 'lucide-react';
import { useRouter } from 'next/navigation';
import { useCallback, useEffect, useMemo, useState } from 'react';

import {
  toApiError,
  type AdminNode,
  type Envelope,
  type NodeAction,
  type NodeStatus,
  type SavedViewState,
} from '@netpulse/api-client';
import { useApiClient, useListTable, useStream } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import {
  AsnLabel,
  Button,
  ConfirmDialog,
  CountryLabel,
  DataTable,
  downloadText,
  FilterBar,
  Freshness,
  Link,
  Menu,
  NodeStatusMark,
  NodeStatusText,
  PageHeader,
  PulseMark,
  Tag,
  TimeAgo,
  useToast,
  Value,
  type DataTableColumn,
  type FilterDefinition,
  type MenuEntry,
} from '@netpulse/ui';

import { useCan } from '@/components/shell/session';
import { useT } from '@/i18n/client';

import styles from './nodes.module.css';
import { useTablePrefs } from './table-prefs';
import {
  cleanFilters,
  DEFAULT_SORT,
  formatSort,
  PAGE_SIZE,
  parseSort,
  toListParams,
  writeUrlState,
  type NodeFilters,
  type UrlState,
} from './view-state';
import { SavedViews } from './SavedViews';

const NODE_STATUSES: NodeStatus[] = [
  'online',
  'degraded',
  'offline',
  'pending',
  'maintenance',
  'updating',
  'quarantined',
  'revoked',
  'retired',
];
const HEALTH = ['ok', 'measurements_failing', 'overloaded', 'stale_config', 'suspicious', 'unknown'] as const;
const OWNERSHIP = ['platform', 'community', 'enterprise'] as const;
const ROLES = ['probe', 'anchor'] as const;
const TRUST = ['trusted', 'reduced', 'pending', 'quarantined', 'revoked'] as const;
const NETWORK_TYPES = ['DC', 'RES', 'MOB', 'ENT', 'EDU', 'UNK'] as const;

type BulkKind = 'pause' | 'resume' | 'maintenanceOn' | 'maintenanceOff' | 'quarantine' | 'refreshPlan';

const NO_VISIBILITY: Record<string, boolean> = Object.freeze({}) as Record<string, boolean>;
const NO_IDS: string[] = [];
const BYTES_PER_MB = 1024 * 1024;

function textOrNull(value: string | null | undefined): string | null {
  return value ? value : null;
}

function bulkBody(kind: BulkKind, reason: string): NodeAction {
  switch (kind) {
    case 'pause':
      return { action: 'pause', reason };
    case 'resume':
      return { action: 'resume' };
    case 'maintenanceOn':
      return { action: 'maintenance', enabled: true };
    case 'maintenanceOff':
      return { action: 'maintenance', enabled: false };
    case 'quarantine':
      return { action: 'quarantine', reason };
    case 'refreshPlan':
      return { action: 'refresh_plan' };
  }
}

export interface NodesViewProps {
  initial: Envelope<AdminNode[]>;
  initialState: UrlState;
  /** ISO codes for the country filter. Empty when the list could not be loaded. */
  countries: string[];
  /** Agent versions for the version filter. Empty when they could not be loaded. */
  versions: string[];
}

export function NodesView({ initial, initialState, countries, versions }: NodesViewProps) {
  const t = useT();
  const fmt = useFormatters();
  const toast = useToast();
  const router = useRouter();
  const api = useApiClient();
  const canWrite = useCan('nodes.write');

  // Search, filters, sort: in the URL, in saved views, in the request.

  const [q, setQ] = useState(initialState.q);
  const [filters, setFilters] = useState<NodeFilters>(initialState.filters);
  const params = useMemo(() => toListParams(q, filters), [q, filters]);

  const { table, list, sort } = useListTable(
    'admin/nodes',
    (client, request, signal) => client.admin.nodes.list({ ...params, ...request }, { signal }),
    { initial, params, defaultSort: initialState.sort, pageSize: PAGE_SIZE },
  );
  const { onSortChange } = table;
  const { update: patchRows, reload } = list;

  useEffect(() => {
    const search = writeUrlState({ q, filters, sort });
    if (window.location.search === search) return;
    window.history.replaceState(window.history.state, '', `${window.location.pathname}${search}`);
  }, [q, filters, sort]);

  // Selection is cleared whenever the set of rows changes meaning.

  const [selected, setSelected] = useState<string[]>(NO_IDS);

  const changeSearch = useCallback((next: string) => {
    setQ(next.trim());
    setSelected(NO_IDS);
  }, []);
  const changeFilters = useCallback((next: NodeFilters) => {
    setFilters(cleanFilters(next));
    setSelected(NO_IDS);
  }, []);

  // Visible columns and density: kept by the page, so a saved view can set them.

  const [prefs, updatePrefs] = useTablePrefs();

  // Live updates of the loaded rows.

  const streamState = useStream('admin', (event) => {
    if (event.event !== 'node') return;
    const patch = event.data;
    patchRows((rows) => {
      const index = rows.findIndex((row) => row.id === patch.id);
      const row = rows[index];
      if (!row) return rows;
      const next = rows.slice();
      next[index] = { ...row, status: patch.status, health: patch.health, last_heartbeat_at: patch.last_heartbeat_at };
      return next;
    });
  });

  // Columns.

  const columns = useMemo<DataTableColumn<AdminNode>[]>(
    () => [
      {
        id: 'status',
        header: t('nodes.columns.status'),
        accessor: (row) => row.status,
        cell: (row) => <NodeStatusText status={row.status} size="sm" />,
        sortable: true,
        width: 140,
      },
      {
        id: 'name',
        header: t('nodes.columns.name'),
        accessor: (row) => row.name,
        cell: (row) => (
          <Link href={`/nodes/${encodeURIComponent(row.id)}`} variant="quiet" mono>
            {row.name}
          </Link>
        ),
        sortable: true,
        hideable: false,
        width: 210,
      },
      {
        id: 'display_name',
        header: t('nodes.columns.displayName'),
        accessor: (row) => textOrNull(row.display_name),
        sortable: true,
        width: 200,
        defaultHidden: true,
      },
      {
        id: 'health',
        header: t('nodes.columns.health'),
        accessor: (row) => row.health,
        cell: (row) => (
          <span className={row.health === 'ok' ? styles.quiet : undefined}>{t(`state.health.${row.health}`)}</span>
        ),
        sortable: true,
        width: 170,
      },
      {
        id: 'country',
        header: t('nodes.columns.country'),
        accessor: (row) => row.country,
        cell: (row) => <CountryLabel code={row.country} />,
        sortable: true,
        width: 170,
      },
      {
        id: 'region_name',
        header: t('nodes.columns.region'),
        accessor: (row) => textOrNull(row.region_name),
        sortable: true,
        width: 160,
        defaultHidden: true,
      },
      {
        id: 'asn',
        header: t('nodes.columns.asn'),
        accessor: (row) => row.asn,
        cell: (row) => <AsnLabel asn={row.asn} name={textOrNull(row.as_name)} />,
        sortable: true,
        width: 240,
      },
      {
        id: 'isp',
        header: t('nodes.columns.isp'),
        accessor: (row) => textOrNull(row.isp),
        sortable: true,
        width: 200,
        defaultHidden: true,
      },
      {
        id: 'network_type',
        header: t('nodes.columns.networkType'),
        accessor: (row) => row.network_type,
        cell: (row) => (
          <Tag mono size="sm" title={t(`state.networkType.${row.network_type}`)}>
            {row.network_type}
          </Tag>
        ),
        sortable: true,
        width: 80,
      },
      {
        id: 'ownership',
        header: t('nodes.columns.ownership'),
        accessor: (row) => row.ownership,
        cell: (row) => t(`state.ownership.${row.ownership}`),
        sortable: true,
        width: 120,
        defaultHidden: true,
      },
      {
        id: 'owner',
        header: t('nodes.columns.owner'),
        accessor: (row) => row.owner?.label ?? null,
        width: 180,
        defaultHidden: true,
      },
      {
        id: 'role',
        header: t('nodes.columns.role'),
        accessor: (row) => row.role,
        cell: (row) => t(`nodes.role.${row.role}`),
        sortable: true,
        width: 100,
        defaultHidden: true,
      },
      {
        id: 'agent_version',
        header: t('nodes.columns.version'),
        accessor: (row) => textOrNull(row.agent_version),
        mono: true,
        sortable: true,
        width: 110,
      },
      {
        id: 'agent_os',
        header: t('nodes.columns.os'),
        accessor: (row) => textOrNull(row.agent_os),
        sortable: true,
        width: 160,
        defaultHidden: true,
      },
      {
        id: 'agent_arch',
        header: t('nodes.columns.arch'),
        accessor: (row) => textOrNull(row.agent_arch),
        mono: true,
        sortable: true,
        width: 100,
        defaultHidden: true,
      },
      {
        id: 'ipv4',
        header: t('nodes.columns.ipv4'),
        accessor: (row) => row.ipv4,
        mono: true,
        width: 140,
        defaultHidden: true,
      },
      {
        id: 'ipv6',
        header: t('nodes.columns.ipv6'),
        accessor: (row) => row.ipv6,
        mono: true,
        width: 220,
        defaultHidden: true,
      },
      {
        id: 'last_heartbeat_at',
        header: t('nodes.columns.heartbeat'),
        accessor: (row) => row.last_heartbeat_at,
        cell: (row) => <TimeAgo at={row.last_heartbeat_at} />,
        sortable: true,
        width: 140,
      },
      {
        id: 'uptime_sec',
        header: t('nodes.columns.uptime'),
        accessor: (row) => row.live.uptime_sec,
        cell: (row) => <Value value={row.live.uptime_sec} unit="duration" />,
        align: 'end',
        sortable: true,
        width: 120,
        defaultHidden: true,
      },
      {
        id: 'measurements_per_min',
        header: t('nodes.columns.rate'),
        accessor: (row) => row.live.measurements_per_min,
        cell: (row) => <Value value={row.live.measurements_per_min} unit="decimal" />,
        align: 'end',
        sortable: true,
        width: 100,
      },
      {
        id: 'error_rate',
        header: t('nodes.columns.errorRate'),
        accessor: (row) => row.live.error_rate,
        cell: (row) => <Value value={row.live.error_rate} unit="ratio" />,
        align: 'end',
        sortable: true,
        width: 110,
      },
      {
        id: 'cpu_percent',
        header: t('nodes.columns.cpu'),
        accessor: (row) => row.live.cpu_percent,
        cell: (row) => <Value value={row.live.cpu_percent} unit="percent" />,
        align: 'end',
        sortable: true,
        width: 90,
        defaultHidden: true,
      },
      {
        id: 'memory_rss_mb',
        header: t('nodes.columns.memory'),
        accessor: (row) => row.live.memory_rss_mb,
        cell: (row) => (
          <Value value={row.live.memory_rss_mb === null ? null : row.live.memory_rss_mb * BYTES_PER_MB} unit="bytes" />
        ),
        align: 'end',
        sortable: true,
        width: 110,
        defaultHidden: true,
      },
      {
        id: 'traffic_bytes_day',
        header: t('nodes.columns.traffic'),
        accessor: (row) => row.live.traffic_bytes_day,
        cell: (row) => <Value value={row.live.traffic_bytes_day} unit="bytes" />,
        align: 'end',
        sortable: true,
        width: 140,
        defaultHidden: true,
      },
      {
        id: 'trust_score',
        header: t('nodes.columns.trustScore'),
        accessor: (row) => row.trust_score,
        cell: (row) => <Value value={row.trust_score} unit="integer" />,
        align: 'end',
        sortable: true,
        width: 120,
        defaultHidden: true,
      },
      {
        id: 'trust_level',
        header: t('nodes.columns.trust'),
        accessor: (row) => row.trust_level,
        cell: (row) => t(`state.trust.${row.trust_level}`),
        sortable: true,
        width: 120,
        defaultHidden: true,
      },
      {
        id: 'tags',
        header: t('nodes.columns.tags'),
        accessor: (row) => row.tags.join(' '),
        cell: (row) =>
          row.tags.length === 0 ? (
            <span className={styles.quiet}>{t('common.none')}</span>
          ) : (
            <span className={styles.tags}>
              {row.tags.map((tag) => (
                <Tag key={tag} size="sm" mono>
                  {tag}
                </Tag>
              ))}
            </span>
          ),
        width: 220,
        defaultHidden: true,
      },
    ],
    [t],
  );

  const visibility = prefs.visibility ?? NO_VISIBILITY;

  const changeVisibility = useCallback(
    (resolved: Record<string, boolean>) => {
      const chosen: Record<string, boolean> = {};
      for (const column of columns) {
        const visible = resolved[column.id];
        if (visible !== undefined && visible !== !column.defaultHidden) chosen[column.id] = visible;
      }
      updatePrefs((previous) => ({ ...previous, visibility: chosen }));
    },
    [columns, updatePrefs],
  );
  const changeDense = useCallback(
    (dense: boolean) => updatePrefs((previous) => ({ ...previous, dense })),
    [updatePrefs],
  );

  // Filters.

  const asnFromUrl = initialState.filters.asn;
  const filterDefs = useMemo<FilterDefinition[]>(() => {
    const defs: FilterDefinition[] = [
      {
        id: 'status',
        label: t('nodes.filters.status'),
        options: NODE_STATUSES.map((status) => ({
          id: status,
          label: t(`state.node.${status}`),
          icon: <NodeStatusMark status={status} size="sm" />,
        })),
      },
      {
        id: 'health',
        label: t('nodes.filters.health'),
        options: HEALTH.map((health) => ({ id: health, label: t(`state.health.${health}`) })),
      },
      {
        id: 'ownership',
        label: t('nodes.filters.ownership'),
        options: OWNERSHIP.map((value) => ({ id: value, label: t(`state.ownership.${value}`) })),
      },
      {
        id: 'role',
        label: t('nodes.filters.role'),
        options: ROLES.map((role) => ({ id: role, label: t(`nodes.role.${role}`) })),
      },
      {
        id: 'trust_level',
        label: t('nodes.filters.trust'),
        options: TRUST.map((level) => ({ id: level, label: t(`state.trust.${level}`) })),
      },
      {
        id: 'network_type',
        label: t('nodes.filters.networkType'),
        options: NETWORK_TYPES.map((type) => ({ id: type, label: `${type} ${t(`state.networkType.${type}`)}` })),
      },
      {
        id: 'ipv6',
        label: t('nodes.filters.ipv6'),
        multiple: false,
        options: [
          { id: 'true', label: t('nodes.filters.ipv6Yes') },
          { id: 'false', label: t('nodes.filters.ipv6No') },
        ],
      },
    ];
    if (countries.length > 0) {
      defs.push({
        id: 'country',
        label: t('nodes.filters.country'),
        options: countries
          .map((code) => ({ id: code, label: `${code} ${fmt.countryName(code)}` }))
          .sort((a, b) => a.label.localeCompare(b.label, fmt.locale)),
      });
    }
    if (versions.length > 0) {
      defs.push({
        id: 'version',
        label: t('nodes.filters.version'),
        options: versions.map((version) => ({ id: version, label: version })),
      });
    }
    // A link from the search can name networks. They have no list of their own here.
    if (asnFromUrl && asnFromUrl.length > 0) {
      defs.push({
        id: 'asn',
        label: t('nodes.columns.asn'),
        options: asnFromUrl.map((asn) => ({ id: asn, label: `AS${asn}` })),
      });
    }
    return defs;
  }, [t, fmt, countries, versions, asnFromUrl]);

  const filtered = q !== '' || Object.keys(filters).length > 0;
  const clearFilters = useCallback(() => {
    setQ('');
    setFilters({});
    setSelected(NO_IDS);
  }, []);

  // Saved views.

  const currentState = useCallback((): SavedViewState => {
    const state: SavedViewState = {
      filters,
      columns: columns
        .filter((column) => column.hideable === false || (visibility[column.id] ?? !column.defaultHidden))
        .map((column) => column.id),
      dense: prefs.dense ?? false,
    };
    const sortParam = formatSort(sort);
    if (q) state.q = q;
    if (sortParam) state.sort = sortParam;
    return state;
  }, [q, filters, sort, columns, visibility, prefs.dense]);

  const applyState = useCallback(
    (state: SavedViewState | null) => {
      setQ(state?.q ?? '');
      setFilters(cleanFilters(state?.filters));
      setSelected(NO_IDS);
      onSortChange(parseSort(state?.sort) ?? DEFAULT_SORT);
      const shown = state?.columns;
      const chosen: Record<string, boolean> = {};
      if (shown && shown.length > 0) {
        for (const column of columns) {
          const visible = shown.includes(column.id);
          if (visible !== !column.defaultHidden) chosen[column.id] = visible;
        }
      }
      updatePrefs((previous) => ({ visibility: chosen, dense: state?.dense ?? previous.dense ?? false }));
    },
    [columns, onSortChange, updatePrefs],
  );

  // Export.

  const [exporting, setExporting] = useState(false);
  const exportCsv = async () => {
    setExporting(true);
    try {
      const text = await api.admin.nodes.exportCsv({ ...params, sort: formatSort(sort) });
      const day = new Date().toISOString().slice(0, 10);
      downloadText(`nodes-${day}.csv`, text);
      toast.ok(t('nodes.exported'));
    } catch (error) {
      toast.error(t('nodes.exportFailed'), toApiError(error).problem.detail);
    } finally {
      setExporting(false);
    }
  };

  // Bulk actions.

  const [bulk, setBulk] = useState<{ kind: BulkKind; ids: string[] } | null>(null);
  const [bulkOpen, setBulkOpen] = useState(false);
  const [bulkError, setBulkError] = useState<string | null>(null);

  const askBulk = useCallback((kind: BulkKind, ids: string[]) => {
    setBulk({ kind, ids });
    setBulkError(null);
    setBulkOpen(true);
  }, []);

  const runBulk = async () => {
    if (!bulk) return;
    setBulkError(null);
    try {
      const envelope = await api.admin.nodes.bulk({ ids: bulk.ids, action: bulkBody(bulk.kind, t('nodes.bulk.reason')) });
      const { succeeded, failed } = envelope.data;
      if (failed.length === 0) {
        toast.ok(t('nodes.bulk.done', { count: succeeded.length }));
      } else if (succeeded.length === 0) {
        toast.error(t('nodes.bulk.failed'), failed[0]?.detail);
      } else {
        toast.show({
          tone: 'warn',
          title: t('nodes.bulk.partial', { succeeded: succeeded.length, failed: failed.length }),
          description: failed[0]?.detail,
        });
      }
      setSelected(failed.map((entry) => entry.id));
      reload();
    } catch (error) {
      const problem = toApiError(error).problem;
      setBulkError(problem.detail || t('nodes.bulk.failed'));
      throw error;
    }
  };

  const bulkActions = useCallback(
    (ids: string[]) => {
      const more: MenuEntry[] = [
        { id: 'maintenanceOn', label: t('nodes.bulk.maintenanceOn') },
        { id: 'maintenanceOff', label: t('nodes.bulk.maintenanceOff') },
        { id: 'refreshPlan', label: t('nodes.bulk.refreshPlan') },
        { type: 'separator', id: 'separator' },
        { id: 'quarantine', label: t('nodes.bulk.quarantine'), danger: true },
      ];
      return (
        <>
          <Button variant="ghost" size="sm" iconStart={<Pause />} onPress={() => askBulk('pause', ids)}>
            {t('nodes.bulk.pause')}
          </Button>
          <Button variant="ghost" size="sm" iconStart={<Play />} onPress={() => askBulk('resume', ids)}>
            {t('nodes.bulk.resume')}
          </Button>
          <Menu
            aria-label={t('nodes.bulk.more')}
            trigger={
              <Button variant="ghost" size="sm" iconStart={<Ellipsis />}>
                {t('nodes.bulk.more')}
              </Button>
            }
            items={more}
            onAction={(id) => askBulk(id as BulkKind, ids)}
          />
        </>
      );
    },
    [t, askBulk],
  );

  const bulkLabel = bulk ? t(`nodes.bulk.${bulk.kind}`) : '';

  return (
    <>
      <PageHeader
        title={t('routes.nodes.title')}
        description={t('routes.nodes.description')}
        demo={list.meta?.demo}
        meta={<Freshness freshness={list.meta?.freshness} />}
        actions={
          <>
            <SavedViews currentState={currentState} onApply={applyState} />
            <Button iconStart={<Download />} loading={exporting} onPress={() => void exportCsv()}>
              {t('nodes.export')}
            </Button>
          </>
        }
      />
      <DataTable
        {...table}
        aria-label={t('nodes.tableLabel')}
        columns={columns}
        getRowId={(row) => row.id}
        storageKey="admin.nodes"
        columnVisibility={visibility}
        onColumnVisibilityChange={changeVisibility}
        dense={prefs.dense ?? false}
        onDenseChange={changeDense}
        selectable={canWrite}
        selectedIds={selected}
        onSelectionChange={setSelected}
        bulkActions={canWrite ? bulkActions : undefined}
        onRowAction={(row) => router.push(`/nodes/${encodeURIComponent(row.id)}`)}
        toolbar={
          <FilterBar
            filters={filterDefs}
            value={filters}
            onChange={changeFilters}
            search={q}
            onSearchChange={changeSearch}
            searchPlaceholder={t('nodes.search')}
          />
        }
        toolbarEnd={
          streamState === 'open' ? (
            <span className={styles.live}>
              <PulseMark size={14} />
              {t('nodes.live')}
            </span>
          ) : null
        }
        emptyTitle={t('nodes.emptyTitle')}
        emptyDescription={filtered ? t('nodes.emptyFiltered') : t('nodes.emptyText')}
        emptyAction={
          filtered ? (
            <Button size="sm" onPress={clearFilters}>
              {t('ui.empty.clearFilters')}
            </Button>
          ) : undefined
        }
      />
      {canWrite ? (
        <ConfirmDialog
          isOpen={bulkOpen}
          onOpenChange={setBulkOpen}
          title={t('nodes.bulk.confirmTitle', { action: bulkLabel, count: bulk?.ids.length ?? 0 })}
          description={bulk ? t(`nodes.bulk.${bulk.kind}Text`) : undefined}
          confirmLabel={bulkLabel}
          tone={bulk?.kind === 'quarantine' ? 'danger' : 'default'}
          onConfirm={runBulk}
          errorMessage={bulkError ?? undefined}
        />
      ) : null}
    </>
  );
}
