'use client';

import { Pause, Play, RefreshCw } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';

import type {
  AdminMeasurementListParams,
  Envelope,
  MeasurementRow,
  MeasurementType,
} from '@netpulse/api-client';
import { useListTable, useStream } from '@netpulse/api-client/react';
import {
  Button,
  DataTable,
  FilterBar,
  Freshness,
  PageHeader,
  PulseMark,
  type FilterDefinition,
} from '@netpulse/ui';

import { MEASUREMENT_TYPES, PAGE_SIZE } from '@/components/ops/planning/constants';
import { useMeasurementColumns } from '@/components/ops/planning/measurement-columns';
import planningStyles from '@/components/ops/planning/planning.module.css';
import { useT } from '@/i18n/client';

type Filters = Record<string, string[]>;

/** Rows the live list keeps. Older rows fall off the end. */
const LIVE_ROWS = 500;

function toParams(filters: Filters): AdminMeasurementListParams {
  const success = filters.success?.[0];
  const ip = filters.ip_version?.[0];
  return {
    type: filters.type as MeasurementType[] | undefined,
    success: success === 'true' ? true : success === 'false' ? false : undefined,
    ip_version: ip === '4' ? 4 : ip === '6' ? 6 : undefined,
  };
}

function matches(row: MeasurementRow, params: AdminMeasurementListParams): boolean {
  if (params.type && !(params.type as readonly string[]).includes(row.type)) return false;
  if (params.success !== undefined && row.success !== params.success) return false;
  if (params.ip_version !== undefined && row.ip_version !== params.ip_version) return false;
  return true;
}

export function MeasurementsView({ initial }: { initial: Envelope<MeasurementRow[]> }) {
  const t = useT();
  const [filters, setFilters] = useState<Filters>({});
  const [live, setLive] = useState(true);
  const params = useMemo(() => toParams(filters), [filters]);
  const paramsRef = useRef(params);
  useEffect(() => {
    paramsRef.current = params;
  }, [params]);

  const { table, list } = useListTable(
    'admin/measurements',
    (client, request, signal) =>
      client.admin.measurements.list({ ...params, ...request }, { signal }),
    { initial, params, pageSize: PAGE_SIZE },
  );
  const { update, reload } = list;

  const streamState = useStream(
    'admin',
    (event) => {
      if (event.event !== 'measurement') return;
      const row = event.data;
      if (!matches(row, paramsRef.current)) return;
      update((rows) =>
        rows.some((entry) => entry.result_id === row.result_id)
          ? rows
          : [row, ...rows].slice(0, LIVE_ROWS),
      );
    },
    { enabled: live },
  );

  const columns = useMeasurementColumns();

  const filterDefs = useMemo<FilterDefinition[]>(
    () => [
      {
        id: 'type',
        label: t('opsPlanning.measurements.filters.type'),
        options: MEASUREMENT_TYPES.map((type) => ({
          id: type,
          label: t(`opsPlanning.type.${type}`),
        })),
      },
      {
        id: 'success',
        label: t('opsPlanning.measurements.filters.success'),
        multiple: false,
        options: [
          { id: 'true', label: t('opsPlanning.measurements.outcome.ok') },
          { id: 'false', label: t('opsPlanning.measurements.outcome.failed') },
        ],
      },
      {
        id: 'ip_version',
        label: t('opsPlanning.measurements.filters.ipVersion'),
        multiple: false,
        options: [
          { id: '4', label: t('opsPlanning.ipVersion.v4') },
          { id: '6', label: t('opsPlanning.ipVersion.v6') },
        ],
      },
    ],
    [t],
  );

  const filtered = Object.keys(filters).length > 0;

  return (
    <>
      <PageHeader
        title={t('routes.measurements.title')}
        description={t('routes.measurements.description')}
        demo={list.meta?.demo}
        meta={<Freshness freshness={list.meta?.freshness} />}
        actions={
          <>
            <Button
              iconStart={live ? <Pause /> : <Play />}
              onPress={() => setLive((current) => !current)}
            >
              {live ? t('opsPlanning.measurements.pause') : t('opsPlanning.measurements.resume')}
            </Button>
            <Button variant="ghost" iconStart={<RefreshCw />} onPress={reload}>
              {t('opsPlanning.measurements.refresh')}
            </Button>
          </>
        }
      />
      <DataTable
        {...table}
        aria-label={t('opsPlanning.measurements.tableLabel')}
        columns={columns}
        getRowId={(row) => row.result_id}
        storageKey="admin.measurements"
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
        toolbarEnd={
          <span className={planningStyles.state}>
            {live && streamState === 'open' ? (
              <PulseMark size={14} />
            ) : (
              <Pause aria-hidden="true" className={planningStyles.stateIcon} />
            )}
            {live && streamState === 'open'
              ? t('opsPlanning.measurements.liveOn')
              : t('opsPlanning.measurements.liveOff')}
          </span>
        }
        emptyTitle={t('opsPlanning.measurements.emptyTitle')}
        emptyDescription={
          filtered
            ? t('opsPlanning.measurements.emptyFiltered')
            : t('opsPlanning.measurements.emptyText')
        }
        emptyAction={
          filtered ? (
            <Button size="sm" onPress={() => setFilters({})}>
              {t('ui.empty.clearFilters')}
            </Button>
          ) : undefined
        }
      />
    </>
  );
}
