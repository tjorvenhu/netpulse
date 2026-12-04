'use client';

import { OctagonPause, Play, RefreshCw } from 'lucide-react';
import { useMemo, useState } from 'react';

import type {
  AssignmentListParams,
  Envelope,
  MeasurementType,
  SchedulerBucket,
  SchedulerStatus,
} from '@netpulse/api-client';
import { useApiClient } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import {
  Button,
  DataTable,
  DefinitionList,
  FilterBar,
  Freshness,
  Link,
  PageHeader,
  Panel,
  Section,
  Stat,
  TimeAgo,
  Value,
  type DataTableColumn,
  type FilterDefinition,
} from '@netpulse/ui';

import { EmergencyStopBanner, useEmergencyStop } from '@/components/ops/EmergencyStop';
import { AssignmentTable } from '@/components/ops/planning/AssignmentTable';
import { BUCKETS, isMeasurementType, MEASUREMENT_TYPES } from '@/components/ops/planning/constants';
import { useSchedulerStatus } from '@/components/ops/planning/scheduler-status';
import { useAction } from '@/components/ops/useAction';
import opsStyles from '@/components/ops/ops.module.css';
import { useCan } from '@/components/shell/session';
import { useT } from '@/i18n/client';

type Run = SchedulerStatus['last_runs'][number];
type Load = SchedulerStatus['node_load'][number];
type BucketRow = {
  bucket: SchedulerBucket;
  share: number;
  assignments: number;
  actual: number | null;
};

const KNOWN_TRIGGERS = ['interval', 'manual', 'plan_change'] as const;
const KNOWN_RUN_STATUS = ['ok', 'stopped', 'failed', 'running'] as const;

export interface SchedulerViewProps {
  initial: Envelope<SchedulerStatus>;
  /** Active plans for the plan filter of the assignments. */
  plans: { id: string; name: string }[];
}

