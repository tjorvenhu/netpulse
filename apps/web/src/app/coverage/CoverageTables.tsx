'use client';

import { useMemo, useState } from 'react';

import type { CoverageCountry, CoverageMap, CoverageNeed } from '@netpulse/api-client';
import { useFormatters } from '@netpulse/i18n/react';
import {
  CountryLabel,
  DataTable,
  DemoTag,
  FilterBar,
  NeedLevel,
  Section,
  Value,
  type DataTableColumn,
  type FilterDefinition,
} from '@netpulse/ui';

import { NeedPlace } from '@/components/community/NeedPlace';
import { useT } from '@/i18n/client';

const LEVELS = ['critical', 'high', 'medium', 'low'] as const;
const SCOPES = ['country', 'region', 'asn', 'access_type', 'ipv6'] as const;
const LEVEL_ORDER: Record<string, number> = { none: 0, low: 1, medium: 2, high: 3, critical: 4 };

type Filters = Record<string, string[]>;

/** Open needs and coverage by country. Both lists come complete, so sorting and filtering are local. */
export function CoverageTables({ map, demo }: { map: CoverageMap; demo: boolean | undefined }) {
  const t = useT();
  const fmt = useFormatters();
  const [filters, setFilters] = useState<Filters>({});

  const needs = useMemo(() => {
    const levels = filters.level ?? [];
    const scopes = filters.scope ?? [];
    return map.needs.filter(
      (need) =>
        (levels.length === 0 || levels.includes(need.level)) &&
        (scopes.length === 0 || scopes.includes(need.scope_type)),
    );
  }, [map.needs, filters]);

  const filterDefinitions = useMemo<FilterDefinition[]>(
    () => [
      {
        id: 'level',
        label: t('coverage.needs.level'),
        options: LEVELS.map((id) => ({ id, label: t(`state.need.${id}`) })),
      },
      {
        id: 'scope',
        label: t('coverage.needs.scopeLabel'),
        options: SCOPES.map((id) => ({ id, label: t(`coverage.needs.scope.${id}`) })),
      },
    ],
    [t],
  );

  const needColumns = useMemo<DataTableColumn<CoverageNeed>[]>(
    () => [
      {
        id: 'level',
        header: t('coverage.needs.level'),
        accessor: (row) => LEVEL_ORDER[row.level],
        cell: (row) => <NeedLevel level={row.level} />,
        sortable: true,
        width: 140,
        hideable: false,
      },
      { id: 'place', header: t('coverage.needs.place'), cell: (row) => <NeedPlace need={row} />, width: 340, hideable: false },
      { id: 'scope', header: t('coverage.needs.scopeLabel'), accessor: (row) => t(`coverage.needs.scope.${row.scope_type}`), sortable: true, width: 140 },
      { id: 'reason', header: t('coverage.needs.reason'), accessor: (row) => t(`state.needReason.${row.reason_code}`), width: 260 },
      {
        id: 'nodes',
        header: t('coverage.needs.nodes'),
        accessor: (row) => row.nodes_current,
        cell: (row) =>
          t('coverage.needs.nodesValue', {
            current: fmt.integer(row.nodes_current),
            wanted: fmt.integer(row.nodes_wanted),
          }),
        align: 'end',
        sortable: true,
        width: 120,
      },
      {
        id: 'pledges',
        header: t('coverage.needs.pledges'),
        accessor: (row) => row.pledges,
        cell: (row) => <Value value={row.pledges} unit="integer" />,
        align: 'end',
        sortable: true,
        width: 110,
      },
    ],
    [t, fmt],
  );

  const countryColumns = useMemo<DataTableColumn<CoverageCountry>[]>(
    () => [
      {
        id: 'country',
        header: t('coverage.countries.country'),
        accessor: (row) => fmt.countryName(row.code),
        cell: (row) => <CountryLabel code={row.code} />,
        sortable: true,
        width: 260,
        hideable: false,
      },
      { id: 'continent', header: t('coverage.countries.continent'), accessor: (row) => row.continent, sortable: true, width: 150 },
      {
        id: 'need',
        header: t('coverage.countries.need'),
        accessor: (row) => LEVEL_ORDER[row.need_level],
        cell: (row) => <NeedLevel level={row.need_level} />,
        sortable: true,
        width: 140,
      },
      {
        id: 'nodes',
        header: t('coverage.countries.nodes'),
        accessor: (row) => row.nodes_online,
        cell: (row) => <Value value={row.nodes_online} unit="integer" />,
        align: 'end',
        sortable: true,
        width: 130,
      },
      {
        id: 'wanted',
        header: t('coverage.countries.wanted'),
        accessor: (row) => row.nodes_wanted,
        cell: (row) => <Value value={row.nodes_wanted} unit="integer" />,
        align: 'end',
        sortable: true,
        width: 110,
      },
      {
        id: 'asns',
        header: t('coverage.countries.networks'),
        accessor: (row) => row.asns,
        cell: (row) => <Value value={row.asns} unit="integer" />,
        align: 'end',
        sortable: true,
        width: 110,
      },
      {
        id: 'ipv6',
        header: t('coverage.countries.ipv6'),
        accessor: (row) => row.ipv6_nodes,
        cell: (row) => <Value value={row.ipv6_nodes} unit="integer" />,
        align: 'end',
        sortable: true,
        width: 120,
      },
      {
        id: 'open_needs',
        header: t('coverage.countries.openNeeds'),
        accessor: (row) => row.open_needs,
        cell: (row) => <Value value={row.open_needs} unit="integer" />,
        align: 'end',
        sortable: true,
        width: 130,
      },
    ],
    [t, fmt],
  );

  const tag = demo ? <DemoTag /> : undefined;

  return (
    <>
      <Section title={t('coverage.needs.title')} count={fmt.integer(map.needs.length)} aside={tag}>
        <DataTable
          aria-label={t('coverage.needs.tableLabel')}
          columns={needColumns}
          rows={needs}
          getRowId={(row) => row.id}
          defaultSort={{ id: 'level', desc: true }}
          toolbar={<FilterBar filters={filterDefinitions} value={filters} onChange={setFilters} />}
          storageKey="web.coverage.needs"
          height={480}
          emptyTitle={t('coverage.needs.emptyTitle')}
          emptyDescription={map.needs.length > 0 ? t('ui.empty.filtered') : t('coverage.needs.emptyText')}
        />
      </Section>

      <Section title={t('coverage.countries.title')} count={fmt.integer(map.countries.length)} aside={tag}>
        <DataTable
          aria-label={t('coverage.countries.tableLabel')}
          columns={countryColumns}
          rows={map.countries}
          getRowId={(row) => row.code}
          defaultSort={{ id: 'need', desc: true }}
          storageKey="web.coverage.countries"
          height={560}
        />
      </Section>
    </>
  );
}
