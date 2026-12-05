'use client';

import { KeyRound, Power, RefreshCw, TriangleAlert } from 'lucide-react';
import { useCallback, useEffect, useMemo, useState } from 'react';

import type {
  DiscoveryRun,
  DiscoveryRunListParams,
  DiscoverySource,
  Envelope,
  SourceCredential,
} from '@netpulse/api-client';
import { useApiClient, useListTable, useQuery } from '@netpulse/api-client/react';
import {
  Button,
  DataTable,
  FilterBar,
  Freshness,
  Link,
  PageHeader,
  Section,
  Tag,
  TimeAgo,
  Value,
  type DataTableColumn,
  type FilterDefinition,
  type TagTone,
} from '@netpulse/ui';

import { ActionDialog } from '@/components/ops/ActionDialog';
import { useAction } from '@/components/ops/useAction';
import { useCan } from '@/components/shell/session';
import { useT } from '@/i18n/client';

import local from '../targets/_parts/targets.module.css';
import { SourceDrawer } from './SourceDrawer';
import { switchable } from './switchable';

const HEALTH = ['ok', 'degraded', 'failing', 'disabled', 'unknown'] as const;
const RUN_STATUS = ['running', 'success', 'partial', 'failed'] as const;
const COMMERCIAL = ['allowed', 'restricted', 'forbidden', 'unknown'] as const;

const HEALTH_TONE: Record<(typeof HEALTH)[number], TagTone> = {
  ok: 'accent',
  degraded: 'warn',
  failing: 'crit',
  disabled: 'neutral',
  unknown: 'neutral',
};

const RUN_TONE: Record<(typeof RUN_STATUS)[number], TagTone> = {
  running: 'info',
  success: 'accent',
  partial: 'warn',
  failed: 'crit',
};

/** Read by routing, not by a discovery connector: it has no "sync now". */
const ARCHIVE_SOURCE = 'routeviews';

const NO_CREDENTIALS: SourceCredential[] = [];

/** While a run is in progress the page asks again this often. */
const POLL_MS = 5000;

function oneOf<T extends string>(list: readonly T[], value: string): value is T {
  return (list as readonly string[]).includes(value);
}

export interface DiscoveryViewProps {
  sources: Envelope<DiscoverySource[]>;
  runs: Envelope<DiscoveryRun[]> | undefined;
}

