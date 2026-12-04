'use client';

import { useMemo } from 'react';

import type { CoverageReport, Envelope, Problem } from '@netpulse/api-client';
import { useQuery } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import {
  AsnLabel,
  CountryLabel,
  DataTable,
  DefinitionList,
  EmptyState,
  PageHeader,
  Panel,
  Section,
  Skeleton,
  Stat,
  Value,
  type DataTableColumn,
} from '@netpulse/ui';
import { BarList } from '@netpulse/ui/charts';

import { ProblemView } from '@/components/work/ProblemView';
import workStyles from '@/components/work/work.module.css';
import { useT } from '@/i18n/client';

import styles from './intel.module.css';

export interface CoverageViewProps {
  initial: Envelope<CoverageReport> | undefined;
  problem: Problem | undefined;
}

type Gaps = CoverageReport['gaps'];

/** The coverage score of the platform, its components and the gaps behind it. */
export function CoverageView({ initial, problem }: CoverageViewProps) {
  const t = useT();
  const query = useQuery('admin/coverage', (api, signal) => api.admin.coverage({ signal }), {
    fallbackData: initial,
  });
  const { data, meta, reload } = query;
  const failure = data ? undefined : (query.error?.problem ?? (query.isLoading ? undefined : problem));

  return (
    <div className="np-page np-stack">
      <PageHeader title={t('routes.coverage.title')} description={t('routes.coverage.description')} demo={meta?.demo} />
      {data ? (
        <CoverageBody report={data} />
      ) : failure ? (
        <ProblemView problem={failure} onRetry={() => void reload()} />
      ) : (
        <div className="np-stack" aria-busy="true">
          <Skeleton variant="block" height={96} />
          <Skeleton variant="block" height={320} />
        </div>
      )}
    </div>
  );
}

function CoverageBody({ report }: { report: CoverageReport }) {
  const t = useT();
  const fmt = useFormatters();
  const { totals, gaps } = report;

  return (
    <>
      <div className={styles.columns}>
        <Panel title={t('intel.coverage.score')} level={2}>
          <div className="np-stack">
            <div className={styles.score}>
              <span className={styles.scoreValue}>{fmt.decimal(report.score, 1)}</span>
              <span className={styles.quiet}>{t('intel.coverage.outOf')}</span>
            </div>
            <p className={workStyles.note}>{t('intel.coverage.scoreText')}</p>
          </div>
        </Panel>
        <Panel title={t('intel.coverage.components')}>
          <div className="np-stack">
            <BarList
              aria-label={t('intel.coverage.components')}
              items={report.components.map((component) => ({
                id: component.key,
                label: component.label,
                value: component.value,
                detail: t('intel.coverage.weight', { weight: fmt.decimal(component.weight, 2) }),
              }))}
              max={100}
              formatValue={(value) => fmt.decimal(value, 1)}
            />
            <DefinitionList
              variant="stacked"
              dense
              items={report.components.map((component) => ({
                id: component.key,
                term: component.label,
                value: component.explanation,
              }))}
            />
          </div>
        </Panel>
      </div>

      <Section title={t('intel.coverage.totals')}>
        <div className={styles.stats}>
          <Stat label={t('intel.coverage.nodesOnline')} value={totals.nodes_online} unit="integer" />
          <Stat label={t('intel.coverage.countries')} value={totals.countries} unit="integer" />
          <Stat label={t('intel.coverage.asns')} value={totals.asns} unit="integer" />
          <Stat label={t('intel.coverage.ipv6Nodes')} value={totals.ipv6_nodes} unit="integer" />
          <Stat label={t('intel.coverage.residentialNodes')} value={totals.residential_nodes} unit="integer" />
          <Stat label={t('intel.coverage.mobileNodes')} value={totals.mobile_nodes} unit="integer" />
        </div>
      </Section>

      <GapSections gaps={gaps} />
    </>
  );
}

