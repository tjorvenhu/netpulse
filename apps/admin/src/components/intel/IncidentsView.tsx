'use client';

import { Plus } from 'lucide-react';
import { useRouter } from 'next/navigation';
import { useCallback, useMemo, useState } from 'react';

import type {
  AdminIncident,
  AdminIncidentListParams,
  Envelope,
  IncidentCategory,
  IncidentStatus,
  Problem,
  Severity,
} from '@netpulse/api-client';
import { renderText } from '@netpulse/i18n';
import { useListTable } from '@netpulse/api-client/react';
import {
  Button,
  DataTable,
  FilterBar,
  Link,
  PageHeader,
  TimeAgo,
  Value,
  type DataTableColumn,
  type FilterDefinition,
} from '@netpulse/ui';

import { ProblemView } from '@/components/work/ProblemView';
import { useCan } from '@/components/shell/session';
import { useT } from '@/i18n/client';

import { CreateIncidentDialog } from './CreateIncidentDialog';
import {
  boolFilter,
  CATEGORIES,
  INCIDENT_STATUSES,
  IncidentStatusText,
  listFailure,
  SeverityLabel,
  SEVERITIES,
  useWord,
  VisibilityTag,
} from './shared';

export interface IncidentsViewProps {
  initial: Envelope<AdminIncident[]> | undefined;
  problem: Problem | undefined;
  /** Filters from the address, e.g. ?status=confirmed. */
  initialFilters?: Record<string, string[]>;
}

export function incidentHref(incident: { public_id: string; id: string }): string {
  return `/incidents/${encodeURIComponent(incident.public_id || incident.id)}`;
}

/** The order of the server without ?sort=, which the first page from the server component has. */
const INCIDENT_DEFAULT_SORT = { id: 'started_at', desc: true };

function toParams(q: string, filters: Record<string, string[]>): AdminIncidentListParams {
  return {
    q: q || undefined,
    status: filters.status as IncidentStatus[] | undefined,
    severity: filters.severity as Severity[] | undefined,
    category: filters.category as IncidentCategory[] | undefined,
    public: boolFilter(filters.visibility),
    origin: filters.origin?.[0],
  };
}