export function DiscoveryView({ sources: initialSources, runs: initialRuns }: DiscoveryViewProps) {
  const t = useT();
  const api = useApiClient();
  const canSync = useCan('discovery.sync');
  const canReadCredentials = useCan('settings.read');
  const canWriteCredentials = useCan('settings.write');
  const { run, pending } = useAction();
  const [shownId, setShownId] = useState<string | null>(null);
  const [switching, setSwitching] = useState<DiscoverySource | null>(null);

  const sources = useQuery(
    'admin/discovery/sources',
    (client, signal) => client.admin.discovery.sources({ signal }),
    {
      fallbackData: initialSources,
    },
  );
  const sourceRows = sources.data ?? initialSources.data;
  const credentials = useQuery(
    canReadCredentials ? 'admin/discovery/credentials' : null,
    (client, signal) => client.admin.discovery.credentials.list({ signal }),
  );
  const credentialRows = credentials.data ?? NO_CREDENTIALS;
  const shown = sourceRows.find((source) => source.id === shownId) ?? null;
  const sourceName = useMemo(
    () => new Map(sourceRows.map((source) => [source.id, source.name])),
    [sourceRows],
  );

  const [filters, setFilters] = useState<Record<string, string[]>>({});
  const params = useMemo<DiscoveryRunListParams>(
    () => ({ source: filters.source, status: filters.status as DiscoveryRunListParams['status'] }),
    [filters],
  );
  const runs = useListTable(
    'admin/discovery/runs',
    (client, request, signal) =>
      client.admin.discovery.runs(
        {
          ...params,
          cursor: request.cursor ?? undefined,
          limit: request.limit,
          sort: request.sort as DiscoveryRunListParams['sort'],
        },
        { signal },
      ),
    { initial: initialRuns, params, defaultSort: { id: 'started_at', desc: true } },
  );
  const { reload: reloadRuns } = runs.list;
  const { reload: reloadSources } = sources;
  const { reload: reloadCredentials } = credentials;

  const running =
    sourceRows.some((source) => source.last_run?.status === 'running') ||
    runs.table.rows.some((row) => row.status === 'running');
  useEffect(() => {
    if (!running) return;
    const timer = window.setInterval(() => {
      void reloadSources();
      reloadRuns();
    }, POLL_MS);
    return () => window.clearInterval(timer);
  }, [running, reloadSources, reloadRuns]);

  const sync = useCallback(
    async (source: DiscoverySource) => {
      const result = await run(
        () => api.admin.discovery.sync(source.id),
        { success: t('opsTargets.discovery.synced', { name: source.name }) },
        source.id,
      );
      if (result) {
        void reloadSources();
        reloadRuns();
      }
    },
    [api, run, t, reloadSources, reloadRuns],
  );

  const sourceColumns = useMemo<DataTableColumn<DiscoverySource>[]>(() => {
    const out: DataTableColumn<DiscoverySource>[] = [
      {
        id: 'name',
        header: t('opsTargets.discovery.columns.name'),
        accessor: (row) => row.name,
        cell: (row) => (
          <Link href={row.url} variant="quiet">
            {row.name}
          </Link>
        ),
        hideable: false,
        width: 280,
      },
      {
        id: 'kind',
        header: t('opsTargets.discovery.columns.kind'),
        accessor: (row) => row.kind,
        mono: true,
        width: 110,
      },
      {
        id: 'health',
        header: t('opsTargets.discovery.columns.health'),
        accessor: (row) => row.health,
        cell: (row) =>
          oneOf(HEALTH, row.health) ? (
            <Tag size="sm" tone={HEALTH_TONE[row.health]}>
              {t(`opsTargets.discovery.health.${row.health}`)}
            </Tag>
          ) : (
            row.health
          ),
        width: 120,
      },
      {
        id: 'last_sync_at',
        header: t('opsTargets.discovery.columns.lastSync'),
        accessor: (row) => row.last_sync_at,
        cell: (row) => <TimeAgo at={row.last_sync_at} />,
        width: 130,
      },
      {
        id: 'last_success_at',
        header: t('opsTargets.discovery.columns.lastSuccess'),
        accessor: (row) => row.last_success_at,
        cell: (row) => <TimeAgo at={row.last_success_at} />,
        width: 130,
      },
      {
        id: 'interval',
        header: t('opsTargets.discovery.columns.interval'),
        accessor: (row) => row.sync_interval_sec,
        cell: (row) => <Value value={row.sync_interval_sec} unit="duration" />,
        align: 'end',
        width: 100,
      },
      {
        id: 'license',
        header: t('opsTargets.discovery.columns.license'),
        accessor: (row) => row.license || null,
        cell: (row) =>
          row.license_url ? (
            <Link href={row.license_url} variant="quiet">
              {row.license}
            </Link>
          ) : (
            row.license
          ),
        width: 260,
        defaultHidden: true,
      },
      {
        id: 'commercial',
        header: t('opsTargets.discovery.columns.commercial'),
        accessor: (row) =>
          oneOf(COMMERCIAL, row.commercial_use)
            ? t(`opsTargets.discovery.commercial.${row.commercial_use}`)
            : row.commercial_use,
        width: 140,
        defaultHidden: true,
      },
      {
        id: 'last_error',
        header: t('opsTargets.discovery.columns.lastError'),
        accessor: (row) => row.last_error || null,
        width: 240,
      },
    ];
    if (canReadCredentials) {
      // Next to the health: a source that waits for its token is "unknown" there.
      out.splice(3, 0, {
        id: 'credentials',
        header: t('sourceCredentials.column'),
        accessor: (row) =>
          credentialRows
            .filter((entry) => entry.source_id === row.id)
            .map((entry) => entry.origin)
            .join(',') || null,
        cell: (row) => {
          const slots = credentialRows.filter((entry) => entry.source_id === row.id);
          if (slots.length === 0) return null;
          const missing = slots.some((entry) => entry.required && !entry.set);
          const summary = missing
            ? t('sourceCredentials.notConfigured')
            : slots
                .map((entry) =>
                  t.dynamic(`sourceCredentials.origin.${entry.origin}`, undefined, entry.origin),
                )
                .join(', ');
          return (
            <Button
              size="sm"
              variant="ghost"
              iconStart={missing ? <TriangleAlert /> : <KeyRound />}
              aria-label={t('sourceCredentials.openFor', { name: row.name, state: summary })}
              onPress={() => setShownId(row.id)}
            >
              {summary}
            </Button>
          );
        },
        width: 190,
      });
    }
    if (canSync || canWriteCredentials) {
      out.push({
        id: 'actions',
        header: t('opsTargets.discovery.columns.actions'),
        hideable: false,
        resizable: false,
        width: 150,
        cell: (row) =>
          row.id === ARCHIVE_SOURCE ? null : !row.enabled &&
            canWriteCredentials &&
            switchable(row) ? (
            <Button
              size="sm"
              variant="secondary"
              iconStart={<Power />}
              aria-label={t('opsTargets.discovery.enableFor', { name: row.name })}
              onPress={() => setSwitching(row)}
            >
              {t('opsTargets.discovery.enable')}
            </Button>
          ) : row.enabled && canSync ? (
            <Button
              size="sm"
              variant="secondary"
              iconStart={<RefreshCw />}
              loading={pending === row.id}
              aria-label={t('opsTargets.discovery.syncFor', { name: row.name })}
              onPress={() => void sync(row)}
            >
              {t('opsTargets.discovery.sync')}
            </Button>
          ) : (
            <span className={local.quiet}>{t('opsTargets.discovery.disabledSource')}</span>
          ),
      });
    }
    return out;
  }, [t, canSync, canReadCredentials, canWriteCredentials, credentialRows, pending, sync]);

  const runColumns = useMemo<DataTableColumn<DiscoveryRun>[]>(
    () => [
      {
        id: 'started_at',
        sortable: true,
        header: t('opsTargets.discovery.columns.started'),
        accessor: (row) => row.started_at,
        cell: (row) => <TimeAgo at={row.started_at} />,
        width: 140,
      },
      {
        id: 'source',
        sortable: true,
        header: t('opsTargets.discovery.columns.name'),
        accessor: (row) => sourceName.get(row.source_id) ?? row.source_id,
        width: 260,
      },
      {
        id: 'status',
        sortable: true,
        header: t('opsTargets.discovery.columns.status'),
        accessor: (row) => row.status,
        cell: (row) =>
          oneOf(RUN_STATUS, row.status) ? (
            <Tag size="sm" tone={RUN_TONE[row.status]}>
              {t(`opsTargets.discovery.runStatus.${row.status}`)}
            </Tag>
          ) : (
            row.status
          ),
        width: 120,
      },
      {
        id: 'duration',
        header: t('opsTargets.discovery.columns.duration'),
        accessor: (row) =>
          row.finished_at
            ? (Date.parse(row.finished_at) - Date.parse(row.started_at)) / 1000
            : null,
        cell: (row) => (
          <Value
            value={
              row.finished_at
                ? (Date.parse(row.finished_at) - Date.parse(row.started_at)) / 1000
                : null
            }
            unit="duration"
          />
        ),
        align: 'end',
        width: 100,
      },
      {
        id: 'items_seen',
        sortable: true,
        header: t('opsTargets.discovery.columns.seen'),
        accessor: (row) => (row.status === 'running' ? null : row.items_seen),
        cell: (row) => (
          <Value value={row.status === 'running' ? null : row.items_seen} unit="integer" />
        ),
        align: 'end',
        width: 100,
      },
      {
        id: 'items_created',
        sortable: true,
        header: t('opsTargets.discovery.columns.created'),
        accessor: (row) => (row.status === 'running' ? null : row.items_created),
        cell: (row) => (
          <Value value={row.status === 'running' ? null : row.items_created} unit="integer" />
        ),
        align: 'end',
        width: 90,
      },
      {
        id: 'items_updated',
        sortable: true,
        header: t('opsTargets.discovery.columns.updated'),
        accessor: (row) => (row.status === 'running' ? null : row.items_updated),
        cell: (row) => (
          <Value value={row.status === 'running' ? null : row.items_updated} unit="integer" />
        ),
        align: 'end',
        width: 100,
      },
      {
        id: 'error',
        header: t('opsTargets.discovery.columns.error'),
        accessor: (row) => row.error || null,
        width: 280,
      },
    ],
    [t, sourceName],
  );

  const runFilters = useMemo<FilterDefinition[]>(
    () => [
      {
        id: 'source',
        label: t('opsTargets.discovery.filters.source'),
        options: sourceRows.map((source) => ({ id: source.id, label: source.name })),
      },
      {
        id: 'status',
        label: t('opsTargets.discovery.filters.status'),
        options: RUN_STATUS.map((status) => ({
          id: status,
          label: t(`opsTargets.discovery.runStatus.${status}`),
        })),
      },
    ],
    [t, sourceRows],
  );

  return (
    <>
      <PageHeader
        title={t('routes.discovery.title')}
        description={t('routes.discovery.description')}
        demo={sources.meta?.demo ?? initialSources.meta.demo}
        meta={<Freshness freshness={sources.meta?.freshness} />}
      />
      <Section
        title={t('opsTargets.discovery.sources')}
        description={t('opsTargets.discovery.sourcesText')}
      >
        <DataTable
          aria-label={t('opsTargets.discovery.sourcesLabel')}
          columns={sourceColumns}
          rows={sourceRows}
          getRowId={(row) => row.id}
          onRowAction={(row) => setShownId(row.id)}
          storageKey="admin.discovery.sources"
          demo={sources.meta?.demo}
          hideToolbar
        />
      </Section>
      <Section
        title={t('opsTargets.discovery.runs')}
        description={
          running ? t('opsTargets.discovery.running') : t('opsTargets.discovery.runsText')
        }
      >
        <DataTable
          {...runs.table}
          aria-label={t('opsTargets.discovery.runsLabel')}
          columns={runColumns}
          getRowId={(row) => row.id}
          storageKey="admin.discovery.runs"
          toolbar={
            <FilterBar
              filters={runFilters}
              value={filters}
              onChange={(next) =>
                setFilters(
                  Object.fromEntries(
                    Object.entries(next).filter(([, values]) => values.length > 0),
                  ),
                )
              }
            />
          }
          emptyTitle={t('opsTargets.discovery.emptyRuns')}
          emptyDescription={
            Object.keys(filters).length > 0
              ? t('opsTargets.discovery.emptyRunsFiltered')
              : t('opsTargets.discovery.emptyRunsText')
          }
        />
      </Section>
      <SourceDrawer
        source={shown}
        credentials={credentialRows}
        canWrite={canWriteCredentials}
        onSwitch={canWriteCredentials ? setSwitching : undefined}
        onClose={() => setShownId(null)}
        onChanged={() => {
          void reloadCredentials();
          void reloadSources();
          reloadRuns();
        }}
      />
      <ActionDialog
        isOpen={switching !== null}
        onOpenChange={(open) => {
          if (!open) setSwitching(null);
        }}
        title={
          switching
            ? t(
                switching.enabled
                  ? 'opsTargets.discovery.disableTitle'
                  : 'opsTargets.discovery.enableTitle',
                { name: switching.name },
              )
            : ''
        }
        description={
          switching
            ? switching.enabled
              ? t('opsTargets.discovery.disableText')
              : t('opsTargets.discovery.enableText', {
                  license: switching.license || t('opsTargets.discovery.noLicense'),
                  commercial: oneOf(COMMERCIAL, switching.commercial_use)
                    ? t(`opsTargets.discovery.commercial.${switching.commercial_use}`)
                    : switching.commercial_use,
                })
            : undefined
        }
        confirmLabel={
          switching?.enabled ? t('opsTargets.discovery.disable') : t('opsTargets.discovery.enable')
        }
        tone={switching?.enabled ? 'danger' : 'default'}
        onConfirm={async () => {
          if (!switching) return;
          await api.admin.discovery.update(switching.id, { enabled: !switching.enabled });
          void reloadSources();
          reloadRuns();
        }}
        successMessage={
          switching
            ? t(
                switching.enabled
                  ? 'opsTargets.discovery.disabled'
                  : 'opsTargets.discovery.enabled',
                { name: switching.name },
              )
            : undefined
        }
      />
    </>
  );
}