function GapSections({ gaps }: { gaps: Gaps }) {
  const t = useT();
  const fmt = useFormatters();

  const underColumns = useMemo<DataTableColumn<Gaps['underrepresented_countries'][number]>[]>(
    () => [
      { id: 'country', header: t('intel.coverage.country'), cell: (row) => <CountryLabel code={row.code} />, width: 220 },
      {
        id: 'nodes',
        header: t('intel.coverage.nodes'),
        accessor: (row) => t('intel.coverage.nodesWanted', { nodes: fmt.integer(row.nodes), wanted: fmt.integer(row.wanted) }),
        align: 'end',
        width: 160,
      },
    ],
    [t, fmt],
  );
  const overColumns = useMemo<DataTableColumn<Gaps['overrepresented_asns'][number]>[]>(
    () => [
      { id: 'asn', header: t('intel.coverage.network'), cell: (row) => <AsnLabel asn={row.asn} name={row.name || null} />, width: 280 },
      {
        id: 'share',
        header: t('intel.coverage.share'),
        cell: (row) => <Value value={row.share} unit="ratio" />,
        align: 'end',
        width: 120,
      },
    ],
    [t],
  );
  const typeColumns = useMemo<DataTableColumn<Gaps['missing_network_types'][number]>[]>(
    () => [
      { id: 'country', header: t('intel.coverage.country'), cell: (row) => <CountryLabel code={row.country} />, width: 220 },
      {
        id: 'type',
        header: t('intel.coverage.networkType'),
        accessor: (row) => t.dynamic(`state.networkType.${row.network_type}`, undefined, row.network_type),
        width: 180,
      },
    ],
    [t],
  );
  const targetColumns = useMemo<DataTableColumn<Gaps['targets_under_observed'][number]>[]>(
    () => [
      {
        id: 'target',
        header: t('intel.coverage.target'),
        cell: (row) => <span title={row.target_id}>{row.name}</span>,
        width: 280,
      },
      {
        id: 'nodes',
        header: t('intel.coverage.nodes'),
        accessor: (row) => t('intel.coverage.nodesWanted', { nodes: fmt.integer(row.nodes), wanted: fmt.integer(row.wanted) }),
        align: 'end',
        width: 160,
      },
    ],
    [t, fmt],
  );

  return (
    <>
      <Section title={t('intel.coverage.countriesWithout')} count={gaps.countries_without_nodes.length}>
        {gaps.countries_without_nodes.length === 0 ? (
          <EmptyState compact title={t('intel.coverage.countriesWithoutEmpty')} />
        ) : (
          <div className={styles.chips}>
            {gaps.countries_without_nodes.map((code) => (
              <CountryLabel key={code} code={code} />
            ))}
          </div>
        )}
      </Section>
      <div className={styles.columns}>
        <Section title={t('intel.coverage.under')} count={gaps.underrepresented_countries.length}>
          <DataTable
            aria-label={t('intel.coverage.under')}
            columns={underColumns}
            rows={gaps.underrepresented_countries}
            getRowId={(row) => row.code}
            hideToolbar
            emptyTitle={t('intel.coverage.underEmpty')}
          />
        </Section>
        <Section title={t('intel.coverage.over')} count={gaps.overrepresented_asns.length}>
          <DataTable
            aria-label={t('intel.coverage.over')}
            columns={overColumns}
            rows={gaps.overrepresented_asns}
            getRowId={(row) => String(row.asn)}
            hideToolbar
            emptyTitle={t('intel.coverage.overEmpty')}
          />
        </Section>
        <Section title={t('intel.coverage.missingTypes')} count={gaps.missing_network_types.length}>
          <DataTable
            aria-label={t('intel.coverage.missingTypes')}
            columns={typeColumns}
            rows={gaps.missing_network_types}
            getRowId={(row) => `${row.country}:${row.network_type}`}
            hideToolbar
            emptyTitle={t('intel.coverage.missingTypesEmpty')}
          />
        </Section>
        <Section title={t('intel.coverage.targets')} count={gaps.targets_under_observed.length}>
          <DataTable
            aria-label={t('intel.coverage.targets')}
            columns={targetColumns}
            rows={gaps.targets_under_observed}
            getRowId={(row) => row.target_id}
            hideToolbar
            emptyTitle={t('intel.coverage.targetsEmpty')}
          />
        </Section>
      </div>
    </>
  );
}