export function SchedulerView({ initial, plans }: SchedulerViewProps) {
  const t = useT();
  const fmt = useFormatters();
  const api = useApiClient();
  const canRun = useCan('scheduler.run');
  const status = useSchedulerStatus(initial);
  const data = status.data ?? initial.data;
  const stop = useEmergencyStop();
  const { run, pending } = useAction();

  const total = Object.values(data.assignments_by_bucket).reduce((sum, value) => sum + value, 0);
  const lastRun = data.last_runs[0];

  const runNow = async () => {
    const started = await run(() => api.admin.scheduler.run(), {
      success: t('opsPlanning.scheduler.runStarted'),
    });
    if (started) await status.reload();
  };

  // Tables.

  const bucketRows = useMemo<BucketRow[]>(
    () =>
      BUCKETS.map((bucket) => ({
        bucket,
        share: data.bucket_shares[bucket] ?? 0,
        assignments: data.assignments_by_bucket[bucket] ?? 0,
        actual: total === 0 ? null : (data.assignments_by_bucket[bucket] ?? 0) / total,
      })),
    [data, total],
  );

  const bucketColumns = useMemo<DataTableColumn<BucketRow>[]>(
    () => [
      {
        id: 'bucket',
        header: t('opsPlanning.scheduler.bucket.name'),
        accessor: (row) => t(`state.bucket.${row.bucket}`),
        width: 200,
      },
      {
        id: 'share',
        header: t('opsPlanning.scheduler.bucket.share'),
        accessor: (row) => row.share,
        cell: (row) => <Value value={row.share} unit="ratio" />,
        align: 'end',
      },
      {
        id: 'assignments',
        header: t('opsPlanning.scheduler.bucket.assignments'),
        accessor: (row) => row.assignments,
        cell: (row) => <Value value={row.assignments} unit="integer" />,
        align: 'end',
      },
      {
        id: 'actual',
        header: t('opsPlanning.scheduler.bucket.actual'),
        accessor: (row) => row.actual,
        cell: (row) => <Value value={row.actual} unit="ratio" />,
        align: 'end',
      },
    ],
    [t],
  );

  const runColumns = useMemo<DataTableColumn<Run>[]>(
    () => [
      {
        id: 'started',
        header: t('opsPlanning.scheduler.runs.started'),
        accessor: (row) => row.started_at,
        cell: (row) => <TimeAgo at={row.started_at} />,
        width: 150,
      },
      {
        id: 'trigger',
        header: t('opsPlanning.scheduler.runs.trigger'),
        accessor: (row) => row.trigger,
        cell: (row) =>
          (KNOWN_TRIGGERS as readonly string[]).includes(row.trigger)
            ? t(`opsPlanning.scheduler.trigger.${row.trigger as (typeof KNOWN_TRIGGERS)[number]}`)
            : t('opsPlanning.scheduler.trigger.other', { value: row.trigger }),
        width: 120,
      },
      {
        id: 'status',
        header: t('opsPlanning.scheduler.runs.status'),
        accessor: (row) => row.status,
        cell: (row) =>
          (KNOWN_RUN_STATUS as readonly string[]).includes(row.status)
            ? t(
                `opsPlanning.scheduler.runStatus.${row.status as (typeof KNOWN_RUN_STATUS)[number]}`,
              )
            : t('opsPlanning.scheduler.runStatus.other', { value: row.status }),
        width: 110,
      },
      {
        id: 'duration',
        header: t('opsPlanning.scheduler.runs.duration'),
        accessor: (row) =>
          row.finished_at ? Date.parse(row.finished_at) - Date.parse(row.started_at) : null,
        cell: (row) => (
          <Value
            value={
              row.finished_at ? Date.parse(row.finished_at) - Date.parse(row.started_at) : null
            }
            unit="ms"
          />
        ),
        align: 'end',
        width: 100,
      },
      {
        id: 'nodes',
        header: t('opsPlanning.scheduler.runs.nodes'),
        accessor: (row) => row.nodes_considered,
        cell: (row) => <Value value={row.nodes_considered} unit="integer" />,
        align: 'end',
        width: 90,
      },
      {
        id: 'targets',
        header: t('opsPlanning.scheduler.runs.targets'),
        accessor: (row) => row.targets_considered,
        cell: (row) => <Value value={row.targets_considered} unit="integer" />,
        align: 'end',
        width: 90,
      },
      {
        id: 'total',
        header: t('opsPlanning.scheduler.runs.total'),
        accessor: (row) => row.assignments_total,
        cell: (row) => <Value value={row.assignments_total} unit="integer" />,
        align: 'end',
        width: 120,
      },
      {
        id: 'added',
        header: t('opsPlanning.scheduler.runs.added'),
        accessor: (row) => row.assignments_added,
        cell: (row) => <Value value={row.assignments_added} unit="integer" />,
        align: 'end',
        width: 110,
      },
      {
        id: 'removed',
        header: t('opsPlanning.scheduler.runs.removed'),
        accessor: (row) => row.assignments_removed,
        cell: (row) => <Value value={row.assignments_removed} unit="integer" />,
        align: 'end',
        width: 100,
      },
      {
        id: 'limited',
        header: t('opsPlanning.scheduler.runs.rateLimited'),
        accessor: (row) => row.rate_limited,
        cell: (row) => <Value value={row.rate_limited} unit="integer" />,
        align: 'end',
        width: 110,
        defaultHidden: true,
      },
    ],
    [t],
  );

  const loadColumns = useMemo<DataTableColumn<Load>[]>(
    () => [
      {
        id: 'node',
        header: t('opsPlanning.scheduler.load.node'),
        accessor: (row) => row.name,
        cell: (row) => (
          <Link href={`/nodes/${encodeURIComponent(row.node_id)}`} variant="quiet" mono>
            {row.name}
          </Link>
        ),
        width: 220,
      },
      {
        id: 'assignments',
        header: t('opsPlanning.scheduler.load.assignments'),
        accessor: (row) => row.assignments,
        cell: (row) => <Value value={row.assignments} unit="integer" />,
        align: 'end',
      },
      {
        id: 'requests',
        header: t('opsPlanning.scheduler.load.requests'),
        accessor: (row) => row.requests_per_min,
        cell: (row) => <Value value={row.requests_per_min} unit="decimal" />,
        align: 'end',
      },
      {
        id: 'budget',
        header: t('opsPlanning.scheduler.load.budget'),
        accessor: (row) => row.budget_used,
        cell: (row) => <Value value={row.budget_used} unit="ratio" />,
        align: 'end',
      },
    ],
    [t],
  );

  // Assignment filters.

  const [filters, setFilters] = useState<Record<string, string[]>>({});
  const params = useMemo<AssignmentListParams>(
    () => ({
      plan: filters.plan,
      type: filters.type as MeasurementType[] | undefined,
      bucket: filters.bucket,
    }),
    [filters],
  );
  const filterDefs = useMemo<FilterDefinition[]>(() => {
    const defs: FilterDefinition[] = [
      {
        id: 'type',
        label: t('opsPlanning.scheduler.assignments.type'),
        options: MEASUREMENT_TYPES.map((type) => ({
          id: type,
          label: t(`opsPlanning.type.${type}`),
        })),
      },
      {
        id: 'bucket',
        label: t('opsPlanning.scheduler.assignments.bucket'),
        options: BUCKETS.map((bucket) => ({ id: bucket, label: t(`state.bucket.${bucket}`) })),
      },
    ];
    if (plans.length > 0) {
      defs.unshift({
        id: 'plan',
        label: t('opsPlanning.scheduler.assignments.plan_filter'),
        options: plans.map((plan) => ({ id: plan.id, label: plan.name })),
      });
    }
    return defs;
  }, [t, plans]);

  const types = Object.entries(data.assignments_by_type).filter(
    (entry): entry is [MeasurementType, number] =>
      isMeasurementType(entry[0]) && typeof entry[1] === 'number',
  );

  const stateWord = data.emergency_stop
    ? t('opsPlanning.scheduler.stopped')
    : data.enabled
      ? t('opsPlanning.scheduler.enabled')
      : t('opsPlanning.scheduler.disabled');

  return (
    <>
      <PageHeader
        title={t('routes.scheduler.title')}
        description={t('routes.scheduler.description')}
        demo={status.meta?.demo}
        meta={<Freshness freshness={status.meta?.freshness} />}
        actions={
          <>
            <Button variant="ghost" iconStart={<RefreshCw />} onPress={() => void status.reload()}>
              {t('common.refresh')}
            </Button>
            {canRun && !data.emergency_stop ? (
              <Button
                iconStart={<Play />}
                loading={pending === 'default'}
                onPress={() => void runNow()}
              >
                {t('opsPlanning.scheduler.run')}
              </Button>
            ) : null}
            {stop.canStop && !data.emergency_stop ? (
              <Button variant="danger" iconStart={<OctagonPause />} onPress={stop.openStop}>
                {t('opsPlanning.emergency.button')}
              </Button>
            ) : null}
          </>
        }
      />
      <EmergencyStopBanner />

      <div className={opsStyles.stats}>
        <Panel>
          <DefinitionList
            variant="stacked"
            dense
            items={[
              {
                id: 'state',
                term: t('opsPlanning.scheduler.state'),
                value: <strong>{stateWord}</strong>,
              },
            ]}
          />
        </Panel>
        <Stat label={t('opsPlanning.scheduler.assignmentsTotal')} value={total} unit="integer" />
        <Panel>
          <DefinitionList
            variant="stacked"
            dense
            items={[
              {
                id: 'last',
                term: t('opsPlanning.scheduler.lastRun'),
                value: <TimeAgo at={lastRun?.started_at ?? null} />,
              },
            ]}
          />
        </Panel>
      </div>

      <Section title={t('opsPlanning.scheduler.sections.buckets')}>
        <DataTable
          aria-label={t('opsPlanning.scheduler.sections.buckets')}
          columns={bucketColumns}
          rows={bucketRows}
          getRowId={(row) => row.bucket}
          hideToolbar
        />
      </Section>

      <Section title={t('opsPlanning.scheduler.sections.types')}>
        {types.length === 0 ? (
          <p className={opsStyles.hint}>{t('opsPlanning.scheduler.typesEmpty')}</p>
        ) : (
          <Panel>
            <DefinitionList
              variant="columns"
              dense
              items={types.map(([type, count]) => ({
                id: type,
                term: t(`opsPlanning.type.${type}`),
                value: fmt.integer(count),
              }))}
            />
          </Panel>
        )}
      </Section>

      <Section title={t('opsPlanning.scheduler.sections.runs')}>
        <DataTable
          aria-label={t('opsPlanning.scheduler.runs.tableLabel')}
          columns={runColumns}
          rows={data.last_runs}
          getRowId={(row) => row.id}
          storageKey="admin.scheduler.runs"
          emptyTitle={t('opsPlanning.scheduler.runs.empty')}
        />
      </Section>

      <Section title={t('opsPlanning.scheduler.sections.load')}>
        <DataTable
          aria-label={t('opsPlanning.scheduler.load.tableLabel')}
          columns={loadColumns}
          rows={data.node_load}
          getRowId={(row) => row.node_id}
          hideToolbar
          emptyTitle={t('opsPlanning.scheduler.load.empty')}
        />
      </Section>

      <Section title={t('opsPlanning.scheduler.sections.assignments')}>
        <AssignmentTable
          params={params}
          storageKey="admin.scheduler.assignments"
          emptyText={
            data.emergency_stop
              ? t('opsPlanning.scheduler.assignments.emptyStopped')
              : Object.keys(filters).length > 0
                ? t('opsPlanning.scheduler.assignments.emptyFiltered')
                : t('opsPlanning.scheduler.assignments.empty')
          }
          toolbar={
            <FilterBar
              filters={filterDefs}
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
        />
      </Section>
      {stop.dialogs}
    </>
  );
}
