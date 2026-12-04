'use client';

import { Plus } from 'lucide-react';
import { useMemo, useState } from 'react';

import type { Envelope, Job, JobListParams, MeasurementType } from '@netpulse/api-client';
import { Button, FilterBar, PageHeader, useToast, type FilterDefinition } from '@netpulse/ui';

import { JOB_STATUSES, MEASUREMENT_TYPES } from '@/components/ops/planning/constants';
import { JobForm } from '@/components/ops/planning/JobForm';
import { JobTable } from '@/components/ops/planning/JobTable';
import { useCan } from '@/components/shell/session';
import { useT } from '@/i18n/client';

type Filters = Record<string, string[]>;

export function JobsView({ initial }: { initial: Envelope<Job[]> }) {
  const t = useT();
  const toast = useToast();
  const canWrite = useCan('jobs.write');
  const [filters, setFilters] = useState<Filters>({});
  const [creating, setCreating] = useState(false);
  const [version, setVersion] = useState(0);

  const params = useMemo<JobListParams>(
    () => ({ status: filters.status, type: filters.type as MeasurementType[] | undefined }),
    [filters],
  );

  const filterDefs = useMemo<FilterDefinition[]>(
    () => [
      {
        id: 'status',
        label: t('opsPlanning.jobs.filters.status'),
        options: JOB_STATUSES.map((status) => ({
          id: status,
          label: t(`opsPlanning.jobs.status.${status}`),
        })),
      },
      {
        id: 'type',
        label: t('opsPlanning.jobs.filters.type'),
        options: MEASUREMENT_TYPES.map((type) => ({
          id: type,
          label: t(`opsPlanning.type.${type}`),
        })),
      },
    ],
    [t],
  );

  const filtered = Object.keys(filters).length > 0;

  return (
    <>
      <PageHeader
        title={t('routes.jobs.title')}
        description={t('routes.jobs.description')}
        demo={initial.meta.demo}
        actions={
          canWrite ? (
            <Button variant="primary" iconStart={<Plus />} onPress={() => setCreating(true)}>
              {t('opsPlanning.jobs.create')}
            </Button>
          ) : undefined
        }
      />
      <JobTable
        params={params}
        initial={initial}
        storageKey="admin.jobs"
        version={version}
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
        emptyTitle={t('opsPlanning.jobs.emptyTitle')}
        emptyText={filtered ? t('opsPlanning.jobs.emptyFiltered') : t('opsPlanning.jobs.emptyText')}
        emptyAction={
          filtered ? (
            <Button size="sm" onPress={() => setFilters({})}>
              {t('ui.empty.clearFilters')}
            </Button>
          ) : undefined
        }
      />
      {canWrite ? (
        <JobForm
          isOpen={creating}
          onOpenChange={setCreating}
          onCreated={(jobs) => {
            toast.ok(t('opsPlanning.jobs.form.created', { count: jobs.length }));
            setVersion((current) => current + 1);
          }}
        />
      ) : null}
    </>
  );
}