/** Incidents of the engine and of operators, public and internal. */
export function IncidentsView({ initial, problem, initialFilters = {} }: IncidentsViewProps) {
  const t = useT();
  const word = useWord();
  const router = useRouter();
  const canWrite = useCan('incidents.write');
  const [q, setQ] = useState('');
  const [filters, setFilters] = useState<Record<string, string[]>>(initialFilters);
  const [creating, setCreating] = useState(false);
  const [round, setRound] = useState(0);
  const params = useMemo(() => toParams(q, filters), [q, filters]);

  const { table, list } = useListTable(
    'admin/incidents',
    (client, request, signal) =>
      client.admin.incidents.list(
        { ...params, ...request, sort: request.sort as AdminIncidentListParams['sort'] },
        { signal },
      ),
    { initial, params, defaultSort: INCIDENT_DEFAULT_SORT },
  );

  const columns = useMemo<DataTableColumn<AdminIncident>[]>(
    () => [
      {
        id: 'severity',
        sortable: true,
        header: t('intel.incidents.columns.severity'),
        cell: (row) => <SeverityLabel severity={row.severity} />,
        width: 130,
      },
      {
        id: 'public_id',
        sortable: true,
        header: t('intel.incidents.columns.id'),
        cell: (row) => (
          <Link href={incidentHref(row)} variant="quiet" mono>
            {row.public_id}
          </Link>
        ),
        hideable: false,
        width: 150,
      },
      {
        id: 'title',
        sortable: true,
        header: t('intel.incidents.columns.title'),
        accessor: (row) => renderText(t, row.title_text, row.title),
        hideable: false,
        minWidth: 240,
        width: 340,
      },
      {
        id: 'status',
        sortable: true,
        header: t('intel.incidents.columns.status'),
        cell: (row) => <IncidentStatusText status={row.status} />,
        width: 150,
      },
      {
        id: 'category',
        sortable: true,
        header: t('intel.incidents.columns.category'),
        accessor: (row) => word('state.category', row.category),
        width: 200,
      },
      {
        id: 'visibility',
        header: t('intel.incidents.columns.visibility'),
        cell: (row) => <VisibilityTag visibility={row.visibility} />,
        width: 120,
      },
      {
        id: 'origin',
        header: t('intel.incidents.columns.origin'),
        accessor: (row) => word('intel.origin', row.origin),
        width: 120,
      },
      {
        id: 'affected',
        header: t('intel.incidents.columns.affected'),
        accessor: (row) => [...row.affected_countries, ...row.affected_asns.map((asn) => `AS${asn}`)].join(', ') || null,
        width: 180,
        defaultHidden: true,
      },
      {
        id: 'confidence',
        sortable: true,
        header: t('intel.incidents.columns.confidence'),
        cell: (row) => <Value value={row.confidence} unit="ratio" />,
        align: 'end',
        width: 110,
        defaultHidden: true,
      },
      {
        id: 'started_at',
        sortable: true,
        header: t('intel.incidents.columns.started'),
        cell: (row) => <TimeAgo at={row.started_at} />,
        width: 140,
      },
      {
        id: 'updated_at',
        sortable: true,
        header: t('intel.incidents.columns.updated'),
        cell: (row) => <TimeAgo at={row.updated_at} />,
        width: 140,
      },
    ],
    [t, word],
  );

  const filterDefs = useMemo<FilterDefinition[]>(
    () => [
      {
        id: 'status',
        label: t('intel.incidents.filters.status'),
        options: INCIDENT_STATUSES.map((status) => ({ id: status, label: t(`state.incident.${status}`) })),
      },
      {
        id: 'severity',
        label: t('intel.incidents.filters.severity'),
        options: SEVERITIES.map((severity) => ({ id: severity, label: t(`state.severity.${severity}`) })),
      },
      {
        id: 'category',
        label: t('intel.incidents.filters.category'),
        options: CATEGORIES.map((category) => ({ id: category, label: t(`state.category.${category}`) })),
      },
      {
        id: 'visibility',
        label: t('intel.incidents.filters.visibility'),
        multiple: false,
        options: [
          { id: 'true', label: t('intel.visibility.public') },
          { id: 'false', label: t('intel.visibility.internal') },
        ],
      },
      {
        id: 'origin',
        label: t('intel.incidents.filters.origin'),
        multiple: false,
        options: [
          { id: 'automatic', label: t('intel.origin.automatic') },
          { id: 'manual', label: t('intel.origin.manual') },
        ],
      },
    ],
    [t],
  );

  const filtered = q !== '' || Object.keys(filters).length > 0;
  const clear = useCallback(() => {
    setQ('');
    setFilters({});
  }, []);

  const failure = listFailure(list, problem);

  return (
    <>
      <PageHeader
        title={t('routes.incidents.title')}
        description={t('routes.incidents.description')}
        demo={list.meta?.demo}
        actions={
          canWrite ? (
            <Button variant="primary" iconStart={<Plus />} onPress={() => {
                setRound((value) => value + 1);
                setCreating(true);
              }}>
              {t('intel.incidents.create')}
            </Button>
          ) : undefined
        }
      />
      {failure ? (
        <ProblemView problem={failure} onRetry={list.reload} />
      ) : (
        <DataTable
          {...table}
          aria-label={t('intel.incidents.tableLabel')}
          columns={columns}
          getRowId={(row) => row.id}
          storageKey="admin.incidents"
          rowHref={incidentHref}
          onRowAction={(row) => router.push(incidentHref(row))}
          toolbar={
            <FilterBar
              filters={filterDefs}
              value={filters}
              onChange={setFilters}
              search={q}
              onSearchChange={(next) => setQ(next.trim())}
              searchPlaceholder={t('intel.incidents.search')}
            />
          }
          emptyTitle={t('intel.incidents.emptyTitle')}
          emptyDescription={filtered ? t('intel.incidents.emptyFiltered') : t('intel.incidents.emptyText')}
          emptyAction={
            filtered ? (
              <Button size="sm" onPress={clear}>
                {t('ui.empty.clearFilters')}
              </Button>
            ) : undefined
          }
        />
      )}
      {canWrite ? (
        <CreateIncidentDialog
          key={round}
          isOpen={creating}
          onOpenChange={setCreating}
          onCreated={(incident) => router.push(incidentHref(incident))}
        />
      ) : null}
    </>
  );
}
